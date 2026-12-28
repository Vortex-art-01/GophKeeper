package auth_test

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/Vortex-art-01/GophKeeper/internal/server/auth"
	"github.com/Vortex-art-01/GophKeeper/internal/server/storage"
	"github.com/Vortex-art-01/GophKeeper/internal/vaultcrypto"
)

const sessionTTL = time.Hour

// clock — часы, которые переводит тест.
type clock struct{ now time.Time }

func (c *clock) Now() time.Time { return c.now }

func newClock() *clock {
	return &clock{now: time.Date(2026, time.December, 28, 12, 0, 0, 0, time.UTC)}
}

func newService(t *testing.T, store auth.Store, clock *clock) *auth.Service {
	t.Helper()

	service, err := auth.New(store, auth.Config{
		SessionTTL: sessionTTL,
		Pepper:     []byte("pepper"),
		HashCost:   bcrypt.MinCost,
		Now:        clock.Now,
	})
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}

	return service
}

func newStore(t *testing.T) *storage.Storage {
	t.Helper()

	store, err := storage.Open(t.Context(), "sqlite:"+filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("failed to open storage: %v", err)
	}

	t.Cleanup(func() { store.Close() })

	return store
}

func authKey(b byte) []byte { return bytes.Repeat([]byte{b}, 32) }

func registration(login string) auth.Registration {
	return auth.Registration{
		Login:      login,
		AuthKey:    authKey(1),
		KDF:        vaultcrypto.NewKDFParams(),
		WrappedKey: []byte("wrapped key"),
	}
}

func register(t *testing.T, service *auth.Service, reg auth.Registration) auth.Token {
	t.Helper()

	token, err := service.Register(t.Context(), reg)
	if err != nil {
		t.Fatalf("Register() returned error: %v", err)
	}

	return token
}

func TestRegisterAndLogin(t *testing.T) {
	clock := newClock()
	service := newService(t, newStore(t), clock)

	reg := registration("Alice")
	first := register(t, service, reg)

	if want := clock.now.Add(sessionTTL); !first.ExpiresAt.Equal(want) {
		t.Errorf("the session expires at %v, want %v", first.ExpiresAt, want)
	}

	userID, err := service.Authenticate(t.Context(), first.Value)
	if err != nil {
		t.Fatalf("Authenticate() returned error: %v", err)
	}

	// Регистр логина не важен.
	second, wrapped, err := service.Login(t.Context(), " ALICE ", reg.AuthKey)
	if err != nil {
		t.Fatalf("Login() returned error: %v", err)
	}

	if string(wrapped) != "wrapped key" {
		t.Errorf("Login() returned the wrapped key %q, want the one from registration", wrapped)
	}

	if second.Value == first.Value {
		t.Error("two sessions share one token")
	}

	if again, err := service.Authenticate(t.Context(), second.Value); err != nil || again != userID {
		t.Errorf("Authenticate() = %q, %v, want the same user %q", again, err, userID)
	}
}

