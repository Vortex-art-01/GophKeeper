package server_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"

	"github.com/Vortex-art-01/GophKeeper/api/swagger"
	"github.com/Vortex-art-01/GophKeeper/internal/server"
	"github.com/Vortex-art-01/GophKeeper/internal/server/certgen"
	"github.com/Vortex-art-01/GophKeeper/internal/server/gateway"
)

const recordID = "22222222-2222-4222-8222-222222222222"

// config возвращает настройки сервера, который занимает свободные порты.
func config(t *testing.T) server.Config {
	t.Helper()

	return server.Config{
		Address:     "127.0.0.1:0",
		HTTPAddress: "127.0.0.1:0",
		DatabaseDSN: "sqlite:" + filepath.Join(t.TempDir(), "test.db"),
		SessionTTL:  time.Hour,
		HashCost:    bcrypt.MinCost,
	}
}

// launch запускает сервер. Функция stop просит его остановиться, а в канал stopped
// приходит результат Run.
func launch(t *testing.T, cfg server.Config) (srv *server.Server, stop func(), stopped <-chan error) {
	t.Helper()

	srv, err := server.New(t.Context(), cfg, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)

	go func() {
		defer close(result)

		result <- srv.Run(ctx)
	}()

	t.Cleanup(func() {
		cancel()
		<-result
	})

	return srv, cancel, result
}

// start запускает сервер и останавливает его в конце теста.
func start(t *testing.T, cfg server.Config) *server.Server {
	t.Helper()

	srv, stop, stopped := launch(t, cfg)

	t.Cleanup(func() {
		stop()

		if err := <-stopped; err != nil {
			t.Errorf("Run() returned error: %v", err)
		}
	})

	return srv
}

// newTLS выпускает сертификат для localhost и возвращает настройки сервера и
// клиента, который ему доверяет.
func newTLS(t *testing.T) (serverTLS, clientTLS *tls.Config) {
	t.Helper()

	certPEM, keyPEM, err := certgen.Generate([]string{"127.0.0.1"}, time.Now().Add(-time.Minute), time.Hour)
	if err != nil {
		t.Fatalf("failed to generate certificate: %v", err)
	}

	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatalf("failed to load certificate: %v", err)
	}

	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(certPEM)

	return &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS13},
		&tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS13}
}

func checkHealth(t *testing.T, address string, creds credentials.TransportCredentials) error {
	t.Helper()

	conn, err := grpc.NewClient(address, grpc.WithTransportCredentials(creds))
	if err != nil {
		t.Fatalf("failed to connect: %v", err)
	}
	defer conn.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	_, err = healthpb.NewHealthClient(conn).Check(ctx, &healthpb.HealthCheckRequest{})

	return err
}

func TestServerWithTLS(t *testing.T) {
	serverTLS, clientTLS := newTLS(t)
	cfg := config(t)
	cfg.TLS = serverTLS
	srv := start(t, cfg)

	if err := checkHealth(t, srv.Address(), credentials.NewTLS(clientTLS)); err != nil {
		t.Errorf("gRPC over TLS failed: %v", err)
	}

	if err := checkHealth(t, srv.Address(), insecure.NewCredentials()); err == nil {
		t.Error("the server accepted an unencrypted gRPC connection")
	}

	client := &http.Client{Transport: &http.Transport{TLSClientConfig: clientTLS}, Timeout: 5 * time.Second}
	defer client.CloseIdleConnections()

	resp, err := client.Get("https://" + srv.HTTPAddress() + "/healthz")
	if err != nil {
		t.Fatalf("REST over TLS failed: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Errorf("/healthz returned %s", resp.Status)
	}
}

func TestServerWithoutREST(t *testing.T) {
	cfg := config(t)
	cfg.HTTPAddress = ""
	srv := start(t, cfg)

	if srv.HTTPAddress() != "" {
		t.Errorf("HTTPAddress() = %q, want nothing", srv.HTTPAddress())
	}

	if err := checkHealth(t, srv.Address(), insecure.NewCredentials()); err != nil {
		t.Errorf("gRPC failed: %v", err)
	}
}

func TestNewReportsErrors(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to listen: %v", err)
	}
	defer busy.Close()

	tests := []struct {
		name   string
		change func(*server.Config)
	}{
		{name: "неизвестная база", change: func(c *server.Config) { c.DatabaseDSN = "mysql://localhost" }},
		{name: "адрес gRPC занят", change: func(c *server.Config) { c.Address = busy.Addr().String() }},
		{name: "адрес REST занят", change: func(c *server.Config) { c.HTTPAddress = busy.Addr().String() }},
		{name: "невозможная трудоёмкость", change: func(c *server.Config) { c.HashCost = bcrypt.MaxCost + 1 }},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Если New оставит базу открытой, в Windows тест не сможет удалить
			// временный каталог и провалится.
			cfg := config(t)
			tt.change(&cfg)

			if _, err := server.New(t.Context(), cfg, slog.New(slog.DiscardHandler)); err == nil {
				t.Error("New() returned no error")
			}
		})
	}
}

