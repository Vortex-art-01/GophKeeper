package secret

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Vortex-art-01/GophKeeper/internal/otp"
)

// OTP — секрет, по которому вычисляются одноразовые коды TOTP.
type OTP struct {
	// Secret — общий секрет в кодировке base32.
	Secret string `json:"secret"`
	// Issuer — сервис, который выдал секрет.
	Issuer string `json:"issuer,omitempty"`
	// Account — учётная запись в этом сервисе.
	Account string `json:"account,omitempty"`
	// Algorithm — хеш-функция: SHA1, SHA256 или SHA512.
	Algorithm string `json:"algorithm"`
	// Digits — число цифр в коде.
	Digits int `json:"digits"`
	// Period — срок жизни кода в секундах.
	Period int `json:"period"`
}

// newOTP возвращает настройки, которые использует большинство сервисов.
func newOTP() *OTP {
	return &OTP{Algorithm: string(otp.DefaultAlgorithm), Digits: otp.DefaultDigits, Period: otp.DefaultPeriod}
}

// Kind возвращает [KindOTP].
func (*OTP) Kind() Kind { return KindOTP }

// Hint возвращает сервис и учётную запись.
func (o *OTP) Hint() string {
	if o.Issuer == "" || o.Account == "" {
		return o.Issuer + o.Account
	}

	return o.Issuer + ", " + o.Account
}

// Fields возвращает секрет и настройки кодов.
func (o *OTP) Fields() []Field {
	return []Field{
		{Name: "secret", Label: "Секрет", Format: "base32 или ссылка otpauth://", Value: o.Secret, Sensitive: true},
		{Name: "issuer", Label: "Сервис", Value: o.Issuer, Optional: true},
		{Name: "account", Label: "Учётная запись", Value: o.Account, Optional: true},
		{Name: "algorithm", Label: "Алгоритм", Format: "SHA1, SHA256 или SHA512", Value: o.Algorithm},
		{Name: "digits", Label: "Цифр в коде", Value: strconv.Itoa(o.Digits)},
		{Name: "period", Label: "Период", Format: "в секундах", Value: strconv.Itoa(o.Period)},
	}
}

// SetField задаёт секрет или настройку. Если вместо секрета передана ссылка
// otpauth://, из неё берутся сразу все поля.
func (o *OTP) SetField(name, value string) error {
	value = strings.TrimSpace(value)

	switch name {
	case "secret":
		return o.setSecret(value)
	case "issuer":
		o.Issuer = value
	case "account":
		o.Account = value
	case "algorithm":
		o.Algorithm = strings.ToUpper(value)
	case "digits":
		return setInt(&o.Digits, value, otp.ErrInvalidDigits)
	case "period":
		return setInt(&o.Period, value, otp.ErrInvalidPeriod)
	default:
		return unknownField(o.Kind(), name)
	}

	return nil
}

// Validate проверяет, что по настройкам можно вычислить код.
func (o *OTP) Validate() error {
	return o.key().Validate()
}

// Clone возвращает копию.
func (o *OTP) Clone() Payload {
	clone := *o

	return &clone
}

// Code возвращает одноразовый код, действующий в момент now.
func (o *OTP) Code(now time.Time) (otp.Code, error) {
	return o.key().Code(now)
}

// setSecret задаёт секрет или, если это ссылка otpauth://, все поля сразу.
func (o *OTP) setSecret(value string) error {
	if !strings.HasPrefix(strings.ToLower(value), "otpauth:") {
		o.Secret = otp.NormalizeSecret(value)

		return nil
	}

	key, err := otp.ParseURI(value)
	if err != nil {
		return err
	}

	*o = OTP{
		Secret:    key.Secret,
		Issuer:    key.Issuer,
		Account:   key.Account,
		Algorithm: string(key.Algorithm),
		Digits:    key.Digits,
		Period:    key.Period,
	}

	return nil
}

// key возвращает настройки в виде, понятном пакету otp.
func (o *OTP) key() otp.Key {
	return otp.Key{
		Secret:    o.Secret,
		Issuer:    o.Issuer,
		Account:   o.Account,
		Algorithm: otp.Algorithm(o.Algorithm),
		Digits:    o.Digits,
		Period:    o.Period,
	}
}

// setInt разбирает число и записывает его в dst.
func setInt(dst *int, value string, invalid error) error {
	n, err := strconv.Atoi(value)
	if err != nil {
		return fmt.Errorf("%w: %q — не число", invalid, value)
	}

	*dst = n

	return nil
}
