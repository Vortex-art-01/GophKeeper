package storage_test

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/pressly/goose/v3/lock"

	"github.com/Vortex-art-01/GophKeeper/internal/server/storage"
	"github.com/Vortex-art-01/GophKeeper/internal/vaultcrypto"
)

// postgresEnv — переменная со строкой подключения к PostgreSQL. Если она задана,
// все тесты хранилища проходят и на нём, иначе — только на SQLite.
const postgresEnv = "GOPHKEEPER_TEST_POSTGRES_DSN"

// now — время, от которого отсчитывают тесты. База хранит микросекунды, поэтому
// и здесь точность не выше.
var now = time.Date(2026, time.December, 28, 12, 0, 0, 123456000, time.UTC)

// eachDatabase запускает тест на каждой доступной СУБД с пустой базой.
func eachDatabase(t *testing.T, test func(t *testing.T, dsn string)) {
	t.Helper()

	t.Run("sqlite", func(t *testing.T) {
		test(t, "sqlite:"+filepath.Join(t.TempDir(), "test.db"))
	})

	t.Run("postgres", func(t *testing.T) {
		dsn := os.Getenv(postgresEnv)
		if dsn == "" {
			t.Skipf("%s is not set", postgresEnv)
		}

		test(t, postgresSchema(t, dsn))
	})
}

// postgresSchema создаёт отдельную схему на время теста и возвращает строку
// подключения, которая работает только в ней.
func postgresSchema(t *testing.T, dsn string) string {
	t.Helper()

	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("failed to connect to PostgreSQL: %v", err)
	}

	schema := "test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := db.Exec("CREATE SCHEMA " + schema); err != nil {
		t.Fatalf("failed to create schema: %v", err)
	}

	t.Cleanup(func() {
		if _, err := db.Exec("DROP SCHEMA " + schema + " CASCADE"); err != nil {
			t.Errorf("failed to drop schema: %v", err)
		}

		db.Close()
	})

	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("failed to parse %s: %v", postgresEnv, err)
	}

	query := u.Query()
	query.Set("search_path", schema)
	u.RawQuery = query.Encode()

	return u.String()
}

func open(t *testing.T, dsn string) *storage.Storage {
	t.Helper()

	s, err := storage.Open(t.Context(), dsn)
	if err != nil {
		t.Fatalf("Open() returned error: %v", err)
	}

	t.Cleanup(func() { s.Close() })

	return s
}

func newUser(login string) storage.User {
	return storage.User{
		ID:         uuid.NewString(),
		Login:      login,
		AuthHash:   []byte("hash of " + login),
		KDF:        vaultcrypto.KDFParams{Salt: []byte("salt of " + login), Time: 3, Memory: 65536, Threads: 4},
		WrappedKey: []byte("key of " + login),
		CreatedAt:  now,
	}
}

func newSession(userID, token string, expiresAt time.Time) storage.Session {
	hash := sha256.Sum256([]byte(token))

	return storage.Session{TokenHash: hash[:], UserID: userID, CreatedAt: now, ExpiresAt: expiresAt}
}

// createUser создаёт пользователя и возвращает его идентификатор.
func createUser(t *testing.T, s *storage.Storage, login string) string {
	t.Helper()

	user := newUser(login)
	if err := s.CreateUser(t.Context(), user, newSession(user.ID, login, now.Add(time.Hour))); err != nil {
		t.Fatalf("CreateUser(%q) returned error: %v", login, err)
	}

	return user.ID
}

func TestOpenRejectsDSN(t *testing.T) {
	for _, dsn := range []string{"", "gophkeeper.db", "mysql://localhost/db", "host=localhost user=postgres"} {
		if _, err := storage.Open(t.Context(), dsn); !errors.Is(err, storage.ErrInvalidDSN) {
			t.Errorf("Open(%q) error = %v, want ErrInvalidDSN", dsn, err)
		}
	}

	for _, dsn := range []string{"sqlite:", "sqlite:test.db?mode=ro"} {
		if _, err := storage.Open(t.Context(), dsn); err == nil {
			t.Errorf("Open(%q) succeeded, want an error", dsn)
		}
	}
}

func TestOpenReportsUnusableFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "broken.db")
	if err := os.WriteFile(path, []byte(strings.Repeat("not a database ", 100)), 0o600); err != nil {
		t.Fatalf("failed to write file: %v", err)
	}

	if _, err := storage.Open(t.Context(), "sqlite:"+path); err == nil {
		t.Error("Open() accepted a file that is not a database")
	}
}

