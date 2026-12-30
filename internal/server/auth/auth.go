// Package auth регистрирует пользователей, открывает им сессии и проверяет
// токены.
//
// Мастер-пароль сервис не видит. Вместо него клиент присылает ключ
// аутентификации, выведенный из пароля функцией Argon2id, а сервис хранит от
// этого ключа хеш bcrypt.
//
// Сессию подтверждает случайный токен. В базе лежит только его хеш, поэтому по
// украденной базе нельзя войти, а закрытая сессия перестаёт действовать сразу —
// в отличие от подписанных токенов, которые живут до конца своего срока.
package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"

	"github.com/Vortex-art-01/GophKeeper/internal/protocol"
	"github.com/Vortex-art-01/GophKeeper/internal/server/storage"
	"github.com/Vortex-art-01/GophKeeper/internal/vaultcrypto"
)

// Ошибки, которые различают вызывающие.
var (
	// ErrInvalidArgument возвращается для запроса, который не может быть
	// правильным.
	ErrInvalidArgument = errors.New("invalid argument")
	// ErrInvalidCredentials возвращается при входе с неизвестным логином или
	// неверным ключом. Что именно не подошло, сервис не сообщает.
	ErrInvalidCredentials = errors.New("invalid login or password")
	// ErrInvalidSession возвращается для неизвестного или просроченного токена.
	ErrInvalidSession = errors.New("session is invalid or expired")
	// ErrTooManyAttempts возвращается, если в учётную запись слишком часто
	// пытаются войти.
	ErrTooManyAttempts = errors.New("too many login attempts")
)

const (
	// tokenSize — размер токена сессии в байтах до кодирования.
	tokenSize = 32

	// maxWrappedKeySize — наибольший размер зашифрованного ключа хранилища.
	// Клиент присылает меньше ста байт, запас оставлен на смену формата.
	maxWrappedKeySize = 1 << 10
)

// Store — хранилище учётных записей и сессий.
type Store interface {
	// CreateUser создаёт пользователя вместе с его первой сессией.
	CreateUser(ctx context.Context, user storage.User, session storage.Session) error
	// UserByLogin находит пользователя по нормализованному логину.
	UserByLogin(ctx context.Context, login string) (storage.User, error)
	// CreateSession открывает сессию.
	CreateSession(ctx context.Context, session storage.Session) error
	// Session находит сессию по хешу токена.
	Session(ctx context.Context, tokenHash []byte) (storage.Session, error)
	// DeleteSession закрывает сессию.
	DeleteSession(ctx context.Context, tokenHash []byte) error
}

// Config — настройки сервиса.
type Config struct {
	// SessionTTL — срок жизни сессии.
	SessionTTL time.Duration
	// Pepper — секрет сервера, из которого получаются правдоподобные параметры
	// для несуществующих логинов.
	Pepper []byte
	// HashCost — трудоёмкость bcrypt; 0 — значение по умолчанию.
	HashCost int
	// Now возвращает текущее время; nil — [time.Now].
	Now func() time.Time
}

// Service регистрирует пользователей и управляет сессиями. Готов к
// одновременному использованию из нескольких горутин.
type Service struct {
	store   Store
	cfg     Config
	limiter *limiter

	// decoyHash сравнивается с ключом, когда пользователя нет: иначе быстрый
	// отказ выдавал бы, что логин не занят.
	decoyHash []byte
}

// Registration — данные новой учётной записи.
type Registration struct {
	// Login — логин в том виде, в каком его ввёл пользователь.
	Login string
	// AuthKey — ключ аутентификации, выведенный из мастер-пароля.
	AuthKey []byte
	// KDF — параметры, с которыми он выведен.
	KDF vaultcrypto.KDFParams
	// WrappedKey — зашифрованный ключ хранилища.
	WrappedKey []byte
}

// Token — токен открытой сессии.
type Token struct {
	// Value — значение, которое клиент прикладывает к запросам.
	Value string
	// ExpiresAt — время, когда токен перестанет действовать.
	ExpiresAt time.Time
}

// New создаёт сервис.
func New(store Store, cfg Config) (*Service, error) {
	if cfg.HashCost == 0 {
		cfg.HashCost = bcrypt.DefaultCost
	}

	if cfg.Now == nil {
		cfg.Now = time.Now
	}

	decoy := make([]byte, protocol.AuthKeySize)
	rand.Read(decoy)

	decoyHash, err := bcrypt.GenerateFromPassword(decoy, cfg.HashCost)
	if err != nil {
		return nil, fmt.Errorf("hash decoy key: %w", err)
	}

	return &Service{store: store, cfg: cfg, limiter: newLimiter(cfg.Now), decoyHash: decoyHash}, nil
}

// KDFParams возвращает параметры, с которыми клиент выведет ключи перед входом.
//
// Для несуществующего логина соль вычисляется из секрета сервера: она выглядит
// случайной и не меняется от запроса к запросу, поэтому по ответу не понять,
// зарегистрирован ли пользователь.
func (s *Service) KDFParams(ctx context.Context, login string) (vaultcrypto.KDFParams, error) {
	login, err := protocol.NormalizeLogin(login)
	if err != nil {
		return vaultcrypto.KDFParams{}, fmt.Errorf("%w: %w", ErrInvalidArgument, err)
	}

	user, err := s.store.UserByLogin(ctx, login)
	if errors.Is(err, storage.ErrNotFound) {
		params := vaultcrypto.NewKDFParams()

		mac := hmac.New(sha256.New, s.cfg.Pepper)
		mac.Write([]byte(login))
		params.Salt = mac.Sum(nil)[:len(params.Salt)]

		return params, nil
	}

	if err != nil {
		return vaultcrypto.KDFParams{}, err
	}

	return user.KDF, nil
}

