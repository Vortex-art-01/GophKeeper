// Package tui показывает открытое хранилище в терминальном интерфейсе: список
// записей с поиском, просмотр, добавление, изменение и удаление.
//
// Данные синхронизируются с сервером в фоне: при запуске, после каждого изменения
// и раз в минуту. Без связи интерфейс продолжает работать с локальными данными.
//
// Устроен пакет по схеме Bubble Tea: состояние хранит model, а каждый экран
// обрабатывает нажатия клавиш и сам решает, какой экран показать следующим.
package tui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"github.com/atotto/clipboard"

	"github.com/Vortex-art-01/GophKeeper/internal/client/remote"
	"github.com/Vortex-art-01/GophKeeper/internal/client/vault"
)

const (
	// syncInterval — как часто проверять изменения на сервере.
	syncInterval = time.Minute

	// idleTimeout — через сколько без нажатий клавиш закрыть хранилище. Терминал
	// с паролями могли просто забыть закрыть.
	idleTimeout = 10 * time.Minute
)

// ErrIdle возвращает [Run], если интерфейс закрылся сам, потому что им долго не
// пользовались.
var ErrIdle = fmt.Errorf("хранилище закрыто: %d минут не было действий", int(idleTimeout.Minutes()))

// Options — настройки интерфейса.
type Options struct {
	// Offline — не обращаться к серверу.
	Offline bool
	// Input — откуда читать нажатия клавиш; nil — из терминала.
	Input io.Reader
	// Output — куда выводить изображение; nil — в терминал.
	Output io.Writer
}

// Run показывает хранилище v, пока пользователь не выйдет из интерфейса или не
// будет отменён ctx.
func Run(ctx context.Context, v *vault.Vault, opts Options) error {
	// Вместе с интерфейсом останавливается и синхронизация, которая идёт в фоне.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	input := opts.Input
	if input == nil {
		terminal, restore, err := terminalInput()
		if err != nil {
			return fmt.Errorf("не удалось подготовить терминал: %w", err)
		}
		defer restore()

		input = terminal
	}

	m := newModel(ctx, v, opts.Offline)

	programOptions := []tea.ProgramOption{tea.WithContext(ctx), tea.WithoutSignalHandler(), tea.WithInput(input)}
	if opts.Output != nil {
		programOptions = append(programOptions, tea.WithOutput(opts.Output))
	}

	_, err := tea.NewProgram(m, programOptions...).Run()

	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case err != nil:
		return fmt.Errorf("терминальный интерфейс остановлен: %w", err)
	case m.idle:
		return ErrIdle
	default:
		return nil
	}
}

// screen — один экран интерфейса.
type screen interface {
	// update обрабатывает сообщение и возвращает экран, который нужно показать
	// после этого.
	update(m *model, msg tea.Msg) (screen, tea.Cmd)
	// view возвращает содержимое экрана: не больше height строк шириной width.
	view(m *model, width, height int) string
	// keys перечисляет клавиши для строки подсказок.
	keys() []key.Binding
}

// refresher — экран, который показывает данные и обновляется вместе с ними.
type refresher interface {
	// refresh перечитывает данные и возвращает экран, который нужно показать.
	refresh(m *model) screen
}

// Сообщения, которыми программа обменивается сама с собой.
type (
	// tickMsg приходит раз в секунду.
	tickMsg time.Time

	// syncedMsg приходит, когда закончилась синхронизация.
	syncedMsg struct {
		report vault.Report
		err    error
	}
)

// model — состояние интерфейса.
type model struct {
	ctx   context.Context
	vault *vault.Vault

	// Связи с внешним миром, которые в тестах заменяются: copy помещает текст в
	// буфер обмена, now возвращает текущее время, tick заводит часы на секунду.
	copy func(text string) tea.Cmd
	now  func() time.Time
	tick func() tea.Cmd

	width, height int
	screen        screen
	list          *listScreen

	// message — сообщение внизу экрана; failed — это сообщение об ошибке.
	message string
	failed  bool

	offline   bool
	syncing   bool
	syncAgain bool
	syncErr   error
	syncedAt  time.Time
	nextSync  time.Time

	lastInput time.Time
	idle      bool
}

// newModel возвращает состояние, в котором открыт список записей.
func newModel(ctx context.Context, v *vault.Vault, offline bool) *model {
	m := &model{ctx: ctx, vault: v, offline: offline, copy: copyText, now: time.Now, tick: tick, list: newListScreen()}
	m.screen = m.list
	m.lastInput = m.now()
	m.reload()

	return m
}

// Init запускает часы и первую синхронизацию.
func (m *model) Init() tea.Cmd {
	return tea.Batch(m.tick(), m.sync())
}

// Update обрабатывает сообщение: общее для программы — само, остальные передаёт
// текущему экрану.
func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height

		return m, nil
	case tickMsg:
		return m, m.onTick(time.Time(msg))
	case syncedMsg:
		return m, m.onSynced(msg)
	case tea.KeyPressMsg:
		if key.Matches(msg, keyInterrupt) {
			return m, tea.Quit
		}

		m.onInput()
	case tea.PasteMsg:
		m.onInput()
	}

	next, cmd := m.screen.update(m, msg)
	m.screen = next

	return m, cmd
}

