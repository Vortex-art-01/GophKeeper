package cli

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"
	"unicode"

	"github.com/Vortex-art-01/GophKeeper/internal/client/vault"
)

// mask показывается вместо секретного значения. Длина у неё всегда одна, чтобы не
// выдавать длину пароля.
const mask = "••••••••"

// table печатает текст, выравнивая столбцы.
type table struct {
	*tabwriter.Writer
}

// newTable возвращает таблицу, которая печатается в w.
func newTable(w io.Writer) table {
	return table{tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)}
}

// row добавляет строку таблицы.
func (t table) row(cells ...any) {
	for i, cell := range cells {
		if i > 0 {
			fmt.Fprint(t, "\t")
		}

		fmt.Fprint(t, cell)
	}

	fmt.Fprintln(t)
}

// property добавляет подпись и значение. Значение может занимать несколько строк.
func (t table) property(label, value string) {
	label += ":"

	for line := range strings.Lines(printable(value)) {
		t.row(label, strings.TrimSuffix(line, "\n"))
		label = ""
	}
}

// printItems печатает записи, для которых match вернула true.
func (s *session) printItems(items []vault.Item, match func(vault.Item) bool) error {
	t := newTable(s.out)
	found := false

	for _, item := range items {
		if !match(item) {
			continue
		}

		if !found {
			t.row("ID", "ТИП", "НАЗВАНИЕ", "ОПИСАНИЕ", "ИЗМЕНЕНА", "")

			found = true
		}

		kind, hint, state := item.Kind.Title(), item.Hint, ""
		if item.Err != nil {
			kind, hint = "—", item.Err.Error()
		}

		if item.Pending {
			state = "не синхронизирована"
		}

		t.row(item.ShortID(), kind, printable(itemName(item)), printable(hint), formatTime(item.UpdatedAt), state)
	}

	if !found {
		s.note("Записей нет")
	}

	return t.Flush()
}

// printRecord печатает запись целиком. Секретные значения скрывает, если show не
// задан.
func (s *session) printRecord(rec vault.Record, show bool) error {
	t := newTable(s.out)
	t.property("Название", rec.Secret.Name)
	t.property("Тип", rec.Secret.Payload.Kind().Title())

	hidden := false

	for _, field := range rec.Secret.Payload.Fields() {
		value := field.Value
		if field.Sensitive && value != "" && !show {
			value, hidden = mask, true
		}

		t.property(field.Label, value)
	}

	t.property("Метаинформация", rec.Secret.Metadata)
	t.property("Изменена", formatTime(rec.UpdatedAt))
	t.property("ID", rec.ID)

	if err := t.Flush(); err != nil {
		return err
	}

	if hidden {
		s.note("Секретные значения скрыты, показать их: --show")
	}

	return nil
}

// itemName возвращает название записи для показа.
func itemName(item vault.Item) string {
	if item.Err != nil {
		return "не удалось прочитать"
	}

	return item.Name
}

// formatTime возвращает время в часовом поясе пользователя.
func formatTime(t time.Time) string {
	return t.Local().Format("02.01.2006 15:04")
}

// printable убирает из текста управляющие символы: иначе содержимое записи могло
// бы управлять терминалом. Переводы строк остаются.
func printable(text string) string {
	text = strings.ReplaceAll(text, "\t", "    ")

	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' {
			return -1
		}

		return r
	}, text)
}