func TestOpenCreatesDirectoryAndKeepsData(t *testing.T) {
	dsn := "sqlite:" + filepath.Join(t.TempDir(), "нет такого каталога", "test.db")

	s := open(t, dsn)
	userID := createUser(t, s, "alice")

	secret, err := s.Secret(t.Context(), "pepper")
	if err != nil {
		t.Fatalf("Secret() returned error: %v", err)
	}

	if err := s.Close(); err != nil {
		t.Fatalf("Close() returned error: %v", err)
	}

	// Повторное открытие не должно ни заново применять миграции, ни терять
	// данные.
	s = open(t, dsn)

	user, err := s.UserByLogin(t.Context(), "alice")
	if err != nil {
		t.Fatalf("UserByLogin() returned error: %v", err)
	}

	if user.ID != userID {
		t.Errorf("user ID = %q, want %q", user.ID, userID)
	}

	if again, err := s.Secret(t.Context(), "pepper"); err != nil || string(again) != string(secret) {
		t.Errorf("Secret() after reopening = %x, %v, want %x", again, err, secret)
	}
}

// С одной базой PostgreSQL могут работать несколько серверов. Если они запускаются
// одновременно, схему создаёт один из них, а остальные его ждут.
func TestOpenConcurrently(t *testing.T) {
	dsn := os.Getenv(postgresEnv)
	if dsn == "" {
		t.Skipf("%s is not set", postgresEnv)
	}

	dsn = postgresSchema(t, dsn)

	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("failed to connect to PostgreSQL: %v", err)
	}
	defer db.Close()

	// Тест ведёт себя как сервер, который сейчас применяет миграции.
	tx, err := db.Begin()
	if err != nil {
		t.Fatalf("failed to begin transaction: %v", err)
	}
	defer tx.Rollback()

	if _, err := tx.Exec("SELECT pg_advisory_xact_lock($1)", lock.DefaultLockID); err != nil {
		t.Fatalf("failed to lock migrations: %v", err)
	}

	const servers = 2

	opened := make(chan error, servers)

	for range servers {
		go func() {
			s, err := storage.Open(t.Context(), dsn)
			if err == nil {
				err = s.Close()
			}

			opened <- err
		}()
	}

	select {
	case err := <-opened:
		t.Fatalf("Open() did not wait for another server, error = %v", err)
	case <-time.After(time.Second):
	}

	if err := tx.Rollback(); err != nil {
		t.Fatalf("failed to unlock migrations: %v", err)
	}

	for range servers {
		if err := <-opened; err != nil {
			t.Errorf("Open() returned error: %v", err)
		}
	}
}

func TestSecret(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dsn string) {
		s := open(t, dsn)

		first, err := s.Secret(t.Context(), "first")
		if err != nil {
			t.Fatalf("Secret() returned error: %v", err)
		}

		if len(first) != 32 {
			t.Errorf("secret length = %d, want 32", len(first))
		}

		if again, err := s.Secret(t.Context(), "first"); err != nil || string(again) != string(first) {
			t.Errorf("the second call returned %x, %v, want %x", again, err, first)
		}

		if second, err := s.Secret(t.Context(), "second"); err != nil || string(second) == string(first) {
			t.Errorf("another name returned %x, %v, want another secret", second, err)
		}
	})
}

func TestCreateUser(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dsn string) {
		s := open(t, dsn)

		want := newUser("alice")
		session := newSession(want.ID, "token", now.Add(time.Hour))

		if err := s.CreateUser(t.Context(), want, session); err != nil {
			t.Fatalf("CreateUser() returned error: %v", err)
		}

		got, err := s.UserByLogin(t.Context(), "alice")
		if err != nil {
			t.Fatalf("UserByLogin() returned error: %v", err)
		}

		if got.ID != want.ID || got.Login != want.Login || string(got.AuthHash) != string(want.AuthHash) ||
			string(got.WrappedKey) != string(want.WrappedKey) || !got.CreatedAt.Equal(want.CreatedAt) {
			t.Errorf("UserByLogin() = %+v, want %+v", got, want)
		}

		if string(got.KDF.Salt) != string(want.KDF.Salt) || got.KDF.Time != 3 || got.KDF.Memory != 65536 || got.KDF.Threads != 4 {
			t.Errorf("KDF parameters = %+v, want %+v", got.KDF, want.KDF)
		}

		if _, err := s.Session(t.Context(), session.TokenHash); err != nil {
			t.Errorf("the first session was not created: %v", err)
		}
	})
}

func TestCreateUserWithTakenLogin(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dsn string) {
		s := open(t, dsn)
		userID := createUser(t, s, "alice")

		other := newUser("alice")
		session := newSession(other.ID, "other", now.Add(time.Hour))

		if err := s.CreateUser(t.Context(), other, session); !errors.Is(err, storage.ErrLoginTaken) {
			t.Fatalf("CreateUser() error = %v, want ErrLoginTaken", err)
		}

		if user, err := s.UserByLogin(t.Context(), "alice"); err != nil || user.ID != userID {
			t.Errorf("the original user was replaced: %+v, %v", user, err)
		}

		if _, err := s.Session(t.Context(), session.TokenHash); !errors.Is(err, storage.ErrNotFound) {
			t.Errorf("a session was opened for a rejected user, error = %v", err)
		}
	})
}