// Контекст может быть отменён ещё до того, как сервер начал принимать запросы.
func TestRunWithCanceledContext(t *testing.T) {
	srv, err := server.New(t.Context(), config(t), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	if err := srv.Run(ctx); err != nil {
		t.Errorf("Run() returned error: %v", err)
	}
}

// beginRequest отправляет серверу запрос REST без тела, в котором size байт, и ждёт,
// пока обработчик начнёт это тело читать.
func beginRequest(t *testing.T, srv *server.Server, size int) (net.Conn, *bufio.Reader) {
	t.Helper()

	conn, err := net.Dial("tcp", srv.HTTPAddress())
	if err != nil {
		t.Fatalf("failed to connect: %v", err)
	}
	t.Cleanup(func() { conn.Close() })

	if err := conn.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatalf("failed to set deadline: %v", err)
	}

	fmt.Fprintf(conn, "POST /v1/auth/kdf-params HTTP/1.1\r\nHost: localhost\r\n"+
		"Content-Length: %d\r\nExpect: 100-continue\r\n\r\n", size)

	reader := bufio.NewReader(conn)

	// Такой ответ сервер отправляет, когда обработчику понадобилось тело.
	resp, err := http.ReadResponse(reader, nil)
	if err != nil || resp.StatusCode != http.StatusContinue {
		t.Fatalf("response to the headers = %+v, %v; want 100 Continue", resp, err)
	}

	return conn, reader
}

func TestShutdownWaitsForRequests(t *testing.T) {
	const body = `{"login": "alice"}`

	srv, stop, stopped := launch(t, config(t))
	conn, reader := beginRequest(t, srv, len(body))

	stop()

	// Остановка началась, когда сервер перестал принимать соединения.
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		extra, err := net.DialTimeout("tcp", srv.HTTPAddress(), 100*time.Millisecond)
		if err != nil {
			break
		}

		extra.Close()

		if time.Now().After(deadline) {
			t.Fatal("server keeps accepting connections")
		}
	}

	if _, err := io.WriteString(conn, body); err != nil {
		t.Fatalf("failed to finish the request: %v", err)
	}

	resp, err := http.ReadResponse(reader, nil)
	if err != nil {
		t.Fatalf("request was interrupted: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Errorf("server returned %s, want 200", resp.Status)
	}

	if err := <-stopped; err != nil {
		t.Errorf("Run() returned error: %v", err)
	}
}

// TestShutdownInterruptsStuckRequests проверяет, что соединение с запросом, который
// не завершился вовремя, не остаётся открытым после остановки сервера.
func TestShutdownInterruptsStuckRequests(t *testing.T) {
	cfg := config(t)
	cfg.ShutdownTimeout = 100 * time.Millisecond

	srv, stop, stopped := launch(t, cfg)
	_, reader := beginRequest(t, srv, 1)

	stop()

	if err := <-stopped; !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Run() = %v, want context.DeadlineExceeded", err)
	}

	if _, err := reader.ReadByte(); err == nil || os.IsTimeout(err) {
		t.Errorf("reading from the connection = %v, want it to be closed", err)
	}
}

// restClient вызывает REST API сервера.
type restClient struct {
	t     *testing.T
	base  string
	token string
}

// call отправляет запрос и возвращает код и разобранный ответ.
func (c restClient) call(method, path string, body map[string]any) (int, map[string]any) {
	c.t.Helper()

	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			c.t.Fatalf("failed to encode request: %v", err)
		}

		reader = bytes.NewReader(raw)
	}

	req, err := http.NewRequestWithContext(c.t.Context(), method, c.base+path, reader)
	if err != nil {
		c.t.Fatalf("failed to create request: %v", err)
	}

	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatalf("%s %s failed: %v", method, path, err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		c.t.Fatalf("failed to read response: %v", err)
	}

	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		c.t.Fatalf("%s %s returned %d and not JSON: %s", method, path, resp.StatusCode, raw)
	}

	return resp.StatusCode, decoded
}

