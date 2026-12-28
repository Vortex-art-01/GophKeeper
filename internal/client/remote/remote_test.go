package remote_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Vortex-art-01/GophKeeper/internal/client/remote"
	"github.com/Vortex-art-01/GophKeeper/internal/protocol"
	"github.com/Vortex-art-01/GophKeeper/internal/server/certgen"
	"github.com/Vortex-art-01/GophKeeper/internal/server/servertest"
	"github.com/Vortex-art-01/GophKeeper/internal/vaultcrypto"
)

const (
	recordID  = "11111111-1111-4111-8111-111111111111"
	missingID = "22222222-2222-4222-8222-222222222222"
)

var authKey = make([]byte, protocol.AuthKeySize)

func dial(t *testing.T, opts remote.Options) *remote.Client {
	t.Helper()

	client, err := remote.Dial(opts)
	if err != nil {
		t.Fatalf("Dial() returned error: %v", err)
	}

	t.Cleanup(func() { client.Close() })

	return client
}

func registration(login string) remote.Registration {
	return remote.Registration{Login: login, AuthKey: authKey, KDF: vaultcrypto.NewKDFParams(), WrappedKey: make([]byte, 73)}
}

func TestSessionAndRecords(t *testing.T) {
	srv := servertest.Start(t)
	client := dial(t, remote.Options{Address: srv.Address, Insecure: true})
	ctx := t.Context()
	reg := registration("alice")

	token, err := client.Register(ctx, reg)
	if err != nil {
		t.Fatalf("Register() returned error: %v", err)
	}

	client.SetToken(token)

	created, err := client.Put(ctx, recordID, 0, []byte("sealed"))
	if err != nil {
		t.Fatalf("Put() returned error: %v", err)
	}

	if created.Revision != 1 || time.Since(created.UpdatedAt).Abs() > time.Minute {
		t.Errorf("Put() = %+v, want revision 1 and current time", created)
	}

	rec, err := client.Record(ctx, recordID)
	if err != nil {
		t.Fatalf("Record() returned error: %v", err)
	}

	if rec.ID != recordID || rec.Revision != 1 || rec.Deleted || string(rec.Payload) != "sealed" {
		t.Errorf("Record() = %+v", rec)
	}

	deleted, err := client.Delete(ctx, recordID, created.Revision)
	if err != nil || deleted.Revision != 2 {
		t.Errorf("Delete() = %+v, %v; want revision 2", deleted, err)
	}

	page, err := client.Changes(ctx, 0)
	if err != nil {
		t.Fatalf("Changes() returned error: %v", err)
	}

	if len(page.Records) != 1 || !page.Records[0].Deleted || page.NextRevision != 2 || page.HasMore {
		t.Errorf("Changes() = %+v", page)
	}

	if err := client.Logout(ctx); err != nil {
		t.Errorf("Logout() returned error: %v", err)
	}

	if _, err := client.Changes(ctx, 0); !errors.Is(err, remote.ErrUnauthenticated) {
		t.Errorf("Changes() after logout = %v, want ErrUnauthenticated", err)
	}

	params, err := client.KDFParams(ctx, "alice")
	if err != nil || string(params.Salt) != string(reg.KDF.Salt) {
		t.Errorf("KDFParams() = %+v, %v; want registered salt", params, err)
	}

	session, err := client.Login(ctx, "alice", authKey)
	if err != nil || session.Token == "" || len(session.WrappedKey) != len(reg.WrappedKey) {
		t.Errorf("Login() = %+v, %v", session, err)
	}
}

