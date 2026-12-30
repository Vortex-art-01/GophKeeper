package vaultcrypto

import (
	"crypto/rand"
	"errors"
	"fmt"

	"golang.org/x/crypto/chacha20poly1305"
)

// formatVersion — версия формата шифртекста. Стоит первым байтом, чтобы формат
// можно было сменить, не потеряв старые записи.
const formatVersion = 1

// Overhead — на сколько байт шифртекст длиннее исходных данных.
const Overhead = 1 + chacha20poly1305.NonceSizeX + chacha20poly1305.Overhead

// Открытые данные, которые проверяются вместе с шифртекстом. Они привязывают
// его к назначению, а запись — ещё и к идентификатору: сервер не сможет выдать
// содержимое одной записи за другую.
const (
	aadVaultKey = "gophkeeper/v1/vault-key"
	aadRecord   = "gophkeeper/v1/record/"
)

// Ошибки расшифровки.
var (
	// ErrDecrypt возвращается, если ключ не подходит или шифртекст изменили.
	ErrDecrypt = errors.New("не удалось расшифровать данные: неверный ключ или данные повреждены")
	// ErrUnsupportedFormat возвращается для шифртекста неизвестной версии.
	ErrUnsupportedFormat = errors.New("данные зашифрованы более новой версией программы")
)

// VaultKey — случайный ключ, которым зашифрованы все записи пользователя.
type VaultKey struct {
	key [KeySize]byte
}

// NewVaultKey создаёт случайный ключ хранилища.
func NewVaultKey() *VaultKey {
	key := &VaultKey{}
	rand.Read(key.key[:])

	return key
}

// Seal шифрует содержимое записи и привязывает его к её идентификатору.
func (k *VaultKey) Seal(recordID string, plaintext []byte) ([]byte, error) {
	return seal(k.key[:], plaintext, aadRecord+recordID)
}

// Open расшифровывает содержимое записи recordID. Если ключ не подходит,
// шифртекст изменён или принадлежит другой записи, возвращает [ErrDecrypt].
func (k *VaultKey) Open(recordID string, sealed []byte) ([]byte, error) {
	return open(k.key[:], sealed, aadRecord+recordID)
}

// Wipe стирает ключ из памяти. После вызова им нельзя пользоваться.
func (k *VaultKey) Wipe() {
	clear(k.key[:])
}

// seal шифрует данные и собирает шифртекст в формате пакета.
func seal(key, plaintext []byte, aad string) ([]byte, error) {
	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		return nil, fmt.Errorf("create cipher: %w", err)
	}

	// Одноразовое число длиной 24 байта можно выбирать случайно: вероятность
	// повтора ничтожна при любом мыслимом числе записей.
	sealed := make([]byte, 1+aead.NonceSize(), len(plaintext)+Overhead)
	sealed[0] = formatVersion
	nonce := sealed[1:]
	rand.Read(nonce)

	return aead.Seal(sealed, nonce, plaintext, []byte(aad)), nil
}

// open разбирает шифртекст и расшифровывает его.
func open(key, sealed []byte, aad string) ([]byte, error) {
	if len(sealed) < Overhead {
		return nil, ErrDecrypt
	}

	if sealed[0] != formatVersion {
		return nil, ErrUnsupportedFormat
	}

	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		return nil, fmt.Errorf("create cipher: %w", err)
	}

	nonce, ciphertext := sealed[1:1+aead.NonceSize()], sealed[1+aead.NonceSize():]

	plaintext, err := aead.Open(nil, nonce, ciphertext, []byte(aad))
	if err != nil {
		return nil, ErrDecrypt
	}

	return plaintext, nil
}
