package vault_test

import (
	"errors"
	"testing"

	"github.com/Vortex-art-01/GophKeeper/internal/client/localstore"
	"github.com/Vortex-art-01/GophKeeper/internal/client/remote"
	"github.com/Vortex-art-01/GophKeeper/internal/client/vault"
	"github.com/Vortex-art-01/GophKeeper/internal/protocol"
	"github.com/Vortex-art-01/GophKeeper/internal/server/servertest"
)

func TestRegisterErrors(t *testing.T) {
	srv := servertest.Start(t)
	d := register(t, srv, nil)

	tests := []struct {
		name    string
		manager *vault.Manager
		server  remote.Options
		login   string
		pass    string
		want    error
	}{
		{"короткий пароль", newDevice(t, nil).manager, options(srv), "bob", "семь семь"[:7], vault.ErrWeakPassword},
		{"логин занят", newDevice(t, nil).manager, options(srv), login, password, remote.ErrLoginTaken},
		{"вход уже выполнен", d.manager, options(srv), "bob", password, vault.ErrAlreadyLoggedIn},
		{"непригодный сертификат", newDevice(t, nil).manager, remote.Options{Address: srv.Address, CACert: []byte("x")}, "bob", password, remote.ErrInvalidCACert},
		{"сервер ждёт соединения без шифрования", newDevice(t, nil).manager, remote.Options{Address: srv.Address}, "bob", password, remote.ErrUnavailable},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := tt.manager.Register(t.Context(), tt.server, tt.login, []byte(tt.pass)); !errors.Is(err, tt.want) {
				t.Errorf("Register() = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestLoginErrors(t *testing.T) {
	srv := servertest.Start(t)
	d := register(t, srv, nil)

	tests := []struct {
		name    string
		manager *vault.Manager
		server  remote.Options
		login   string
		pass    string
		want    error
	}{
		{"неверный пароль", newDevice(t, nil).manager, options(srv), login, "wrong password", vault.ErrWrongCredentials},
		{"неизвестный логин", newDevice(t, nil).manager, options(srv), "bob", password, vault.ErrWrongCredentials},
		{"некорректный логин", newDevice(t, nil).manager, options(srv), "", password, protocol.ErrInvalidLogin},
		{"открыта другая учётная запись", d.manager, options(srv), "bob", password, vault.ErrAlreadyLoggedIn},
		{"непригодный сертификат", newDevice(t, nil).manager, remote.Options{Address: srv.Address, CACert: []byte("x")}, login, password, remote.ErrInvalidCACert},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := tt.manager.Login(t.Context(), tt.server, tt.login, []byte(tt.pass)); !errors.Is(err, tt.want) {
				t.Errorf("Login() = %v, want %v", err, tt.want)
			}
		})
	}
}

// TestLoginAgain проверяет повторный вход: он обновляет сессию, но не трогает
// локальные данные.
func TestLoginAgain(t *testing.T) {
	srv := servertest.Start(t)
	d := register(t, srv, nil)
	d.add(t, text("Заметка", "текст"))

	v, err := d.manager.Login(t.Context(), options(srv), login, []byte(password))
	if err != nil {
		t.Fatalf("Login() returned error: %v", err)
	}

	d.opened(t, v)

	if got := d.texts(t); got["Заметка"] != "текст" {
		t.Errorf("records after repeated login = %v", got)
	}

	// Та же учётная запись по логину, но на другом сервере — уже другая.
	other := servertest.Start(t)
	register(t, other, nil)

	if _, err := d.manager.Login(t.Context(), options(other), login, []byte(password)); !errors.Is(err, vault.ErrAlreadyLoggedIn) {
		t.Errorf("Login() to another server = %v, want ErrAlreadyLoggedIn", err)
	}
}

func TestUnlock(t *testing.T) {
	srv := servertest.Start(t)
	d := newDevice(t, nil)

	if _, err := d.manager.Unlock([]byte(password)); !errors.Is(err, localstore.ErrNoAccount) {
		t.Errorf("Unlock() without account = %v, want ErrNoAccount", err)
	}

	v, err := d.manager.Register(t.Context(), options(srv), login, []byte(password))
	if err != nil {
		t.Fatalf("Register() returned error: %v", err)
	}

	d.opened(t, v).add(t, text("Заметка", "текст"))
	v.Close()
	srv.Stop() // открыть хранилище можно и без связи

	if _, err := d.manager.Unlock([]byte("wrong password")); !errors.Is(err, vault.ErrWrongPassword) {
		t.Errorf("Unlock() with wrong password = %v, want ErrWrongPassword", err)
	}

	v, err = d.manager.Unlock([]byte(password))
	if err != nil {
		t.Fatalf("Unlock() returned error: %v", err)
	}

	if got := d.opened(t, v).texts(t); got["Заметка"] != "текст" {
		t.Errorf("records after unlock = %v", got)
	}
}

func TestStatusAndLogout(t *testing.T) {
	srv := servertest.Start(t)
	d := newDevice(t, nil)

	if _, err := d.manager.Status(); !errors.Is(err, localstore.ErrNoAccount) {
		t.Errorf("Status() without account = %v, want ErrNoAccount", err)
	}

	if err := d.manager.Logout(t.Context(), false); !errors.Is(err, localstore.ErrNoAccount) {
		t.Errorf("Logout() without account = %v, want ErrNoAccount", err)
	}

	d = register(t, srv, nil)
	gone := d.add(t, text("Лишняя", "текст"))
	d.sync(t)
	d.add(t, text("Заметка", "текст"))
	d.delete(t, gone.ID)

	want := vault.Status{Login: login, Server: srv.Address, Insecure: true, Records: 1, Pending: 2}
	if got, err := d.manager.Status(); err != nil || got != want {
		t.Errorf("Status() = %+v, %v; want %+v", got, err, want)
	}

	if err := d.manager.Logout(t.Context(), false); !errors.Is(err, vault.ErrUnsynced) {
		t.Errorf("Logout() with pending changes = %v, want ErrUnsynced", err)
	}

	if err := d.manager.Logout(t.Context(), true); err != nil {
		t.Errorf("forced Logout() returned error: %v", err)
	}

	if _, err := d.manager.Status(); !errors.Is(err, localstore.ErrNoAccount) {
		t.Errorf("Status() after logout = %v, want ErrNoAccount", err)
	}
}

func TestLogoutClosesSession(t *testing.T) {
	srv := servertest.Start(t)
	d := register(t, srv, nil)

	var account localstore.Account

	if err := d.store.View(func(tx *localstore.Tx) (err error) {
		account, err = tx.Account()

		return err
	}); err != nil {
		t.Fatalf("failed to read account: %v", err)
	}

	if err := d.manager.Logout(t.Context(), false); err != nil {
		t.Fatalf("Logout() returned error: %v", err)
	}

	client, err := remote.Dial(options(srv))
	if err != nil {
		t.Fatalf("Dial() returned error: %v", err)
	}
	defer client.Close()

	client.SetToken(account.Token)

	if _, err := client.Changes(t.Context(), 0); !errors.Is(err, remote.ErrUnauthenticated) {
		t.Errorf("token still works after logout, error = %v", err)
	}
}

func TestLogoutWithoutConnection(t *testing.T) {
	srv := servertest.Start(t)
	d := register(t, srv, nil)
	srv.Stop()

	err := d.manager.Logout(t.Context(), false)
	if !errors.Is(err, vault.ErrSessionLeft) || !errors.Is(err, remote.ErrUnavailable) {
		t.Errorf("Logout() = %v, want ErrSessionLeft because of ErrUnavailable", err)
	}

	if _, err := d.manager.Status(); !errors.Is(err, localstore.ErrNoAccount) {
		t.Errorf("Status() after logout = %v, want ErrNoAccount", err)
	}
}
