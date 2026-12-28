package e2e_test

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

const (
	module   = "github.com/Vortex-art-01/GophKeeper"
	password = "correct horse battery staple"

	// Сведения, с которыми собраны программы.
	version = "v1.2.3"
	date    = "2026-12-28T12:00:00Z"
	commit  = "0123abc"
)

// programs — каталог с собранными программами.
var programs string

func TestMain(m *testing.M) {
	flag.Parse()

	if testing.Short() {
		fmt.Println("skipping end-to-end tests in short mode")

		return
	}

	os.Exit(buildAndRun(m))
}

// buildAndRun собирает программы, выполняет тесты и возвращает код завершения.
func buildAndRun(m *testing.M) int {
	dir, err := os.MkdirTemp("", "gophkeeper-e2e-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)

		return 1
	}
	defer os.RemoveAll(dir)

	build := exec.Command("go", "build",
		"-ldflags", fmt.Sprintf("-X main.buildVersion=%s -X main.buildDate=%s -X main.buildCommit=%s", version, date, commit),
		"-o", dir+string(filepath.Separator), module+"/cmd/gophkeeper", module+"/cmd/gophkeeper-server")
	if out, err := build.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "failed to build programs: %v\n%s", err, out)

		return 1
	}

	programs = dir

	return m.Run()
}

// command готовит запуск программы. Переменные окружения, которые разработчик
// задал для себя, на неё не действуют.
func command(name string, args ...string) *exec.Cmd {
	cmd := exec.Command(filepath.Join(programs, name), args...)
	cmd.Env = slices.DeleteFunc(os.Environ(), func(v string) bool { return strings.HasPrefix(v, "GOPHKEEPER_") })
	cmd.Env = append(cmd.Env, "GOPHKEEPER_MASTER_PASSWORD="+password)

	return cmd
}

// device — устройство пользователя: клиент со своим каталогом данных.
type device struct {
	*testing.T

	dir string
}

// run выполняет команду клиента и возвращает её вывод.
func (d device) run(stdin string, args ...string) string {
	d.Helper()

	var stderr bytes.Buffer

	cmd := command("gophkeeper", append([]string{"--data-dir", d.dir}, args...)...)
	cmd.Stdin = strings.NewReader(stdin)
	cmd.Stderr = &stderr

	stdout, err := cmd.Output()
	if err != nil {
		d.Fatalf("gophkeeper %q failed: %v\n%s", args, err, &stderr)
	}

	return string(stdout)
}

// server — запущенный сервер.
type server struct {
	grpc, http string // адреса

	cmd  *exec.Cmd
	log  logBuffer
	done chan struct{} // закрывается, когда программа завершилась
	err  error         // с чем она завершилась
}

// logBuffer накапливает журнал сервера, пока его читает тест.
type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.Write(p)
}

func (b *logBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.String()
}

var startedPattern = regexp.MustCompile(`msg="server started" grpc=(\S+) http=(\S+)`)

