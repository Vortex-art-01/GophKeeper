// Package secret описывает приватные данные пользователя: пары логин и пароль,
// тексты, файлы, банковские карты и секреты одноразовых кодов.
//
// Любая запись — это [Secret]: название, произвольная метаинформация и
// содержимое одного из типов, реализующих [Payload]. Содержимое описывает себя
// списком полей, поэтому командной строке и терминальному интерфейсу не нужно
// знать о каждом типе отдельно: они показывают и заполняют поля.
//
// Пакет ничего не шифрует. Он готовит запись к шифрованию — переводит её в байты
// и обратно.
package secret

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// MaxContentSize — наибольший размер текста или файла в одной записи.
	MaxContentSize = 10 << 20

	// MaxNameLength — наибольшая длина названия в символах.
	MaxNameLength = 200

	// maxMetadataSize — наибольший размер метаинформации.
	maxMetadataSize = 64 << 10
)

// Ошибки проверки записи.
var (
	// ErrEmptyName возвращается, если у записи нет названия.
	ErrEmptyName = errors.New("у записи должно быть название")
	// ErrInvalidName возвращается, если название слишком длинное или в нём есть
	// управляющие символы.
	ErrInvalidName = fmt.Errorf("название должно занимать одну строку не длиннее %d символов", MaxNameLength)
	// ErrInvalidMetadata возвращается, если метаинформация слишком большая или это
	// не текст.
	ErrInvalidMetadata = fmt.Errorf("метаинформация должна быть текстом в UTF-8 не больше %d КиБ", maxMetadataSize>>10)
	// ErrInvalidField возвращается, если значение не подходит полю.
	ErrInvalidField = errors.New("недопустимое значение поля")
	// ErrUnknownField возвращается, если у данных этого типа нет поля с таким
	// именем или его нельзя изменить.
	ErrUnknownField = errors.New("у записи нет такого поля")
	// ErrTooLarge возвращается, если содержимое больше [MaxContentSize].
	ErrTooLarge = fmt.Errorf("содержимое записи не должно превышать %d МиБ", MaxContentSize>>20)
	// ErrMalformed возвращается, если сохранённую запись не удалось разобрать.
	ErrMalformed = errors.New("содержимое записи повреждено")
)

// Secret — запись пользователя.
type Secret struct {
	// Name — название, по которому пользователь находит запись.
	Name string
	// Metadata — произвольный текст: сайт, владелец, банк, список одноразовых
	// кодов восстановления и всё, что не подошло другим полям.
	Metadata string
	// Payload — содержимое записи.
	Payload Payload
}

// Payload — содержимое записи одного из типов.
type Payload interface {
	// Kind возвращает тип данных.
	Kind() Kind
	// Hint возвращает краткое описание для списка записей. Секретных значений в
	// нём нет.
	Hint() string
	// Fields возвращает поля в порядке показа.
	Fields() []Field
	// SetField задаёт значение поля по имени. Значение приводится к виду, в
	// котором его хранят; допустимо ли оно, проверяет Validate.
	SetField(name, value string) error
	// Validate проверяет содержимое целиком.
	Validate() error
	// Clone возвращает копию, изменение полей которой не затрагивает оригинал.
	Clone() Payload
}

// Field — поле содержимого в текстовом виде.
type Field struct {
	// Name — имя поля в командах, например password.
	Name string
	// Label — подпись для показа пользователю.
	Label string
	// Format — в каком виде вводить значение, если по подписи этого не понять.
	Format string
	// Value — значение.
	Value string
	// Sensitive — значение нельзя показывать, пока пользователь об этом не
	// попросит.
	Sensitive bool
	// Multiline — значение может занимать несколько строк.
	Multiline bool
	// Optional — поле можно не заполнять.
	Optional bool
	// ReadOnly — значение вычисляется, задать его нельзя.
	ReadOnly bool
}

// header — часть записи, которая хранится в JSON.
type header struct {
	Kind     Kind            `json:"kind"`
	Name     string          `json:"name"`
	Metadata string          `json:"metadata,omitempty"`
	Data     json.RawMessage `json:"data"`
}

// headerSize — размер поля с длиной заголовка.
const headerSize = 4

