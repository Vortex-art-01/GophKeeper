// Package otp вычисляет одноразовые коды TOTP (RFC 6238) — те же, что показывают
// приложения-аутентификаторы, — и разбирает ссылки otpauth://, которые сервисы
// прячут в QR-код.
//
// Коды по счётчику (HOTP, RFC 4226) пакет не поддерживает: после каждого кода
// счётчик пришлось бы увеличивать сразу на всех устройствах пользователя.
package otp

import (
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Algorithm — хеш-функция, на которой построен код.
type Algorithm string

// Поддерживаемые алгоритмы. Слабость SHA-1 к коллизиям на HMAC не
// распространяется, поэтому сервисы до сих пор используют его по умолчанию.
const (
	// SHA1 — код построен на HMAC-SHA-1.
	SHA1 Algorithm = "SHA1"
	// SHA256 — код построен на HMAC-SHA-256.
	SHA256 Algorithm = "SHA256"
	// SHA512 — код построен на HMAC-SHA-512.
	SHA512 Algorithm = "SHA512"
)

// Значения, которые подразумеваются, если сервис не указал других.
const (
	// DefaultAlgorithm — алгоритм по умолчанию.
	DefaultAlgorithm = SHA1
	// DefaultDigits — длина кода по умолчанию.
	DefaultDigits = 6
	// DefaultPeriod — период действия кода по умолчанию, в секундах.
	DefaultPeriod = 30
)

const (
	minDigits = 6
	maxDigits = 8
	maxPeriod = 24 * 60 * 60
)

// Ошибки проверки настроек.
var (
	// ErrInvalidSecret возвращается, если секрет пуст или записан не в base32.
	ErrInvalidSecret = errors.New("секрет одноразовых кодов должен быть строкой в кодировке base32")
	// ErrInvalidAlgorithm возвращается, если алгоритм не поддерживается.
	ErrInvalidAlgorithm = errors.New("алгоритм одноразовых кодов должен быть SHA1, SHA256 или SHA512")
	// ErrInvalidDigits возвращается, если длина кода вне допустимых границ.
	ErrInvalidDigits = errors.New("длина одноразового кода должна быть от 6 до 8 цифр")
	// ErrInvalidPeriod возвращается, если период кода вне допустимых границ.
	ErrInvalidPeriod = errors.New("период одноразового кода должен быть от 1 секунды до суток")
	// ErrInvalidURI возвращается, если строка не похожа на ссылку с настройками
	// одноразовых кодов.
	ErrInvalidURI = errors.New("ссылка должна начинаться с otpauth://totp/ и содержать параметр secret")
	// ErrHOTP возвращается для ссылок на коды, которые зависят от счётчика, а не от
	// времени.
	ErrHOTP = errors.New("коды по счётчику (HOTP) не поддерживаются, только по времени (TOTP)")
)

// Key — настройки, по которым сервис и пользователь вычисляют одинаковые коды.
type Key struct {
	// Secret — общий секрет в кодировке base32.
	Secret string
	// Issuer — сервис, который выдал секрет.
	Issuer string
	// Account — учётная запись в этом сервисе.
	Account string
	// Algorithm — хеш-функция.
	Algorithm Algorithm
	// Digits — число цифр в коде.
	Digits int
	// Period — срок жизни кода в секундах.
	Period int
}

// Code — одноразовый код.
type Code struct {
	// Value — сам код, при необходимости дополненный нулями слева.
	Value string
	// ExpiresAt — момент, когда код сменится следующим.
	ExpiresAt time.Time
}

// NormalizeSecret приводит секрет к виду, в котором его хранят: верхний регистр,
// без пробелов, дефисов и дополнения. Сервисы показывают секрет по-разному,
// чаще всего группами по четыре символа.
func NormalizeSecret(secret string) string {
	return strings.TrimRight(strings.ToUpper(strings.NewReplacer(" ", "", "-", "").Replace(secret)), "=")
}

// Validate проверяет, что по настройкам можно вычислить код.
func (k Key) Validate() error {
	if _, err := decodeSecret(k.Secret); err != nil {
		return err
	}

	if _, err := k.Algorithm.hash(); err != nil {
		return err
	}

	if k.Digits < minDigits || k.Digits > maxDigits {
		return ErrInvalidDigits
	}

	if k.Period < 1 || k.Period > maxPeriod {
		return ErrInvalidPeriod
	}

	return nil
}

// Code возвращает код, действующий в момент now.
func (k Key) Code(now time.Time) (Code, error) {
	if err := k.Validate(); err != nil {
		return Code{}, err
	}

	// Настройки только что проверены, поэтому ошибок здесь быть не может.
	secret, _ := decodeSecret(k.Secret)
	newHash, _ := k.Algorithm.hash()

	step := now.Unix() / int64(k.Period)

	return Code{
		Value:     hotp(newHash, secret, uint64(step), k.Digits),
		ExpiresAt: time.Unix((step+1)*int64(k.Period), 0),
	}, nil
}

// ParseURI разбирает ссылку вида
//
//	otpauth://totp/Сервис:учётная-запись?secret=JBSWY3DP&issuer=Сервис&digits=6&period=30
//
// Параметры, которых в ссылке нет, получают значения по умолчанию.
func ParseURI(raw string) (Key, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !strings.EqualFold(u.Scheme, "otpauth") {
		// Текст ошибки url.Parse содержит саму ссылку, а в ней секрет, поэтому
		// наружу он не передаётся.
		return Key{}, ErrInvalidURI
	}

	switch strings.ToLower(u.Host) {
	case "totp":
	case "hotp":
		return Key{}, ErrHOTP
	default:
		return Key{}, ErrInvalidURI
	}

	query := u.Query()

	key := Key{
		Secret:    NormalizeSecret(query.Get("secret")),
		Issuer:    query.Get("issuer"),
		Algorithm: DefaultAlgorithm,
		Digits:    DefaultDigits,
		Period:    DefaultPeriod,
	}

	// Метка — «сервис:учётная запись» или просто «учётная запись».
	label := strings.TrimPrefix(u.Path, "/")
	if issuer, account, ok := strings.Cut(label, ":"); ok {
		key.Account = strings.TrimSpace(account)
		if key.Issuer == "" {
			key.Issuer = strings.TrimSpace(issuer)
		}
	} else {
		key.Account = strings.TrimSpace(label)
	}

	if v := query.Get("algorithm"); v != "" {
		key.Algorithm = Algorithm(strings.ToUpper(v))
	}

	if v := query.Get("digits"); v != "" {
		if key.Digits, err = strconv.Atoi(v); err != nil {
			return Key{}, ErrInvalidDigits
		}
	}

	if v := query.Get("period"); v != "" {
		if key.Period, err = strconv.Atoi(v); err != nil {
			return Key{}, ErrInvalidPeriod
		}
	}

	if err := key.Validate(); err != nil {
		return Key{}, err
	}

	return key, nil
}

// hash возвращает конструктор хеш-функции алгоритма.
func (a Algorithm) hash() (func() hash.Hash, error) {
	switch a {
	case SHA1:
		return sha1.New, nil
	case SHA256:
		return sha256.New, nil
	case SHA512:
		return sha512.New, nil
	default:
		return nil, ErrInvalidAlgorithm
	}
}

// decodeSecret переводит секрет из base32 в байты.
func decodeSecret(secret string) ([]byte, error) {
	raw, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(NormalizeSecret(secret))
	if err != nil || len(raw) == 0 {
		return nil, ErrInvalidSecret
	}

	return raw, nil
}

// hotp вычисляет код для значения счётчика по RFC 4226. В TOTP счётчиком служит
// номер периода.
func hotp(newHash func() hash.Hash, secret []byte, counter uint64, digits int) string {
	var message [8]byte
	binary.BigEndian.PutUint64(message[:], counter)

	mac := hmac.New(newHash, secret)
	mac.Write(message[:])
	sum := mac.Sum(nil)

	// Младшие четыре бита хеша указывают, откуда взять четыре байта кода.
	// Старший бит отбрасывается, чтобы результат не зависел от знака.
	offset := sum[len(sum)-1] & 0x0f
	value := binary.BigEndian.Uint32(sum[offset:]) & 0x7fffffff

	modulus := uint32(1)
	for range digits {
		modulus *= 10
	}

	return fmt.Sprintf("%0*d", digits, value%modulus)
}
