// Package vaultcrypto шифрует данные пользователя на стороне клиента. Сервер
// видит только результат.
//
// Из мастер-пароля и случайной соли функция Argon2id получает корневой ключ, а
// HKDF делает из него два независимых:
//
//	мастер-пароль ── Argon2id ──► корневой ключ ─┬─ HKDF ──► ключ аутентификации ──► сервер
//	                                             └─ HKDF ──► ключ обёртки
//	                                                              │ шифрует
//	                              случайный ключ хранилища ◄──────┘
//	                                             │ шифрует
//	                                             └──► записи пользователя
//
// Ключ аутентификации клиент отправляет серверу вместо пароля. Узнать по нему
// ключ обёртки нельзя, поэтому прочитать данные не может ни сервер, ни тот, кто
// украл его базу: ему остаётся подбирать мастер-пароль, каждый раз вычисляя
// Argon2id.
//
// Записи шифрует не ключ из пароля, а случайный ключ хранилища. Сервер хранит
// его зашифрованным и отдаёт при входе — так данные расшифровывает любой клиент,
// который знает мастер-пароль.
//
// Все шифртексты получены алгоритмом XChaCha20-Poly1305 и начинаются с номера
// версии формата:
//
//	1 байт    версия формата
//	24 байта  случайное одноразовое число
//	остаток   шифртекст и 16 байт кода аутентичности
package vaultcrypto

import (
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"

	"golang.org/x/crypto/argon2"
	"golang.org/x/text/unicode/norm"
)

const (
	// KeySize — размер всех ключей в байтах.
	KeySize = 32

	// saltSize — размер соли, которую клиент выбирает при регистрации.
	saltSize = 16
)

// Параметры Argon2id, с которыми регистрируются новые пользователи: второй
// вариант, рекомендованный RFC 9106.
const (
	defaultTime    = 3
	defaultMemory  = 64 << 10
	defaultThreads = 4
)

// Границы, в которых клиент принимает параметры от сервера. Нижние не дают
// подменённому серверу выманить ключ, который легко перебрать, верхние — занять
// всю память или процессор клиента. Нижние значения памяти и числа проходов —
// минимум, рекомендованный OWASP.
const (
	minSaltSize = 16
	maxSaltSize = 64
	minTime     = 2
	maxTime     = 16
	minMemory   = 19 << 10
	maxMemory   = 512 << 10
	maxThreads  = 16
)

// Назначения ключей для HKDF. Разные строки дают независимые ключи.
const (
	infoAuth = "gophkeeper/v1/auth"
	infoWrap = "gophkeeper/v1/wrap"
)

// ErrInvalidKDFParams возвращается, если параметры Argon2id выходят за
// допустимые границы.
var ErrInvalidKDFParams = errors.New("недопустимые параметры вывода ключей")

// KDFParams — параметры функции Argon2id. Они не секретны: сервер хранит их и
// сообщает клиенту перед входом.
type KDFParams struct {
	// Salt — случайная соль пользователя.
	Salt []byte
	// Time — число проходов.
	Time uint32
	// Memory — объём памяти в КиБ.
	Memory uint32
	// Threads — число потоков.
	Threads uint8
}

// NewKDFParams возвращает параметры для нового пользователя со случайной солью.
func NewKDFParams() KDFParams {
	salt := make([]byte, saltSize)
	rand.Read(salt)

	return KDFParams{Salt: salt, Time: defaultTime, Memory: defaultMemory, Threads: defaultThreads}
}

// Validate проверяет, что параметры не слабее и не тяжелее допустимых.
func (p KDFParams) Validate() error {
	switch {
	case len(p.Salt) < minSaltSize || len(p.Salt) > maxSaltSize:
		return fmt.Errorf("%w: соль длиной %d байт", ErrInvalidKDFParams, len(p.Salt))
	case p.Time < minTime || p.Time > maxTime:
		return fmt.Errorf("%w: число проходов %d", ErrInvalidKDFParams, p.Time)
	case p.Memory < minMemory || p.Memory > maxMemory:
		return fmt.Errorf("%w: память %d КиБ", ErrInvalidKDFParams, p.Memory)
	case p.Threads < 1 || p.Threads > maxThreads:
		return fmt.Errorf("%w: число потоков %d", ErrInvalidKDFParams, p.Threads)
	}

	return nil
}

// MasterKey — ключи, полученные из мастер-пароля. Живут только в памяти клиента.
type MasterKey struct {
	auth [KeySize]byte
	wrap [KeySize]byte
}

// DeriveMasterKey выводит ключи из мастер-пароля. Вычисление намеренно долгое —
// десятые доли секунды.
//
// Пароль приводится к нормальной форме NFC: одна и та же буква «й» на разных
// платформах может прийти разными байтами, а войти пользователь должен
// отовсюду.
func DeriveMasterKey(password []byte, params KDFParams) (*MasterKey, error) {
	if err := params.Validate(); err != nil {
		return nil, err
	}

	// Append, в отличие от Bytes, всегда возвращает новый срез. Это важно: ниже
	// копия стирается, а пароль вызывающего должен остаться нетронутым.
	normalized := norm.NFC.Append(nil, password...)
	root := argon2.IDKey(normalized, params.Salt, params.Time, params.Memory, params.Threads, KeySize)

	defer clear(normalized)
	defer clear(root)

	key := &MasterKey{}
	if err := expand(key.auth[:], root, infoAuth); err != nil {
		return nil, err
	}

	if err := expand(key.wrap[:], root, infoWrap); err != nil {
		return nil, err
	}

	return key, nil
}

// AuthKey возвращает ключ аутентификации — его клиент отправляет серверу вместо
// мастер-пароля.
func (k *MasterKey) AuthKey() []byte {
	return append([]byte(nil), k.auth[:]...)
}

// WrapVaultKey шифрует ключ хранилища для передачи серверу.
func (k *MasterKey) WrapVaultKey(key *VaultKey) ([]byte, error) {
	return seal(k.wrap[:], key.key[:], aadVaultKey)
}

// UnwrapVaultKey расшифровывает ключ хранилища, полученный от сервера. Если
// ключи выведены из другого мастер-пароля, возвращает [ErrDecrypt].
func (k *MasterKey) UnwrapVaultKey(wrapped []byte) (*VaultKey, error) {
	raw, err := open(k.wrap[:], wrapped, aadVaultKey)
	if err != nil {
		return nil, err
	}

	defer clear(raw)

	if len(raw) != KeySize {
		return nil, ErrDecrypt
	}

	key := &VaultKey{}
	copy(key.key[:], raw)

	return key, nil
}

// Wipe стирает ключи из памяти. После вызова ими нельзя пользоваться.
func (k *MasterKey) Wipe() {
	clear(k.auth[:])
	clear(k.wrap[:])
}

// expand получает из корневого ключа ключ для назначения info.
func expand(dst, root []byte, info string) error {
	key, err := hkdf.Expand(sha256.New, root, info, len(dst))
	if err != nil {
		return fmt.Errorf("derive key %q: %w", info, err)
	}

	copy(dst, key)
	clear(key)

	return nil
}