// View собирает изображение: заголовок, текущий экран, сообщение и подсказки.
func (m *model) View() tea.View {
	const (
		chrome     = 4 // заголовок, две пустые строки и подсказки
		maxMessage = 3 // наибольшая высота сообщения
	)

	// До первого WindowSizeMsg размер неизвестен.
	width, height := m.width, m.height
	if width <= 0 || height <= 0 {
		width, height = 80, 24
	}

	message := wrap(m.message, width)
	message = message[:min(len(message), maxMessage)]

	style := styleMessage
	if m.failed {
		style = styleError
	}

	bodyHeight := max(height-chrome-len(message), 1)
	body := crop(m.screen.view(m, width, bodyHeight), width, bodyHeight)

	v := tea.NewView(strings.Join([]string{
		m.header(width), "", body, "", style.Render(strings.Join(message, "\n")), helpLine(m.screen.keys(), width),
	}, "\n"))
	v.AltScreen = true
	v.WindowTitle = "GophKeeper"

	return v
}

// header возвращает заголовок: слева владелец хранилища, справа состояние
// синхронизации.
func (m *model) header(width int) string {
	return spread(styleTitle.Render("GophKeeper")+"  "+m.vault.Login(), styleFaint.Render(m.syncStatus()), width)
}

// syncStatus описывает состояние синхронизации.
func (m *model) syncStatus() string {
	switch {
	case m.offline:
		return "без связи с сервером"
	case m.syncing:
		return "синхронизация…"
	case errors.Is(m.syncErr, remote.ErrUnavailable):
		return "сервер недоступен"
	case m.syncErr != nil:
		return "ошибка синхронизации"
	case m.syncedAt.IsZero():
		return ""
	default:
		return "синхронизировано в " + m.syncedAt.Format("15:04")
	}
}

// onInput отмечает, что интерфейсом пользуются, и убирает прошлое сообщение.
func (m *model) onInput() {
	m.lastInput = m.now()
	m.message = ""
}

// onTick выполняет то, что происходит по часам.
func (m *model) onTick(now time.Time) tea.Cmd {
	if now.Sub(m.lastInput) >= idleTimeout {
		m.idle = true

		return tea.Quit
	}

	if !m.syncing && !now.Before(m.nextSync) {
		return tea.Batch(m.tick(), m.sync())
	}

	return m.tick()
}

// sync запускает синхронизацию в фоне. Если она уже идёт, следующая начнётся сразу
// после неё: иначе последнее изменение могло бы остаться неотправленным.
func (m *model) sync() tea.Cmd {
	if m.offline {
		return nil
	}

	if m.syncing {
		m.syncAgain = true

		return nil
	}

	m.syncing = true

	return func() tea.Msg {
		report, err := m.vault.Sync(m.ctx)

		return syncedMsg{report: report, err: err}
	}
}

// onSynced показывает итог синхронизации.
func (m *model) onSynced(msg syncedMsg) tea.Cmd {
	m.syncing = false
	m.syncErr = msg.err
	m.nextSync = m.now().Add(syncInterval)

	switch {
	case msg.err == nil:
		m.syncedAt = m.now()
	case !errors.Is(msg.err, remote.ErrUnavailable):
		m.fail(msg.err)
	}

	if len(msg.report.Conflicts) > 0 {
		m.say(strings.Join(msg.report.Conflicts, "; "))
	}

	m.reload()

	if m.syncAgain {
		m.syncAgain = false

		return m.sync()
	}

	return nil
}

// reload перечитывает записи и обновляет экран, который их показывает.
func (m *model) reload() {
	items, err := m.vault.List()
	if err != nil {
		m.fail(err)

		return
	}

	m.list.setItems(items)

	if s, ok := m.screen.(refresher); ok {
		m.screen = s.refresh(m)
	}
}

// resume возвращает экран, к которому вернулся пользователь. Пока был открыт
// другой, данные могли измениться, поэтому сначала они перечитываются.
func (m *model) resume(s screen) screen {
	if r, ok := s.(refresher); ok {
		return r.refresh(m)
	}

	return s
}

// changed сообщает об изменении записи, обновляет список и отправляет изменение на
// сервер.
func (m *model) changed(message string) tea.Cmd {
	m.say(message)
	m.reload()

	return m.sync()
}

// say показывает сообщение внизу экрана.
func (m *model) say(text string) {
	m.message, m.failed = text, false
}

// fail показывает сообщение об ошибке.
func (m *model) fail(err error) {
	m.message, m.failed = "Ошибка: "+err.Error(), true
}

// tick возвращает команду, которая пришлёт следующее сообщение часов.
func tick() tea.Cmd {
	return tea.Tick(time.Second, func(t time.Time) tea.Msg { return tickMsg(t) })
}

// copyText помещает текст в буфер обмена системы. Если его нет, например при
// работе по SSH, просит об этом терминал.
func copyText(text string) tea.Cmd {
	return func() tea.Msg {
		if err := clipboard.WriteAll(text); err != nil {
			return tea.SetClipboard(text)()
		}

		return nil
	}
}