// Validate проверяет, что запись можно сохранить.
func (s Secret) Validate() error {
	if strings.TrimSpace(s.Name) == "" {
		return ErrEmptyName
	}

	if utf8.RuneCountInString(s.Name) > MaxNameLength || !isLine(s.Name) {
		return ErrInvalidName
	}

	if len(s.Metadata) > maxMetadataSize || !utf8.ValidString(s.Metadata) {
		return ErrInvalidMetadata
	}

	if s.Payload == nil {
		return ErrUnknownKind
	}

	// JSON заменил бы байты, которые не складываются в UTF-8, и значение молча
	// испортилось бы, поэтому такие значения отклоняются сразу.
	for _, field := range s.Payload.Fields() {
		if !utf8.ValidString(field.Value) {
			return fmt.Errorf("%w «%s»: это не текст в UTF-8", ErrInvalidField, field.Label)
		}

		if !field.Multiline && !isLine(field.Value) {
			return fmt.Errorf("%w «%s»: оно должно занимать одну строку", ErrInvalidField, field.Label)
		}
	}

	return s.Payload.Validate()
}

// Equal сообщает, совпадает ли содержимое двух записей.
func (s Secret) Equal(other Secret) bool {
	a, errA := s.MarshalBinary()
	b, errB := other.MarshalBinary()

	return errA == nil && errB == nil && bytes.Equal(a, b)
}

// MarshalBinary переводит запись в байты, которые затем шифрует клиент:
//
//	4 байта    длина заголовка, старший байт первый
//	заголовок  JSON: тип, название, метаинформация и поля
//	остаток    содержимое файла, только у типа binary
//
// Файл хранится вне JSON, чтобы не раздувать его кодировкой base64.
func (s Secret) MarshalBinary() ([]byte, error) {
	if s.Payload == nil {
		return nil, ErrUnknownKind
	}

	data, err := json.Marshal(s.Payload)
	if err != nil {
		return nil, fmt.Errorf("encode %s payload: %w", s.Payload.Kind(), err)
	}

	head, err := json.Marshal(header{Kind: s.Payload.Kind(), Name: s.Name, Metadata: s.Metadata, Data: data})
	if err != nil {
		return nil, fmt.Errorf("encode secret header: %w", err)
	}

	var tail []byte
	if file, ok := s.Payload.(*Binary); ok {
		tail = file.Content
	}

	raw := make([]byte, 0, headerSize+len(head)+len(tail))
	raw = binary.BigEndian.AppendUint32(raw, uint32(len(head)))
	raw = append(raw, head...)

	return append(raw, tail...), nil
}

// UnmarshalBinary восстанавливает запись из байтов, полученных от
// [Secret.MarshalBinary]. Для данных незнакомого типа возвращает
// [ErrUnknownKind], для испорченных — [ErrMalformed].
func (s *Secret) UnmarshalBinary(raw []byte) error {
	if len(raw) < headerSize {
		return ErrMalformed
	}

	size := uint64(binary.BigEndian.Uint32(raw))
	raw = raw[headerSize:]

	if size > uint64(len(raw)) {
		return ErrMalformed
	}

	var head header
	if err := json.Unmarshal(raw[:size], &head); err != nil {
		return fmt.Errorf("%w: %w", ErrMalformed, err)
	}

	payload, err := New(head.Kind)
	if err != nil {
		return err
	}

	if err := json.Unmarshal(head.Data, payload); err != nil {
		return fmt.Errorf("%w: %w", ErrMalformed, err)
	}

	if file, ok := payload.(*Binary); ok {
		file.Content = bytes.Clone(raw[size:])
	}

	*s = Secret{Name: head.Name, Metadata: head.Metadata, Payload: payload}

	return nil
}

// isLine сообщает, что строка умещается в одну строку экрана: в ней нет
// переводов строки и других управляющих символов.
func isLine(s string) bool {
	return !strings.ContainsFunc(s, unicode.IsControl)
}

// unknownField возвращает ошибку обращения к полю, которого у типа нет.
func unknownField(kind Kind, name string) error {
	return fmt.Errorf("%w: %q (тип «%s»)", ErrUnknownField, name, kind.Title())
}
