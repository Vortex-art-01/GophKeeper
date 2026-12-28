// Package protocol собирает правила, о которых клиент и сервер договариваются
// помимо описания gRPC-методов: пределы размеров, вид токена в метаданных и
// допустимые логины.
package protocol

import (
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

const (
	// AuthKeySize — размер ключа аутентификации в байтах.
	AuthKeySize = 32

	// MaxPayloadSize — наибольший размер зашифрованного содержимого одной записи.
	MaxPayloadSize = 16 << 20

	// PageBytes — объём содержимого, набрав который сервер заканчивает страницу
	// изменений.
	PageBytes = 4 << 20

	// MaxMessageSize — предел размера одного сообщения gRPC. Самое большое из них
	// — страница изменений: запись, на которой набирается PageBytes, попадает в
	// неё целиком. Мебибайт сверху оставлен на служебные поля.
	MaxMessageSize = PageBytes + MaxPayloadSize + 1<<20
)

const (
	// AuthorizationKey — ключ метаданных gRPC, в котором передаётся токен сессии.
	AuthorizationKey = "authorization"

	// bearerPrefix стоит в метаданных перед токеном.
	bearerPrefix = "Bearer "
)

// maxLoginLength — наибольшая длина логина в символах.
const maxLoginLength = 64

// ErrInvalidLogin возвращает [NormalizeLogin] для логина, который не подходит.
var ErrInvalidLogin = errors.New("логин должен содержать от 1 до 64 символов без пробелов")

// NormalizeLogin приводит логин к виду, в котором его хранит и сравнивает
// сервер: без пробелов по краям, в нижнем регистре, в нормальной форме Unicode.
// Так один и тот же логин, набранный на разных платформах, остаётся одним
// логином.
func NormalizeLogin(login string) (string, error) {
	if !utf8.ValidString(login) {
		return "", ErrInvalidLogin
	}

	login = strings.ToLower(norm.NFKC.String(strings.TrimSpace(login)))

	if n := utf8.RuneCountInString(login); n == 0 || n > maxLoginLength {
		return "", ErrInvalidLogin
	}

	for _, r := range login {
		if unicode.IsSpace(r) || !unicode.IsPrint(r) {
			return "", ErrInvalidLogin
		}
	}

	return login, nil
}

// FormatBearer возвращает значение метаданных [AuthorizationKey] для токена.
func FormatBearer(token string) string {
	return bearerPrefix + token
}

// ParseBearer достаёт токен из значения метаданных [AuthorizationKey]. Второе
// возвращаемое значение — удалось ли это сделать.
func ParseBearer(value string) (string, bool) {
	if len(value) <= len(bearerPrefix) || !strings.EqualFold(value[:len(bearerPrefix)], bearerPrefix) {
		return "", false
	}

	return value[len(bearerPrefix):], true
}