// startServer запускает сервер и ждёт, пока он начнёт принимать запросы.
func startServer(t *testing.T, args ...string) *server {
	t.Helper()

	s := &server{cmd: command("gophkeeper-server", args...), done: make(chan struct{})}
	s.cmd.Stderr = &s.log

	if err := s.cmd.Start(); err != nil {
		t.Fatalf("failed to start server: %v", err)
	}

	go func() {
		s.err = s.cmd.Wait()
		close(s.done)
	}()

	t.Cleanup(func() { s.stop(t) })

	for timeout := time.After(30 * time.Second); ; {
		if match := startedPattern.FindStringSubmatch(s.log.String()); match != nil {
			s.grpc, s.http = match[1], match[2]

			return s
		}

		select {
		case <-s.done:
			t.Fatalf("server stopped: %v\n%s", s.err, s.log.String())
		case <-timeout:
			t.Fatalf("server did not start:\n%s", s.log.String())
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// stop останавливает сервер. Повторный вызов ничего не делает.
func (s *server) stop(t *testing.T) {
	t.Helper()

	select {
	case <-s.done:
		return
	default:
	}

	// В Windows послать сигнал другому процессу нельзя, поэтому там сервер
	// завершается аварийно. Данные не должны пропасть и в этом случае.
	if runtime.GOOS == "windows" {
		s.cmd.Process.Kill()
		<-s.done

		return
	}

	s.cmd.Process.Signal(syscall.SIGTERM)

	select {
	case <-s.done:
		if s.err != nil {
			t.Errorf("server failed: %v\n%s", s.err, s.log.String())
		}
	case <-time.After(30 * time.Second):
		s.cmd.Process.Kill()
		t.Errorf("server did not stop:\n%s", s.log.String())
	}
}

func TestVersion(t *testing.T) {
	for _, name := range []string{"gophkeeper", "gophkeeper-server"} {
		out, err := command(name, "version").Output()
		if err != nil {
			t.Fatalf("%s version failed: %v", name, err)
		}

		for _, want := range []string{"Версия: " + version, "Дата сборки: " + date, "Коммит: " + commit} {
			if !strings.Contains(string(out), want) {
				t.Errorf("%s version printed %q, want %q in it", name, out, want)
			}
		}
	}
}

func TestExitCode(t *testing.T) {
	err := command("gophkeeper", "--data-dir", t.TempDir(), "list").Run()

	if exit, ok := errors.AsType[*exec.ExitError](err); !ok || exit.ExitCode() != 1 {
		t.Errorf("list before login finished with %v, want exit code 1", err)
	}
}

// TestUserJourney проходит путь пользователя с двумя устройствами. Соединение
// зашифровано, а сервер посередине перезапускается.
func TestUserJourney(t *testing.T) {
	dir := t.TempDir()
	certs := filepath.Join(dir, "certs")
	cert := filepath.Join(certs, "server.crt")

	if out, err := command("gophkeeper-server", "gen-cert", "--dir", certs, "--host", "127.0.0.1").CombinedOutput(); err != nil {
		t.Fatalf("gen-cert failed: %v\n%s", err, out)
	}

	options := []string{
		"--database-dsn", "sqlite:" + filepath.Join(dir, "server.db"),
		"--tls-cert", cert, "--tls-key", filepath.Join(certs, "server.key"),
	}
	srv := startServer(t, append(options, "--address", "127.0.0.1:0", "--http-address", "127.0.0.1:0")...)
	checkREST(t, cert, srv.http)

	// Новый пользователь создаёт учётную запись и сохраняет данные.
	file := string([]byte{0, 1, 2, '\r', '\n', 255})
	laptop := device{T: t, dir: t.TempDir()}
	laptop.run("", "register", "--server", srv.grpc, "--ca-cert", cert, "--login", "alice")
	laptop.run("s3cr3t\n", "add", "password", "GitHub", "--login", "octocat", "--meta", "https://github.com")
	laptop.run(file, "add", "binary", "Ключ", "--file", "-")

	// На другом устройстве он входит в неё и получает данные.
	phone := device{T: t, dir: t.TempDir()}
	phone.run("", "login", "--server", srv.grpc, "--ca-cert", cert, "--login", "alice")

	if got := strings.TrimSpace(phone.run("", "get", "GitHub", "--field", "password")); got != "s3cr3t" {
		t.Errorf("password on another device = %q", got)
	}

	if got := phone.run("", "get", "Ключ", "--output", "-"); got != file {
		t.Errorf("file on another device = %q, want %q", got, file)
	}

	// Без связи с сервером можно работать дальше, изменения уйдут на него позже.
	srv.stop(t)
	phone.run("", "edit", "GitHub", "--name", "GitHub (личный)")
	startServer(t, append(options, "--address", srv.grpc)...)
	phone.run("", "sync")

	if got := laptop.run("", "list"); !strings.Contains(got, "GitHub (личный)") || !strings.Contains(got, "Ключ") {
		t.Errorf("first device shows:\n%s", got)
	}
}

// checkREST проверяет, что сервер отвечает и по REST, а его сертификату можно
// доверять.
func checkREST(t *testing.T, certFile, address string) {
	t.Helper()

	pem, err := os.ReadFile(certFile)
	if err != nil {
		t.Fatal(err)
	}

	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(pem)

	client := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}}
	defer client.CloseIdleConnections()

	for _, path := range []string{"/healthz", "/swagger.json"} {
		resp, err := client.Get("https://" + address + path)
		if err != nil {
			t.Fatalf("GET %s failed: %v", path, err)
		}

		resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Errorf("GET %s returned %s", path, resp.Status)
		}
	}
}
