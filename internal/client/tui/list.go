package tui

import (
	"strings"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/Vortex-art-01/GophKeeper/internal/client/vault"
)

// listScreen — список записей, главный экран.
type listScreen struct {
	items   []vault.Item // все записи
	visible []vault.Item // те, что подходят под строку поиска

	cursor int
	// height — число строк, которое поместилось на экран в прошлый раз. По нему
	// считается, на сколько листать.
	height int

	search    textinput.Model
	searching bool
}

// newListScreen возвращает пустой список.
func newListScreen() *listScreen {
	return &listScreen{search: newTextInput(), height: 1}
}

// setItems заменяет записи. Курсор остаётся на прежней записи, если она ещё есть.
func (s *listScreen) setItems(items []vault.Item) {
	current, _ := s.selected()
	s.items = items
	s.filter()
	s.moveTo(current.ID)
}

// moveTo ставит курсор на запись с указанным идентификатором. Если её нет в списке,
// ничего не делает.
func (s *listScreen) moveTo(id string) {
	for i, item := range s.visible {
		if item.ID == id {
			s.cursor = i
		}
	}
}

// filter отбирает записи по строке поиска.
func (s *listScreen) filter() {
	s.visible = nil

	for _, item := range s.items {
		if item.Matches(s.search.Value()) {
			s.visible = append(s.visible, item)
		}
	}

	s.move(0)
}

// selected возвращает запись под курсором. Второе значение — есть ли она.
func (s *listScreen) selected() (vault.Item, bool) {
	if s.cursor >= len(s.visible) {
		return vault.Item{}, false
	}

	return s.visible[s.cursor], true
}

// move сдвигает курсор на delta строк, не выходя за границы списка.
func (s *listScreen) move(delta int) {
	s.cursor = max(min(s.cursor+delta, len(s.visible)-1), 0)
}

// update обрабатывает нажатие клавиши.
func (s *listScreen) update(m *model, msg tea.Msg) (screen, tea.Cmd) {
	press, ok := msg.(tea.KeyPressMsg)

	if s.searching && (!ok || !key.Matches(press, keyOpen, keyBack, keyNext, keyPrev)) {
		return s, s.typeSearch(msg)
	}

	if !ok {
		return s, nil
	}

	item, selected := s.selected()

	switch {
	case key.Matches(press, keyBack):
		s.search.Reset()
		s.stopSearch()
		s.filter()
		s.moveTo(item.ID)
	case s.searching && key.Matches(press, keyOpen):
		s.stopSearch()
	case key.Matches(press, keySearch):
		s.searching = true

		return s, s.search.Focus()
	case key.Matches(press, keyUp, keyPrev):
		s.move(-1)
	case key.Matches(press, keyDown, keyNext):
		s.move(1)
	case key.Matches(press, keyPageUp):
		s.move(-s.height)
	case key.Matches(press, keyPageDown):
		s.move(s.height)
	case key.Matches(press, keyHome):
		s.move(-len(s.visible))
	case key.Matches(press, keyEnd):
		s.move(len(s.visible))
	case key.Matches(press, keyAdd):
		return &kindScreen{}, nil
	case key.Matches(press, keySync):
		return s, m.sync()
	case key.Matches(press, keyQuit):
		return s, tea.Quit
	case key.Matches(press, keyOpen) && selected:
		return m.open(item), nil
	case key.Matches(press, keyDelete) && selected:
		return confirmDelete(item, s), nil
	}

	return s, nil
}

// typeSearch меняет строку поиска. Курсор встаёт на первую подходящую запись.
func (s *listScreen) typeSearch(msg tea.Msg) tea.Cmd {
	var cmd tea.Cmd

	previous := s.search.Value()
	s.search, cmd = s.search.Update(msg)

	if s.search.Value() != previous {
		s.cursor = 0
		s.filter()
	}

	return cmd
}

// stopSearch заканчивает ввод строки поиска. Отобранные записи остаются.
func (s *listScreen) stopSearch() {
	s.searching = false
	s.search.Blur()
}

// view показывает записи вокруг курсора.
func (s *listScreen) view(_ *model, width, height int) string {
	var lines []string

	if s.searching || s.search.Value() != "" {
		lines = append(lines, styleLabel.Render("Поиск: ")+s.search.View(), "")
	}

	s.height = max(height-len(lines), 1)

	switch {
	case len(s.items) == 0:
		lines = append(lines, "Записей пока нет. Чтобы добавить первую, нажмите a.")
	case len(s.visible) == 0:
		lines = append(lines, "Ничего не найдено.")
	}

	nameWidth := 0
	for _, item := range s.visible {
		nameWidth = max(nameWidth, lipgloss.Width(itemName(item)))
	}

	nameWidth = min(nameWidth, width/2)

	// Курсор держится в середине экрана, пока список можно листать.
	first := max(min(s.cursor-s.height/2, len(s.visible)-s.height), 0)
	last := min(first+s.height, len(s.visible))

	for i := first; i < last; i++ {
		lines = append(lines, s.row(s.visible[i], i == s.cursor, nameWidth, width))
	}

	return strings.Join(lines, "\n")
}

// row возвращает строку списка.
func (s *listScreen) row(item vault.Item, current bool, nameWidth, width int) string {
	name := pad(fit(itemName(item), nameWidth), nameWidth)

	details := item.Kind.Title()
	if item.Hint != "" {
		details += ", " + item.Hint
	}

	if item.Err != nil {
		details = item.Err.Error()
	}

	if item.Pending {
		details += " (не синхронизирована)"
	}

	cursor := "  "
	if current {
		cursor, name = styleCursor.Render("› "), styleCursor.Render(name)
	}

	return cursor + name + "  " + styleFaint.Render(fit(details, width-nameWidth-4))
}

// keys перечисляет клавиши экрана.
func (s *listScreen) keys() []key.Binding {
	if s.searching {
		return []key.Binding{binding("Enter", "к списку"), binding("Esc", "сбросить поиск")}
	}

	keys := []key.Binding{keyAdd, keySearch, keySync, keyQuit}
	if len(s.visible) > 0 {
		keys = append([]key.Binding{keyOpen, keyDelete}, keys...)
	}

	return keys
}

// itemName возвращает название записи для показа.
func itemName(item vault.Item) string {
	if item.Err != nil {
		return "Не удалось прочитать"
	}

	return item.Name
}
