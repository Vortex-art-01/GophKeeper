package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/Vortex-art-01/GophKeeper/internal/vaultcrypto"
)

// User — учётная запись. Мастер-пароля пользователя здесь нет ни в каком виде:
// сервер получает только ключ, выведенный из него.
type User struct {
	// ID — идентификатор пользователя, UUID.
	ID string
	// Login — нормализованный логин.
	Login string
	// AuthHash — хеш ключа аутентификации.
	AuthHash []byte
	// KDF — параметры, с которыми клиент выводит ключи из мастер-пароля. Сервер
	// только хранит их и возвращает клиенту.
	KDF vaultcrypto.KDFParams
	// WrappedKey — ключ хранилища, зашифрованный клиентом.
	WrappedKey []byte
	// CreatedAt — время регистрации.
	CreatedAt time.Time
}

// Session — открытая сессия.
type Session struct {
	// TokenHash — хеш токена сессии.
	TokenHash []byte
	// UserID — владелец сессии.
	UserID string
	// CreatedAt — время открытия.
	CreatedAt time.Time
	// ExpiresAt — время, после которого сессия недействительна.
	ExpiresAt time.Time
}

// CreateUser создаёт пользователя вместе с его первой сессией. Если логин занят,
// возвращает [ErrLoginTaken].
func (s *Storage) CreateUser(ctx context.Context, user User, session Session) error {
	const query = `
		INSERT INTO users (id, login, auth_hash, kdf_salt, kdf_time, kdf_memory, kdf_threads, wrapped_key, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		ON CONFLICT (login) DO NOTHING`

	return s.inTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, query,
			user.ID, user.Login, user.AuthHash,
			user.KDF.Salt, int64(user.KDF.Time), int64(user.KDF.Memory), int64(user.KDF.Threads),
			user.WrappedKey, toMicros(user.CreatedAt))
		if err != nil {
			return fmt.Errorf("insert user: %w", err)
		}

		if n, err := res.RowsAffected(); err != nil {
			return fmt.Errorf("insert user: %w", err)
		} else if n == 0 {
			return ErrLoginTaken
		}

		return insertSession(ctx, tx, session)
	})
}

// UserByLogin находит пользователя по нормализованному логину. Если его нет,
// возвращает [ErrNotFound].
func (s *Storage) UserByLogin(ctx context.Context, login string) (User, error) {
	const query = `
		SELECT id, login, auth_hash, kdf_salt, kdf_time, kdf_memory, kdf_threads, wrapped_key, created_at
		FROM users
		WHERE login = $1`

	var (
		user      User
		createdAt int64
	)

	err := s.db.QueryRowContext(ctx, query, login).Scan(
		&user.ID, &user.Login, &user.AuthHash,
		&user.KDF.Salt, &user.KDF.Time, &user.KDF.Memory, &user.KDF.Threads,
		&user.WrappedKey, &createdAt)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrNotFound
	}

	if err != nil {
		return User{}, fmt.Errorf("select user: %w", err)
	}

	user.CreatedAt = fromMicros(createdAt)

	return user, nil
}

// CreateSession открывает сессию и заодно удаляет просроченные сессии того же
// пользователя, чтобы они не копились.
func (s *Storage) CreateSession(ctx context.Context, session Session) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		const expired = `DELETE FROM sessions WHERE user_id = $1 AND expires_at <= $2`
		if _, err := tx.ExecContext(ctx, expired, session.UserID, toMicros(session.CreatedAt)); err != nil {
			return fmt.Errorf("delete expired sessions: %w", err)
		}

		return insertSession(ctx, tx, session)
	})
}

// Session находит сессию по хешу токена. Если её нет, возвращает [ErrNotFound].
// Срок действия проверяет вызывающий.
func (s *Storage) Session(ctx context.Context, tokenHash []byte) (Session, error) {
	const query = `SELECT token_hash, user_id, created_at, expires_at FROM sessions WHERE token_hash = $1`

	var (
		session              Session
		createdAt, expiresAt int64
	)

	err := s.db.QueryRowContext(ctx, query, tokenHash).
		Scan(&session.TokenHash, &session.UserID, &createdAt, &expiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, ErrNotFound
	}

	if err != nil {
		return Session{}, fmt.Errorf("select session: %w", err)
	}

	session.CreatedAt = fromMicros(createdAt)
	session.ExpiresAt = fromMicros(expiresAt)

	return session, nil
}

// DeleteSession закрывает сессию. Повторное закрытие — не ошибка.
func (s *Storage) DeleteSession(ctx context.Context, tokenHash []byte) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash = $1`, tokenHash); err != nil {
		return fmt.Errorf("delete session: %w", err)
	}

	return nil
}

// insertSession добавляет строку сессии в рамках транзакции.
func insertSession(ctx context.Context, tx *sql.Tx, session Session) error {
	const query = `INSERT INTO sessions (token_hash, user_id, created_at, expires_at) VALUES ($1, $2, $3, $4)`

	_, err := tx.ExecContext(ctx, query,
		session.TokenHash, session.UserID, toMicros(session.CreatedAt), toMicros(session.ExpiresAt))
	if err != nil {
		return fmt.Errorf("insert session: %w", err)
	}

	return nil
}
