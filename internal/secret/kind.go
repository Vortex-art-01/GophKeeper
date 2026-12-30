package secret

import (
	"errors"
	"fmt"
	"strings"
)

// Kind — тип приватных данных.
type Kind string

// Типы данных, которые умеет хранить GophKeeper.
const (
	// KindPassword — пара логин и пароль.
	KindPassword Kind = "password"
	// KindText — произвольный текст.
	KindText Kind = "text"
	// KindBinary — произвольные двоичные данные, например файл с ключом.
	KindBinary Kind = "binary"
	// KindCard — данные банковской карты.
	KindCard Kind = "card"
	// KindOTP — секрет, по которому вычисляются одноразовые коды.
	KindOTP Kind = "otp"
)

// ErrUnknownKind возвращается для типа данных, которого эта версия программы не
// знает. Такую запись мог создать более новый клиент.
var ErrUnknownKind = errors.New("неизвестный тип данных")

// Kinds возвращает все типы данных в том порядке, в каком их показывают
// пользователю.
func Kinds() []Kind {
	return []Kind{KindPassword, KindText, KindBinary, KindCard, KindOTP}
}

// ParseKind переводит строку в тип данных.
func ParseKind(s string) (Kind, error) {
	kind := Kind(strings.ToLower(strings.TrimSpace(s)))
	if _, err := New(kind); err != nil {
		return "", err
	}

	return kind, nil
}

// Title возвращает название типа для показа пользователю.
func (k Kind) Title() string {
	switch k {
	case KindPassword:
		return "Логин и пароль"
	case KindText:
		return "Текст"
	case KindBinary:
		return "Файл"
	case KindCard:
		return "Банковская карта"
	case KindOTP:
		return "Одноразовые коды"
	default:
		return string(k)
	}
}

// New возвращает пустые данные указанного типа. Поля, у которых есть
// общепринятые значения, уже заполнены.
func New(kind Kind) (Payload, error) {
	switch kind {
	case KindPassword:
		return &Credentials{}, nil
	case KindText:
		return &Text{}, nil
	case KindBinary:
		return &Binary{}, nil
	case KindCard:
		return &Card{}, nil
	case KindOTP:
		return newOTP(), nil
	default:
		return nil, fmt.Errorf("%w: %q", ErrUnknownKind, string(kind))
	}
}
