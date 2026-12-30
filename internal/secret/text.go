package secret

import "errors"

// ErrEmptyText возвращается, если текст пуст.
var ErrEmptyText = errors.New("текст не может быть пустым")

// Text — произвольный текст.
type Text struct {
	// Content — сам текст, в том числе из нескольких строк.
	Content string `json:"content"`
}

// Kind возвращает [KindText].
func (*Text) Kind() Kind { return KindText }

// Hint возвращает размер текста: показывать в списке сам текст нельзя.
func (t *Text) Hint() string { return formatSize(len(t.Content)) }

// Fields возвращает текст.
func (t *Text) Fields() []Field {
	return []Field{
		{Name: "content", Label: "Текст", Value: t.Content, Sensitive: true, Multiline: true},
	}
}

// SetField задаёт текст.
func (t *Text) SetField(name, value string) error {
	if name != "content" {
		return unknownField(t.Kind(), name)
	}

	t.Content = value

	return nil
}

// Validate проверяет, что текст не пуст и не слишком велик.
func (t *Text) Validate() error {
	if t.Content == "" {
		return ErrEmptyText
	}

	if len(t.Content) > MaxContentSize {
		return ErrTooLarge
	}

	return nil
}

// Clone возвращает копию.
func (t *Text) Clone() Payload {
	clone := *t

	return &clone
}