func b64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

func registerBody(login string) map[string]any {
	return map[string]any{
		"login":           login,
		"authKey":         b64(bytes.Repeat([]byte{1}, 32)),
		"kdf":             map[string]any{"salt": b64(bytes.Repeat([]byte{2}, 16)), "time": 3, "memoryKib": 65536, "threads": 4},
		"wrappedVaultKey": b64([]byte("wrapped key")),
	}
}

func TestRESTScenario(t *testing.T) {
	srv := start(t, config(t))
	client := restClient{t: t, base: "http://" + srv.HTTPAddress()}

	code, resp := client.call(http.MethodPost, "/v1/auth/register", registerBody("alice"))
	if code != http.StatusOK {
		t.Fatalf("registration returned %d: %v", code, resp)
	}

	client.token = resp["session"].(map[string]any)["token"].(string)
	path := "/v1/records/" + recordID

	if code, resp := client.call(http.MethodPut, path, map[string]any{"payload": b64([]byte("v1"))}); code != http.StatusOK || resp["revision"] != "1" {
		t.Fatalf("PUT returned %d: %v", code, resp)
	}

	if code, resp := client.call(http.MethodGet, path, nil); code != http.StatusOK ||
		resp["record"].(map[string]any)["payload"] != b64([]byte("v1")) {
		t.Errorf("GET returned %d: %v", code, resp)
	}

	if code, resp := client.call(http.MethodPut, path, map[string]any{"payload": b64([]byte("v2"))}); code != http.StatusConflict {
		t.Errorf("PUT with a stale revision returned %d: %v, want 409", code, resp)
	}

	if code, resp := client.call(http.MethodDelete, path+"?baseRevision=1", nil); code != http.StatusOK || resp["revision"] != "2" {
		t.Errorf("DELETE returned %d: %v", code, resp)
	}

	if code, resp := client.call(http.MethodGet, "/v1/records?sinceRevision=1", nil); code != http.StatusOK || len(resp["records"].([]any)) != 1 {
		t.Errorf("listing changes returned %d: %v", code, resp)
	}

	if code, resp := client.call(http.MethodPost, "/v1/auth/logout", map[string]any{}); code != http.StatusOK {
		t.Errorf("logout returned %d: %v", code, resp)
	}

	if code, _ := client.call(http.MethodGet, path, nil); code != http.StatusUnauthorized {
		t.Errorf("GET after logout returned %d, want 401", code)
	}
}

func TestRESTRejectsHugeBody(t *testing.T) {
	srv := start(t, config(t))
	client := restClient{t: t, base: "http://" + srv.HTTPAddress()}

	_, resp := client.call(http.MethodPost, "/v1/auth/register", registerBody("alice"))
	client.token = resp["session"].(map[string]any)["token"].(string)

	body := map[string]any{"payload": strings.Repeat("A", 24<<20)}
	if code, _ := client.call(http.MethodPut, "/v1/records/"+recordID, body); code != http.StatusBadRequest {
		t.Errorf("a huge body returned %d, want 400", code)
	}
}

// Swagger описывает то, что сервер делает на самом деле: каждый путь из документа
// должен обслуживаться.
func TestSwaggerMatchesServer(t *testing.T) {
	srv := start(t, config(t))
	client := restClient{t: t, base: "http://" + srv.HTTPAddress()}

	if code, served := client.call(http.MethodGet, gateway.SwaggerPath, nil); code != http.StatusOK || served["swagger"] != "2.0" {
		t.Fatalf("%s returned %d", gateway.SwaggerPath, code)
	}

	var doc struct {
		Paths map[string]map[string]struct {
			Summary string `json:"summary"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(swagger.JSON, &doc); err != nil {
		t.Fatalf("failed to parse swagger: %v", err)
	}

	if len(doc.Paths) == 0 {
		t.Fatal("swagger describes no paths")
	}

	for path, methods := range doc.Paths {
		for method, operation := range methods {
			method = strings.ToUpper(method)

			if operation.Summary == "" {
				t.Errorf("%s %s has no summary", method, path)
			}

			// Запрос пустой и без токена, поэтому сервер его отклонит, но именно
			// как неправильный, а не как обращение к неизвестному адресу.
			code, resp := client.call(method, strings.ReplaceAll(path, "{id}", recordID), map[string]any{})
			if code != http.StatusBadRequest && code != http.StatusUnauthorized {
				t.Errorf("%s %s returned %d: %v, want 400 or 401", method, path, code, resp)
			}
		}
	}
}
