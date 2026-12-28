package cli_test

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Vortex-art-01/GophKeeper/internal/buildinfo"
	"github.com/Vortex-art-01/GophKeeper/internal/cmdline"
	"github.com/Vortex-art-01/GophKeeper/internal/server/cli"
)

// output собирает вывод программы. Сервер пишет журнал из своих горутин, пока
// тест его читает.
type output struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (o *output) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()

	return o.buf.Write(p)
}

func (o *output) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()

	return o.buf.String()
}

func run(ctx context.Context, env map[string]string, out *output, args ...string) int {
	root := cli.New(buildinfo.Info{Version: "v1.2.3"}, func(name string) (string, bool) {
		value, ok := env[name]
		return value, ok
	})
	root.SetOut(out)
	root.SetErr(out)

	return cmdline.Run(ctx, root, args)
}

// startAndStop запускает сервер, ждёт, пока он заработает, и останавливает его.
func startAndStop(t *testing.T, env map[string]string, args ...string) string {
	t.Helper()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	var out output

	code := make(chan int, 1)
	go func() { code <- run(ctx, env, &out, args...) }()

	for deadline := time.Now().Add(10 * time.Second); !strings.Contains(out.String(), "server started"); {
		select {
		case c := <-code:
			t.Fatalf("the server stopped with code %d: %s", c, out.String())
		case <-time.After(10 * time.Millisecond):
		}

		if time.Now().After(deadline) {
			t.Fatalf("the server did not start: %s", out.String())
		}
	}

	cancel()

	if c := <-code; c != 0 {
		t.Errorf("exit code = %d: %s", c, out.String())
	}

	return out.String()
}

func TestRunInsecure(t *testing.T) {
	env := map[string]string{
		"GOPHKEEPER_DATABASE_DSN": "sqlite:" + filepath.Join(t.TempDir(), "test.db"),
		"GOPHKEEPER_ADDRESS":      "127.0.0.1:0",
	}

	if out := startAndStop(t, env, "--insecure"); !strings.Contains(out, "not encrypted") {
		t.Errorf("the server does not warn about unencrypted connections: %s", out)
	}
}

func TestRunWithGeneratedCertificate(t *testing.T) {
	dir := t.TempDir()
	certs := filepath.Join(dir, "certs")

	var out output
	if code := run(t.Context(), nil, &out, "gen-cert", "--dir", certs, "--host", "localhost"); code != 0 {
		t.Fatalf("gen-cert failed: %s", out.String())
	}

	cert, key := filepath.Join(certs, "server.crt"), filepath.Join(certs, "server.key")
	if got := out.String(); !strings.Contains(got, cert) || !strings.Contains(got, key) {
		t.Errorf("gen-cert does not say where the files are: %s", got)
	}

	log := startAndStop(t, nil, "--address", "127.0.0.1:0", "--tls-cert", cert, "--tls-key", key,
		"--database-dsn", "sqlite:"+filepath.Join(dir, "test.db"), "--log-level", "debug")
	if strings.Contains(log, "not encrypted") {
		t.Errorf("the server warns about encryption although it is on: %s", log)
	}
}

func TestInvalidOptions(t *testing.T) {
	dsn := "sqlite:" + filepath.Join(t.TempDir(), "test.db")

	tests := []struct {
		name string
		args []string
		want string
	}{
		{name: "шифрование не настроено", want: "--insecure"},
		{name: "ключ без сертификата", args: []string{"--tls-key", "server.key"}, want: "--tls-cert"},
		{name: "и сертификат, и отказ от него", args: []string{"--insecure", "--tls-cert", "server.crt"}, want: "нельзя"},
		{name: "сертификата нет на диске", args: []string{"--tls-cert", "no.crt", "--tls-key", "no.key"}, want: "сертификат"},
		{name: "нулевой срок сессии", args: []string{"--insecure", "--session-ttl", "0s"}, want: "сессии"},
		{name: "неизвестная база", args: []string{"--insecure", "--database-dsn", "mysql://localhost"}, want: "postgres://"},
		{name: "лишний аргумент", args: []string{"start"}, want: "start"},
		{name: "сертификат без имён", args: []string{"gen-cert", "--host", ""}, want: "имя"},
		{name: "сертификат на ноль дней", args: []string{"gen-cert", "--days", "0"}, want: "дня"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out output

			env := map[string]string{"GOPHKEEPER_DATABASE_DSN": dsn, "GOPHKEEPER_ADDRESS": "127.0.0.1:0"}
			if code := run(t.Context(), env, &out, tt.args...); code != 1 {
				t.Errorf("exit code = %d, want 1", code)
			}

			if !strings.Contains(out.String(), tt.want) {
				t.Errorf("output %q does not mention %q", out.String(), tt.want)
			}
		})
	}
}

func TestVersion(t *testing.T) {
	var out output
	if code := run(t.Context(), nil, &out, "version"); code != 0 || !strings.Contains(out.String(), "v1.2.3") {
		t.Errorf("version returned %d: %s", code, out.String())
	}
}
