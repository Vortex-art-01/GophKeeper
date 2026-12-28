package secret

import (
	"errors"
	"fmt"
	"strings"
)

// ErrEmptyFile возвращается, если у файла нет содержимого.
var ErrEmptyFile = errors.New("файл не может быть пустым")

// Binary — произвольные двоичные данные.
type Binary struct {
	// FileName — исходное имя файла без пути.
	FileName string `json:"file_name,omitempty"`
	// Content — содержимое. В JSON не попадает: [Secret.MarshalBinary] хранит его
	// отдельно.
	Content []byte `json:"-"`
}

// Kind возвращает [KindBinary].
func (*Binary) Kind() Kind { return KindBinary }

// Hint возвращает имя и размер файла.
func (b *Binary) Hint() string {
	if b.FileName == "" {
		return formatSize(len(b.Content))
	}

	return b.FileName + ", " + formatSize(len(b.Content))
}

// Fields возвращает имя и размер файла. Содержимого среди полей нет: оно не
// обязано быть текстом, и читают его из [Binary.Content].
func (b *Binary) Fields() []Field {
	return []Field{
		{Name: "filename", Label: "Имя файла", Value: b.FileName, Optional: true},
		{Name: "size", Label: "Размер", Value: formatSize(len(b.Content)), ReadOnly: true},
	}
}

// SetField задаёт имя файла.
func (b *Binary) SetField(name, value string) error {
	if name != "filename" {
		return unknownField(b.Kind(), name)
	}

	b.FileName = value

	return nil
}

// Validate проверяет, что файл не пуст и не слишком велик.
func (b *Binary) Validate() error {
	if len(b.Content) == 0 {
		return ErrEmptyFile
	}

	if len(b.Content) > MaxContentSize {
		return ErrTooLarge
	}

	return nil
}

// Clone возвращает копию.
func (b *Binary) Clone() Payload {
	clone := *b

	return &clone
}

// formatSize переводит размер в байтах в вид, удобный для чтения.
func formatSize(n int) string {
	const (
		kib = 1 << 10
		mib = 1 << 20
	)

	switch {
	case n < kib:
		return fmt.Sprintf("%d Б", n)
	case n < mib:
		return decimalComma(float64(n)/kib) + " КиБ"
	default:
		return decimalComma(float64(n)/mib) + " МиБ"
	}
}

// decimalComma выводит число с одним знаком после запятой.
func decimalComma(v float64) string {
	return strings.Replace(fmt.Sprintf("%.1f", v), ".", ",", 1)
}
