package tui

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/Vortex-art-01/GophKeeper/internal/client/vault"
	"github.com/Vortex-art-01/GophKeeper/internal/secret"
)

// maxShown — сколько байт одного значения показывать на экране. Перерисовывать
// мегабайты текста при каждом нажатии клавиши было бы слишком медленно.
const maxShown = 64 << 10

// detailScreen показывает одну запись.
type detailScreen struct {
	rec vault.Record
	// show — показывать секретные значения.
	show bool
	// offset — сколько строк прокручено вверх.
	offset int
	// height — сколько строк поместилось на экран в прошлый раз.
	height int
}

// entry — строка с подписью и значением.
type entry struct {
	label     string
	value     string
	sensitive bool
	// note — пояснение после значения.
	note string
}

// open возвращает экран записи, а если прочитать её нельзя — прежний экран с
// сообщением об ошибке.
func (m *model) open(item vault.Item) screen {
	rec, err := m.vault.Get(item.ID)
	if err != nil {
		m.fail(err)

		return m.list
	}

	return &detailScreen{rec: rec, height: 1}
}

// refresh перечитывает запись: её могли изменить на другом устройстве.
func (s *detailScreen) refresh(m *model) screen {
	rec, err := m.vault.Get(s.rec.ID)

	switch {
	case err == nil:
		s.rec = rec

		return s
	case errors.Is(err, vault.ErrNotFound):
		m.say("Запись удалена на другом устройстве")
	default:
		m.fail(err)
	}

	return m.list
}

// update обрабатывает нажатие клавиши.
func (s *detailScreen) update(m *model, msg tea.Msg) (screen, tea.Cmd) {
	press, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return s, nil
	}

	switch {
	case key.Matches(press, keyBack):
		return m.list, nil
	case key.Matches(press, keyQuit):
		return s, tea.Quit
	case key.Matches(press, keyShow):
		s.show = !s.show
	case key.Matches(press, keyUp):
		s.offset--
	case key.Matches(press, keyDown):
		s.offset++
	case key.Matches(press, keyPageUp):
		s.offset -= s.height
	case key.Matches(press, keyPageDown):
		s.offset += s.height
	case key.Matches(press, keyCopy):
		return s, s.copy(m, int(press.String()[0]-'1'))
	case key.Matches(press, keyEdit):
		return editForm(s.rec, s), nil
	case key.Matches(press, keySaveFile) && fileContent(s.rec.Secret.Payload) != nil:
		return saveFileForm(s.rec, s), nil
	case key.Matches(press, keyDelete):
		return confirmDelete(vault.Item{ID: s.rec.ID, Name: s.rec.Secret.Name}, s), nil
	}

	return s, nil
}

// copy помещает в буфер обмена значение с указанным номером.
func (s *detailScreen) copy(m *model, index int) tea.Cmd {
	entries := s.entries(m.now())
	if index >= len(entries) {
		return nil
	}

	m.say("Скопировано: " + entries[index].label)

	return m.copy(entries[index].value)
}

// entries возвращает непустые значения записи. У одноразовых кодов первым идёт
// действующий код.
func (s *detailScreen) entries(now time.Time) []entry {
	var entries []entry

	content := s.rec.Secret

	if otp, ok := content.Payload.(*secret.OTP); ok {
		if code, err := otp.Code(now); err == nil {
			left := math.Ceil(code.ExpiresAt.Sub(now).Seconds())
			entries = append(entries, entry{label: "Код", value: code.Value, note: fmt.Sprintf("действует ещё %.0f с", left)})
		}
	}

	for _, field := range content.Payload.Fields() {
		if field.Value != "" {
			entries = append(entries, entry{label: field.Label, value: field.Value, sensitive: field.Sensitive})
		}
	}

	if content.Metadata != "" {
		entries = append(entries, entry{label: "Метаинформация", value: content.Metadata})
	}

	return entries
}

// view показывает значения записи с номерами, по которым их можно скопировать.
func (s *detailScreen) view(m *model, width, height int) string {
	title := []string{
		styleTitle.Render(fit(s.rec.Secret.Name, width)),
		styleFaint.Render(fit(s.subtitle(), width)),
		"",
	}

	entries := s.entries(m.now())

	labelWidth := 0
	for _, e := range entries {
		labelWidth = max(labelWidth, lipgloss.Width(e.label))
	}

	var lines []string

	for i, e := range entries {
		number := " "
		if i < len(keyCopy.Keys()) {
			number = keyCopy.Keys()[i]
		}

		prefix := styleFaint.Render(number) + "  " + styleLabel.Render(pad(e.label, labelWidth)) + "  "
		indent := labelWidth + 5

		for _, line := range wrap(s.shown(e), width-indent) {
			lines = append(lines, prefix+line)
			prefix = strings.Repeat(" ", indent)
		}
	}

	s.height = max(height-len(title), 1)
	s.offset = max(min(s.offset, len(lines)-s.height), 0)

	return strings.Join(append(title, lines[s.offset:]...), "\n")
}

// subtitle возвращает тип записи и время изменения.
func (s *detailScreen) subtitle() string {
	text := s.rec.Secret.Payload.Kind().Title() + ", изменена " + s.rec.UpdatedAt.Local().Format("02.01.2006 15:04")
	if s.rec.Pending {
		text += ", не отправлена на сервер"
	}

	return text
}

// shown возвращает значение в том виде, в каком его видит пользователь.
func (s *detailScreen) shown(e entry) string {
	switch {
	case e.sensitive && !s.show:
		return mask
	case len(e.value) > maxShown:
		return strings.ToValidUTF8(e.value[:maxShown], "") + "\n… показано только начало, целиком значение можно скопировать или сохранить в файл"
	case e.note != "":
		return e.value + "  " + e.note
	default:
		return e.value
	}
}

// keys перечисляет клавиши экрана.
func (s *detailScreen) keys() []key.Binding {
	keys := []key.Binding{keyShow, keyCopy, keyEdit, keyDelete, keyBack}
	if fileContent(s.rec.Secret.Payload) != nil {
		keys = append(keys, keySaveFile)
	}

	return keys
}

// fileContent возвращает содержимое, которое можно сохранить в файл, или nil, если
// у записи этого типа его нет.
func fileContent(payload secret.Payload) []byte {
	switch p := payload.(type) {
	case *secret.Binary:
		return p.Content
	case *secret.Text:
		return []byte(p.Content)
	default:
		return nil
	}
}
