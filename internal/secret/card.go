package secret

import (
	"errors"
	"regexp"
	"strings"
)

// Ошибки проверки банковской карты.
var (
	// ErrInvalidCardNumber возвращается, если номер неправильной длины или в нём
	// опечатка: последняя цифра не сходится с остальными.
	ErrInvalidCardNumber = errors.New("номер карты должен состоять из 12–19 цифр и проходить проверку Луна")
	// ErrInvalidExpiry возвращается, если срок действия не удалось разобрать.
	ErrInvalidExpiry = errors.New("срок действия карты должен иметь вид ММ/ГГ")
	// ErrInvalidCVV возвращается, если код проверки не из 3 или 4 цифр.
	ErrInvalidCVV = errors.New("код проверки карты должен состоять из 3 или 4 цифр")
)

var (
	cardNumberPattern = regexp.MustCompile(`^\d{12,19}$`)
	cvvPattern        = regexp.MustCompile(`^\d{3,4}$`)

	// expiryPattern допускает 12/28, 12/2028, 1228 и те же варианты с дефисом.
	expiryPattern = regexp.MustCompile(`^(0[1-9]|1[0-2])[/-]?(?:20)?(\d{2})$`)
)

// Card — данные банковской карты.
type Card struct {
	// Number — номер карты, одни цифры.
	Number string `json:"number"`
	// Holder — имя владельца.
	Holder string `json:"holder,omitempty"`
	// Expiry — срок действия в виде ММ/ГГ.
	Expiry string `json:"expiry,omitempty"`
	// CVV — код проверки с оборота карты.
	CVV string `json:"cvv,omitempty"`
}

// Kind возвращает [KindCard].
func (*Card) Kind() Kind { return KindCard }

// Hint возвращает последние четыре цифры номера и срок действия.
func (c *Card) Hint() string {
	last := c.Number
	if len(last) > 4 {
		last = last[len(last)-4:]
	}

	if c.Expiry == "" {
		return "•••• " + last
	}

	return "•••• " + last + ", до " + c.Expiry
}

// Fields возвращает реквизиты карты.
func (c *Card) Fields() []Field {
	return []Field{
		{Name: "number", Label: "Номер карты", Value: c.Number, Sensitive: true},
		{Name: "holder", Label: "Владелец", Value: c.Holder, Optional: true},
		{Name: "expiry", Label: "Срок действия", Format: "ММ/ГГ", Value: c.Expiry, Optional: true},
		{Name: "cvv", Label: "CVV", Value: c.CVV, Sensitive: true, Optional: true},
	}
}

// SetField задаёт реквизит карты. Пробелы и дефисы в номере он убирает, а срок
// действия приводит к виду ММ/ГГ.
func (c *Card) SetField(name, value string) error {
	switch name {
	case "number":
		c.Number = strings.NewReplacer(" ", "", "-", "").Replace(value)
	case "holder":
		c.Holder = strings.TrimSpace(value)
	case "expiry":
		value = strings.TrimSpace(value)
		if m := expiryPattern.FindStringSubmatch(value); m != nil {
			value = m[1] + "/" + m[2]
		}

		c.Expiry = value
	case "cvv":
		c.CVV = strings.TrimSpace(value)
	default:
		return unknownField(c.Kind(), name)
	}

	return nil
}

// Validate проверяет реквизиты. Обязателен только номер; срок действия может
// быть и в прошлом — пользователь вправе хранить старую карту.
func (c *Card) Validate() error {
	if !cardNumberPattern.MatchString(c.Number) || !luhnValid(c.Number) {
		return ErrInvalidCardNumber
	}

	if c.Expiry != "" && !expiryPattern.MatchString(c.Expiry) {
		return ErrInvalidExpiry
	}

	if c.CVV != "" && !cvvPattern.MatchString(c.CVV) {
		return ErrInvalidCVV
	}

	return nil
}

// Clone возвращает копию.
func (c *Card) Clone() Payload {
	clone := *c

	return &clone
}

// luhnValid проверяет контрольную цифру номера по алгоритму Луна. Проверка
// ловит опечатку в одной цифре и перестановку соседних. Номер должен состоять из
// цифр.
func luhnValid(number string) bool {
	sum := 0

	for i := range len(number) {
		// Удваивается каждая вторая цифра, считая справа.
		digit := int(number[len(number)-1-i] - '0')
		if i%2 == 1 {
			digit *= 2
			if digit > 9 {
				digit -= 9
			}
		}

		sum += digit
	}

	return sum%10 == 0
}