func TestUserByLoginNotFound(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dsn string) {
		if _, err := open(t, dsn).UserByLogin(t.Context(), "nobody"); !errors.Is(err, storage.ErrNotFound) {
			t.Errorf("UserByLogin() error = %v, want ErrNotFound", err)
		}
	})
}

func TestSessions(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dsn string) {
		s := open(t, dsn)
		userID := createUser(t, s, "alice")

		want := newSession(userID, "token", now.Add(24*time.Hour))
		if err := s.CreateSession(t.Context(), want); err != nil {
			t.Fatalf("CreateSession() returned error: %v", err)
		}

		got, err := s.Session(t.Context(), want.TokenHash)
		if err != nil {
			t.Fatalf("Session() returned error: %v", err)
		}

		if got.UserID != userID || !got.CreatedAt.Equal(want.CreatedAt) || !got.ExpiresAt.Equal(want.ExpiresAt) {
			t.Errorf("Session() = %+v, want %+v", got, want)
		}

		// Закрытие сессии повторяется без ошибки: клиент мог не дождаться ответа.
		for range 2 {
			if err := s.DeleteSession(t.Context(), want.TokenHash); err != nil {
				t.Fatalf("DeleteSession() returned error: %v", err)
			}
		}

		if _, err := s.Session(t.Context(), want.TokenHash); !errors.Is(err, storage.ErrNotFound) {
			t.Errorf("Session() after deletion: error = %v, want ErrNotFound", err)
		}
	})
}

func TestCreateSessionRemovesExpired(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dsn string) {
		s := open(t, dsn)
		alice, bob := createUser(t, s, "alice"), createUser(t, s, "bob")

		expired := newSession(alice, "expired", now)
		active := newSession(alice, "active", now.Add(time.Minute))
		foreign := newSession(bob, "foreign", now)

		for _, session := range []storage.Session{active, foreign, expired} {
			if err := s.CreateSession(t.Context(), session); err != nil {
				t.Fatalf("CreateSession() returned error: %v", err)
			}
		}

		// Новый вход Алисы убирает только её просроченные сессии.
		if err := s.CreateSession(t.Context(), newSession(alice, "new", now.Add(time.Hour))); err != nil {
			t.Fatalf("CreateSession() returned error: %v", err)
		}

		if _, err := s.Session(t.Context(), expired.TokenHash); !errors.Is(err, storage.ErrNotFound) {
			t.Errorf("the expired session is still there, error = %v", err)
		}

		if _, err := s.Session(t.Context(), active.TokenHash); err != nil {
			t.Errorf("the active session was removed: %v", err)
		}

		if _, err := s.Session(t.Context(), foreign.TokenHash); err != nil {
			t.Errorf("a session of another user was removed: %v", err)
		}
	})
}

func TestSessionRequiresUser(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dsn string) {
		session := newSession(uuid.NewString(), "token", now.Add(time.Hour))
		if err := open(t, dsn).CreateSession(t.Context(), session); err == nil {
			t.Error("a session was opened for a user that does not exist")
		}
	})
}

// Ошибки базы должны доходить до вызывающего, а не превращаться в «не найдено».
func TestErrorsOfClosedDatabase(t *testing.T) {
	s := open(t, "sqlite:"+filepath.Join(t.TempDir(), "test.db"))
	userID := createUser(t, s, "alice")

	if err := s.Ping(t.Context()); err != nil {
		t.Errorf("Ping() returned error: %v", err)
	}

	if err := s.Close(); err != nil {
		t.Fatalf("Close() returned error: %v", err)
	}

	calls := map[string]func(ctx context.Context) error{
		"Ping":   s.Ping,
		"Secret": func(ctx context.Context) error { _, err := s.Secret(ctx, "pepper"); return err },
		"CreateUser": func(ctx context.Context) error {
			return s.CreateUser(ctx, newUser("bob"), newSession(userID, "bob", now))
		},
		"UserByLogin":   func(ctx context.Context) error { _, err := s.UserByLogin(ctx, "alice"); return err },
		"CreateSession": func(ctx context.Context) error { return s.CreateSession(ctx, newSession(userID, "t", now)) },
		"Session":       func(ctx context.Context) error { _, err := s.Session(ctx, []byte("t")); return err },
		"DeleteSession": func(ctx context.Context) error { return s.DeleteSession(ctx, []byte("t")) },
		"SaveRecord": func(ctx context.Context) error {
			_, err := s.SaveRecord(ctx, userID, storage.Record{ID: uuid.NewString()}, 0)
			return err
		},
		"Record":  func(ctx context.Context) error { _, err := s.Record(ctx, userID, uuid.NewString()); return err },
		"Changes": func(ctx context.Context) error { _, err := s.Changes(ctx, userID, 0, 10, 1000); return err },
	}

	for name, call := range calls {
		if err := call(t.Context()); err == nil || errors.Is(err, storage.ErrNotFound) {
			t.Errorf("%s() on a closed database: error = %v, want a database error", name, err)
		}
	}
}
