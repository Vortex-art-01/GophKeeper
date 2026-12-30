package tui

import (
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"

	"github.com/Vortex-art-01/GophKeeper/internal/client/vault"
	"github.com/Vortex-art-01/GophKeeper/internal/secret"
)

// kindScreen — выбор типа новой записи.
type kindScreen struct {
	cursor int
}

// update обрабатывает нажатие клавиши.
func (s *kindScreen) update(m *model, msg tea.Msg) (screen, tea.Cmd) {
	press, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return s, nil
	}

	kinds := secret.Kinds()

	switch {
	case key.Matches(press, keyBack):
		return m.list, nil
	case key.Matches(press, keyUp):
		s.cursor = max(s.cursor-1, 0)
	case key.Matches(press, keyDown):
		s.cursor = min(s.cursor+1, len(kinds)-1)
	case key.Matches(press, keyChoose):
		return addForm(kinds[s.cursor], m.list), nil
	}

	return s, nil
}

// view показывает типы данных.
func (s *kindScreen) view(*model, int, int) string {
	lines := []string{styleTitle.Render("Что добавить?"), ""}

	for i, kind := range secret.Kinds() {
		if i == s.cursor {
			lines = append(lines, styleCursor.Render("› "+kind.Title()))
		} else {
			lines = append(lines, "  "+kind.Title())
		}
	}

	return strings.Join(lines, "\n")
}

// keys перечисляет клавиши экрана.
func (s *kindScreen) keys() []key.Binding {
	return []key.Binding{keyUp, keyDown, keyChoose, keyBack}
}

// deleteScreen просит подтвердить удаление.
type deleteScreen struct {
	item vault.Item
	back screen
}

// confirmDelete возвращает вопрос об удалении записи. Если пользователь передумает,
// откроется экран back.
func confirmDelete(item vault.Item, back screen) screen {
	return &deleteScreen{item: item, back: back}
}

// update обрабатывает нажатие клавиши.
func (s *deleteScreen) update(m *model, msg tea.Msg) (screen, tea.Cmd) {
	press, ok := msg.(tea.KeyPressMsg)

	switch {
	case ok && key.Matches(press, keyBack):
		return m.resume(s.back), nil
	case !ok || !key.Matches(press, keyConfirm):
		return s, nil
	}

	if err := m.vault.Delete(s.item.ID); err != nil {
		m.fail(err)

		return m.list, nil
	}

	return m.list, m.changed("Запись «" + itemName(s.item) + "» удалена")
}

// view показывает вопрос.
func (s *deleteScreen) view(_ *model, width, _ int) string {
	return strings.Join(append(
		wrap("Удалить запись «"+itemName(s.item)+"» на всех устройствах?", width),
		"", "Восстановить её будет нельзя.",
	), "\n")
}

// keys перечисляет клавиши экрана.
func (s *deleteScreen) keys() []key.Binding {
	return []key.Binding{keyConfirm, keyCancel}
}