// Register создаёт учётную запись и открывает первую сессию. Если логин занят,
// возвращает [storage.ErrLoginTaken].
func (s *Service) Register(ctx context.Context, reg Registration) (Token, error) {
	login, err := protocol.NormalizeLogin(reg.Login)
	if err != nil {
		return Token{}, fmt.Errorf("%w: %w", ErrInvalidArgument, err)
	}

	if err := validateAuthKey(reg.AuthKey); err != nil {
		return Token{}, err
	}

	// Параметры, которые не примет ни один клиент, закрыли бы пользователю вход.
	if err := reg.KDF.Validate(); err != nil {
		return Token{}, fmt.Errorf("%w: %w", ErrInvalidArgument, err)
	}

	if n := len(reg.WrappedKey); n == 0 || n > maxWrappedKeySize {
		return Token{}, fmt.Errorf("%w: wrapped vault key of %d bytes", ErrInvalidArgument, n)
	}

	authHash, err := bcrypt.GenerateFromPassword(reg.AuthKey, s.cfg.HashCost)
	if err != nil {
		return Token{}, fmt.Errorf("hash authentication key: %w", err)
	}

	user := storage.User{
		ID:         uuid.NewString(),
		Login:      login,
		AuthHash:   authHash,
		KDF:        reg.KDF,
		WrappedKey: reg.WrappedKey,
		CreatedAt:  s.cfg.Now(),
	}

	token, session := s.newSession(user.ID)
	if err := s.store.CreateUser(ctx, user, session); err != nil {
		return Token{}, err
	}

	return token, nil
}

// Login проверяет ключ аутентификации, открывает сессию и возвращает её токен
// вместе с зашифрованным ключом хранилища.
func (s *Service) Login(ctx context.Context, login string, authKey []byte) (Token, []byte, error) {
	login, err := protocol.NormalizeLogin(login)
	if err != nil {
		return Token{}, nil, fmt.Errorf("%w: %w", ErrInvalidArgument, err)
	}

	if err := validateAuthKey(authKey); err != nil {
		return Token{}, nil, err
	}

	if !s.limiter.allow(login) {
		return Token{}, nil, ErrTooManyAttempts
	}

	user, err := s.store.UserByLogin(ctx, login)

	unknown := errors.Is(err, storage.ErrNotFound)
	if unknown {
		user.AuthHash = s.decoyHash
	} else if err != nil {
		return Token{}, nil, err
	}

	err = bcrypt.CompareHashAndPassword(user.AuthHash, authKey)
	if unknown || errors.Is(err, bcrypt.ErrMismatchedHashAndPassword) {
		return Token{}, nil, ErrInvalidCredentials
	}

	if err != nil {
		return Token{}, nil, fmt.Errorf("compare authentication key: %w", err)
	}

	s.limiter.reset(login)

	token, session := s.newSession(user.ID)
	if err := s.store.CreateSession(ctx, session); err != nil {
		return Token{}, nil, err
	}

	return token, user.WrappedKey, nil
}

// Logout закрывает сессию с указанным токеном.
func (s *Service) Logout(ctx context.Context, token string) error {
	return s.store.DeleteSession(ctx, hashToken(token))
}

// Authenticate возвращает идентификатор пользователя, которому принадлежит
// токен. Для неизвестного и просроченного токена возвращает [ErrInvalidSession].
func (s *Service) Authenticate(ctx context.Context, token string) (string, error) {
	session, err := s.store.Session(ctx, hashToken(token))
	if errors.Is(err, storage.ErrNotFound) {
		return "", ErrInvalidSession
	}

	if err != nil {
		return "", err
	}

	if !s.cfg.Now().Before(session.ExpiresAt) {
		return "", ErrInvalidSession
	}

	return session.UserID, nil
}

// newSession создаёт токен и строку сессии для него.
func (s *Service) newSession(userID string) (Token, storage.Session) {
	raw := make([]byte, tokenSize)
	rand.Read(raw)

	createdAt := s.cfg.Now()
	token := Token{
		Value:     base64.RawURLEncoding.EncodeToString(raw),
		ExpiresAt: createdAt.Add(s.cfg.SessionTTL),
	}

	return token, storage.Session{
		TokenHash: hashToken(token.Value),
		UserID:    userID,
		CreatedAt: createdAt,
		ExpiresAt: token.ExpiresAt,
	}
}

// hashToken возвращает хеш, под которым токен хранится в базе. Токен случаен и
// длинен, перебрать его нельзя, поэтому медленная функция вроде bcrypt здесь не
// нужна.
func hashToken(token string) []byte {
	hash := sha256.Sum256([]byte(token))

	return hash[:]
}

// validateAuthKey проверяет размер ключа аутентификации.
func validateAuthKey(key []byte) error {
	if len(key) != protocol.AuthKeySize {
		return fmt.Errorf("%w: authentication key of %d bytes, want %d", ErrInvalidArgument, len(key), protocol.AuthKeySize)
	}

	return nil
}