func TestRegisterRejects(t *testing.T) {
	service := newService(t, newStore(t), newClock())
	register(t, service, registration("alice"))

	tests := []struct {
		name   string
		change func(*auth.Registration)
		want   error
	}{
		{name: "логин занят", change: func(r *auth.Registration) { r.Login = "ALICE" }, want: storage.ErrLoginTaken},
		{name: "пустой логин", change: func(r *auth.Registration) { r.Login = "" }, want: auth.ErrInvalidArgument},
		{name: "короткий ключ", change: func(r *auth.Registration) { r.AuthKey = []byte("password") }, want: auth.ErrInvalidArgument},
		{name: "слабые параметры", change: func(r *auth.Registration) { r.KDF.Memory = 8 }, want: auth.ErrInvalidArgument},
		{name: "нет ключа хранилища", change: func(r *auth.Registration) { r.WrappedKey = nil }, want: auth.ErrInvalidArgument},
		{name: "огромный ключ хранилища", change: func(r *auth.Registration) { r.WrappedKey = make([]byte, 1<<20) }, want: auth.ErrInvalidArgument},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reg := registration("bob")
			tt.change(&reg)

			if _, err := service.Register(t.Context(), reg); !errors.Is(err, tt.want) {
				t.Errorf("Register() error = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestLoginRejects(t *testing.T) {
	service := newService(t, newStore(t), newClock())
	register(t, service, registration("alice"))

	tests := []struct {
		name    string
		login   string
		authKey []byte
		want    error
	}{
		{name: "неверный ключ", login: "alice", authKey: authKey(2), want: auth.ErrInvalidCredentials},
		// Ответ тот же, что и для неверного ключа: он не выдаёт, есть ли логин.
		{name: "неизвестный логин", login: "bob", authKey: authKey(1), want: auth.ErrInvalidCredentials},
		{name: "ключ не того размера", login: "alice", authKey: []byte("password"), want: auth.ErrInvalidArgument},
		{name: "недопустимый логин", login: "a b", authKey: authKey(1), want: auth.ErrInvalidArgument},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, _, err := service.Login(t.Context(), tt.login, tt.authKey); !errors.Is(err, tt.want) {
				t.Errorf("Login() error = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestKDFParams(t *testing.T) {
	service := newService(t, newStore(t), newClock())

	reg := registration("alice")
	register(t, service, reg)

	got, err := service.KDFParams(t.Context(), "Alice")
	if err != nil {
		t.Fatalf("KDFParams() returned error: %v", err)
	}

	if !bytes.Equal(got.Salt, reg.KDF.Salt) || got.Time != reg.KDF.Time || got.Memory != reg.KDF.Memory || got.Threads != reg.KDF.Threads {
		t.Errorf("KDFParams() = %+v, want %+v", got, reg.KDF)
	}

	if _, err := service.KDFParams(t.Context(), ""); !errors.Is(err, auth.ErrInvalidArgument) {
		t.Errorf("KDFParams() of an empty login: error = %v, want ErrInvalidArgument", err)
	}
}

// Ответ для несуществующего логина не должен отличаться от настоящего ни видом,
// ни поведением: повторный запрос возвращает ту же соль.
func TestKDFParamsOfUnknownLogin(t *testing.T) {
	service := newService(t, newStore(t), newClock())

	reg := registration("alice")
	register(t, service, reg)

	params := func(login string) vaultcrypto.KDFParams {
		t.Helper()

		got, err := service.KDFParams(t.Context(), login)
		if err != nil {
			t.Fatalf("KDFParams(%q) returned error: %v", login, err)
		}

		return got
	}

	bob := params("bob")

	if err := bob.Validate(); err != nil {
		t.Errorf("a client would reject the parameters: %v", err)
	}

	if len(bob.Salt) != len(reg.KDF.Salt) || bob.Time != reg.KDF.Time || bob.Memory != reg.KDF.Memory || bob.Threads != reg.KDF.Threads {
		t.Errorf("parameters of an unknown login %+v differ from real ones %+v", bob, reg.KDF)
	}

	if again := params("BOB"); !bytes.Equal(again.Salt, bob.Salt) {
		t.Error("the salt of an unknown login changes between requests")
	}

	if carol := params("carol"); bytes.Equal(carol.Salt, bob.Salt) {
		t.Error("unknown logins share one salt")
	}
}

func TestSessionExpires(t *testing.T) {
	clock := newClock()
	service := newService(t, newStore(t), clock)
	token := register(t, service, registration("alice"))

	clock.now = clock.now.Add(sessionTTL - time.Second)
	if _, err := service.Authenticate(t.Context(), token.Value); err != nil {
		t.Errorf("the session was rejected before it expired: %v", err)
	}

	clock.now = clock.now.Add(time.Second)
	if _, err := service.Authenticate(t.Context(), token.Value); !errors.Is(err, auth.ErrInvalidSession) {
		t.Errorf("Authenticate() after expiration: error = %v, want ErrInvalidSession", err)
	}
}

func TestLogout(t *testing.T) {
	service := newService(t, newStore(t), newClock())
	reg := registration("alice")
	first := register(t, service, reg)

	second, _, err := service.Login(t.Context(), "alice", reg.AuthKey)
	if err != nil {
		t.Fatalf("Login() returned error: %v", err)
	}

	if err := service.Logout(t.Context(), first.Value); err != nil {
		t.Fatalf("Logout() returned error: %v", err)
	}

	if _, err := service.Authenticate(t.Context(), first.Value); !errors.Is(err, auth.ErrInvalidSession) {
		t.Errorf("a closed session is still valid, error = %v", err)
	}

	if _, err := service.Authenticate(t.Context(), second.Value); err != nil {
		t.Errorf("another session was closed too: %v", err)
	}
}

func TestAuthenticateUnknownToken(t *testing.T) {
	service := newService(t, newStore(t), newClock())

	for _, token := range []string{"", "unknown"} {
		if _, err := service.Authenticate(t.Context(), token); !errors.Is(err, auth.ErrInvalidSession) {
			t.Errorf("Authenticate(%q) error = %v, want ErrInvalidSession", token, err)
		}
	}
}

func TestLoginLimit(t *testing.T) {
	clock := newClock()
	service := newService(t, newStore(t), clock)

	alice, bob := registration("alice"), registration("bob")
	register(t, service, alice)
	register(t, service, bob)

	for i := range 10 {
		if _, _, err := service.Login(t.Context(), "alice", authKey(9)); !errors.Is(err, auth.ErrInvalidCredentials) {
			t.Fatalf("attempt %d: error = %v, want ErrInvalidCredentials", i+1, err)
		}
	}

	// Дальше отклоняется и правильный ключ, иначе ограничение ничего бы не
	// значило.
	if _, _, err := service.Login(t.Context(), "alice", alice.AuthKey); !errors.Is(err, auth.ErrTooManyAttempts) {
		t.Fatalf("Login() error = %v, want ErrTooManyAttempts", err)
	}

	if _, _, err := service.Login(t.Context(), "bob", bob.AuthKey); err != nil {
		t.Errorf("attempts against alice blocked bob: %v", err)
	}

	clock.now = clock.now.Add(6 * time.Second)
	if _, _, err := service.Login(t.Context(), "alice", alice.AuthKey); err != nil {
		t.Fatalf("Login() after a pause returned error: %v", err)
	}

	// Удачный вход снимает ограничение.
	for i := range 10 {
		if _, _, err := service.Login(t.Context(), "alice", authKey(9)); !errors.Is(err, auth.ErrInvalidCredentials) {
			t.Fatalf("attempt %d after a successful login: error = %v, want ErrInvalidCredentials", i+1, err)
		}
	}
}

// brokenStore — хранилище, до которого не достучаться.
type brokenStore struct{ auth.Store }

var errBroken = errors.New("database is down")

func (brokenStore) UserByLogin(context.Context, string) (storage.User, error) {
	return storage.User{}, errBroken
}

func (brokenStore) Session(context.Context, []byte) (storage.Session, error) {
	return storage.Session{}, errBroken
}

// Сбой базы — не повод отвечать, что пользователь ошибся паролем.
func TestStoreErrorsAreReported(t *testing.T) {
	service := newService(t, brokenStore{}, newClock())

	if _, err := service.KDFParams(t.Context(), "alice"); !errors.Is(err, errBroken) {
		t.Errorf("KDFParams() error = %v, want the store error", err)
	}

	if _, _, err := service.Login(t.Context(), "alice", authKey(1)); !errors.Is(err, errBroken) {
		t.Errorf("Login() error = %v, want the store error", err)
	}

	if _, err := service.Authenticate(t.Context(), "token"); !errors.Is(err, errBroken) {
		t.Errorf("Authenticate() error = %v, want the store error", err)
	}
}

func TestNewRejectsHashCost(t *testing.T) {
	if _, err := auth.New(brokenStore{}, auth.Config{HashCost: bcrypt.MaxCost + 1}); err == nil {
		t.Error("New() accepted an impossible hash cost")
	}
}