func TestErrors(t *testing.T) {
	srv := servertest.Start(t)
	client := dial(t, remote.Options{Address: srv.Address, Insecure: true})
	ctx := t.Context()

	token, err := client.Register(ctx, registration("alice"))
	if err != nil {
		t.Fatalf("Register() returned error: %v", err)
	}

	client.SetToken(token)

	if _, err := client.Put(ctx, recordID, 0, []byte("sealed")); err != nil {
		t.Fatalf("Put() returned error: %v", err)
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()

	tests := []struct {
		name string
		call func() error
		want error
	}{
		{"логин занят", func() error { _, err := client.Register(ctx, registration("alice")); return err }, remote.ErrLoginTaken},
		{"неверный ключ", func() error {
			_, err := client.Login(ctx, "alice", append([]byte{1}, authKey[1:]...))
			return err
		}, remote.ErrUnauthenticated},
		{"конфликт ревизий", func() error { _, err := client.Put(ctx, recordID, 0, []byte("x")); return err }, remote.ErrConflict},
		{"нет записи", func() error { _, err := client.Record(ctx, missingID); return err }, remote.ErrNotFound},
		{"удаление неизвестной записи", func() error { _, err := client.Delete(ctx, missingID, 0); return err }, remote.ErrNotFound},
		{"некорректный запрос", func() error { _, err := client.Put(ctx, "not-a-uuid", 0, []byte("x")); return err }, remote.ErrRejected},
		{"вызов отменён", func() error { return client.Logout(canceled) }, context.Canceled},
		{"неизвестный логин в KDFParams", func() error { _, err := client.KDFParams(ctx, ""); return err }, remote.ErrRejected},
		{"слишком много попыток", func() error {
			for range 20 {
				if _, err := client.Login(ctx, "bob", authKey); !errors.Is(err, remote.ErrUnauthenticated) {
					return err
				}
			}

			return nil
		}, remote.ErrTooManyAttempts},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.call(); !errors.Is(err, tt.want) {
				t.Errorf("error = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestUnavailableServer(t *testing.T) {
	srv := servertest.Start(t)
	srv.Stop()

	client := dial(t, remote.Options{Address: srv.Address, Insecure: true})

	start := time.Now()
	if _, err := client.KDFParams(t.Context(), "alice"); !errors.Is(err, remote.ErrUnavailable) {
		t.Errorf("error = %v, want ErrUnavailable", err)
	}

	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Errorf("client noticed the outage only after %v", elapsed)
	}

	// Когда сервер вернётся, то же соединение должно снова заработать.
	srv.Restart(t)

	deadline := time.Now().Add(10 * time.Second)

	for {
		_, err := client.KDFParams(t.Context(), "alice")
		if err == nil {
			return
		}

		if time.Now().After(deadline) {
			t.Fatalf("client did not reconnect: %v", err)
		}

		time.Sleep(50 * time.Millisecond)
	}
}

func TestTLS(t *testing.T) {
	srv := servertest.StartTLS(t)

	otherCert, _, err := certgen.Generate([]string{"127.0.0.1"}, time.Now().Add(-time.Minute), time.Hour)
	if err != nil {
		t.Fatalf("failed to generate certificate: %v", err)
	}

	tests := []struct {
		name string
		opts remote.Options
		want error
	}{
		{"доверенный сертификат", remote.Options{Address: srv.Address, CACert: srv.CACert}, nil},
		{"сертификат не из системы", remote.Options{Address: srv.Address}, remote.ErrUnavailable},
		{"доверие другому сертификату", remote.Options{Address: srv.Address, CACert: otherCert}, remote.ErrUnavailable},
		{"без шифрования", remote.Options{Address: srv.Address, Insecure: true}, remote.ErrUnavailable},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := dial(t, tt.opts).KDFParams(t.Context(), "alice"); !errors.Is(err, tt.want) {
				t.Errorf("error = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestDialErrors(t *testing.T) {
	if _, err := remote.Dial(remote.Options{Address: "localhost", CACert: []byte("not a certificate")}); !errors.Is(err, remote.ErrInvalidCACert) {
		t.Errorf("Dial() with invalid certificate = %v, want ErrInvalidCACert", err)
	}

	if _, err := remote.Dial(remote.Options{}); err == nil {
		t.Error("Dial() without address succeeded")
	}
}

func TestNormalizeAddress(t *testing.T) {
	tests := []struct {
		name, address, want string
	}{
		{"имя без порта", "keeper.example", "keeper.example:3200"},
		{"имя с портом", "keeper.example:443", "keeper.example:443"},
		{"IPv4 без порта", "10.0.0.1", "10.0.0.1:3200"},
		{"IPv6 без порта", "::1", "[::1]:3200"},
		{"IPv6 в скобках без порта", "[::1]", "[::1]:3200"},
		{"IPv6 с портом", "[::1]:443", "[::1]:443"},
		{"пустой адрес", "", ""},
		{"ссылка вместо адреса", "https://keeper.example/path", ""},
		{"путь после имени", "keeper.example/path", ""},
		{"порт не число", "keeper.example:grpc", ""},
		{"порт вне диапазона", "keeper.example:70000", ""},
		{"только порт", ":3200", ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := remote.NormalizeAddress(tt.address)
			if got != tt.want || (err != nil) != (tt.want == "") {
				t.Errorf("NormalizeAddress(%q) = %q, %v; want %q", tt.address, got, err, tt.want)
			}

			if err != nil && !strings.Contains(err.Error(), "адрес") {
				t.Errorf("error %q does not mention the address", err)
			}
		})
	}
}
