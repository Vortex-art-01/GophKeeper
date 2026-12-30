package tui

import (
	"strings"
	"unicode"

	"charm.land/bubbles/v2/key"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// Цвета берутся из палитры терминала, поэтому подходят и к светлой теме, и к
// тёмной.
var (
	styleTitle   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("6"))
	styleCursor  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("6"))
	styleLabel   = lipgloss.NewStyle().Foreground(lipgloss.Color("6"))
	styleFaint   = lipgloss.NewStyle().Faint(true)
	styleMessage = lipgloss.NewStyle().Foreground(lipgloss.Color("2"))
	styleError   = lipgloss.NewStyle().Foreground(lipgloss.Color("1"))
)

// mask показывается вместо секретного значения. Длина у неё всегда одна, чтобы не
// выдавать длину пароля.
const mask = "••••••••"

// Клавиши. У буквенных указаны и русские буквы с тех же клавиш, чтобы не
// переключать раскладку.
var (
	keyInterrupt = binding("ctrl+c", "выйти", "ctrl+c", "ctrl+с")
	keyUp        = binding("↑", "вверх", "up", "k", "л")
	keyDown      = binding("↓", "вниз", "down", "j", "о")
	keyPageUp    = binding("PgUp", "страница вверх", "pgup")
	keyPageDown  = binding("PgDn", "страница вниз", "pgdown")
	keyHome      = binding("Home", "в начало", "home")
	keyEnd       = binding("End", "в конец", "end")
	keyOpen      = binding("Enter", "открыть", "enter")
	keyChoose    = binding("Enter", "выбрать", "enter")
	keyConfirm   = binding("Enter", "удалить", "enter")
	keyBack      = binding("Esc", "назад", "esc")
	keyCancel    = binding("Esc", "отмена", "esc")
	keyQuit      = binding("q", "выйти", "q", "й")
	keyAdd       = binding("a", "добавить", "a", "ф")
	keyEdit      = binding("e", "изменить", "e", "у")
	keyDelete    = binding("d", "удалить", "d", "в")
	keySync      = binding("s", "синхронизировать", "s", "ы")
	keySearch    = binding("/", "найти", "/", ".")
	keyShow      = binding("пробел", "показать или скрыть", "space")
	keySaveFile  = binding("w", "сохранить в файл", "w", "ц")
	keyCopy      = binding("1–9", "скопировать", "1", "2", "3", "4", "5", "6", "7", "8", "9")
	keyNext      = binding("Tab", "дальше", "tab", "down")
	keyPrev      = binding("Shift+Tab", "назад", "shift+tab", "up")
	keyReveal    = binding("Ctrl+R", "показать скрытое", "ctrl+r", "ctrl+к")
	keySubmit    = binding("Ctrl+S", "сохранить", "ctrl+s", "ctrl+ы")
)

// binding связывает клавиши с подписью в строке подсказок.
func binding(label, action string, keys ...string) key.Binding {
	return key.NewBinding(key.WithKeys(keys...), key.WithHelp(label, action))
}

// helpLine возвращает строку подсказок. Если поместились не все, последние
// отбрасываются.
func helpLine(bindings []key.Binding, width int) string {
	var line string

	for i, b := range bindings {
		hint := b.Help().Key + " " + b.Help().Desc
		if i > 0 {
			hint = "  ·  " + hint
		}

		if lipgloss.Width(line+hint) > width {
			break
		}

		line += hint
	}

	return styleFaint.Render(line)
}

// fit готовит строку к показу: убирает управляющие символы и обрезает до ширины
// width.
func fit(text string, width int) string {
	return ansi.Truncate(printable(strings.ReplaceAll(text, "\n", " ")), width, "…")
}

// pad дополняет строку пробелами до ширины width.
func pad(text string, width int) string {
	return text + strings.Repeat(" ", max(width-lipgloss.Width(text), 0))
}

// spread располагает строки по краям экрана. Если вместе они не помещаются, правая
// пропадает.
func spread(left, right string, width int) string {
	gap := width - lipgloss.Width(left) - lipgloss.Width(right)
	if gap < 1 {
		return ansi.Truncate(left, width, "…")
	}

	return left + strings.Repeat(" ", gap) + right
}

// crop оставляет ровно height строк не шире width: лишнее обрезает, недостающие
// строки добавляет.
func crop(text string, width, height int) string {
	lines := strings.Split(text, "\n")
	lines = append(lines, make([]string, max(height-len(lines), 0))...)[:height]

	for i, line := range lines {
		lines[i] = ansi.Truncate(line, width, "")
	}

	return strings.Join(lines, "\n")
}

// wrap переносит текст по строкам шириной width.
func wrap(text string, width int) []string {
	return strings.Split(ansi.Wrap(printable(text), max(width, 1), ""), "\n")
}

// printable убирает управляющие символы: иначе содержимое записи могло бы
// управлять терминалом. Переводы строк остаются.
func printable(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' {
			return -1
		}

		return r
	}, strings.ReplaceAll(text, "\t", "    "))
}
