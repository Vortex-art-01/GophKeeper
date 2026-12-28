// Package servertest запускает настоящий сервер GophKeeper для тестов клиента.
package servertest

import (
	"context"
	"crypto/tls"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/Vortex-art-01/GophKeeper/internal/server"
	"github.com/Vortex-art-01/GophKeeper/internal/server/certgen"
)

// Server — сервер, который работает, пока идёт тест.
type Server struct {
	// Address — адрес gRPC. После [Server.Restart] не меняется.
	Address string
	// Database — путь к файлу базы SQLite.
	Database string
	// CACert — сертификат сервера в формате PEM; nil, если соединения не
	// шифруются.
	CACert []byte

	tls  *tls.Config
	stop func()
}

// Start запускает сервер с пустой базой на свободном порту. Соединения он не
// шифрует. В конце теста сервер остановится сам.
func Start(t testing.TB) *Server {
	t.Helper()

	return start(t, &Server{})
}

// StartTLS делает то же, что [Start], но сервер шифрует соединения.
func StartTLS(t testing.TB) *Server {
	t.Helper()

	certPEM, keyPEM, err := certgen.Generate([]string{"127.0.0.1"}, time.Now().Add(-time.Minute), time.Hour)
	if err != nil {
		t.Fatalf("failed to generate certificate: %v", err)
	}

	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatalf("failed to load certificate: %v", err)
	}

	return start(t, &Server{
		CACert: certPEM,
		tls:    &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS13},
	})
}

// Stop останавливает сервер. Повторный вызов ничего не делает.
func (s *Server) Stop() {
	if s.stop != nil {
		s.stop()
		s.stop = nil
	}
}

// Restart запускает остановленный сервер на прежнем адресе и с прежней базой.
func (s *Server) Restart(t testing.TB) {
	t.Helper()

	srv, err := server.New(t.Context(), server.Config{
		Address:     s.Address,
		DatabaseDSN: "sqlite:" + s.Database,
		TLS:         s.tls,
		SessionTTL:  time.Hour,
		HashCost:    bcrypt.MinCost,
	}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("failed to start test server: %v", err)
	}

	s.Address = srv.Address()
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan error, 1)

	go func() { stopped <- srv.Run(ctx) }()

	s.stop = func() {
		cancel()

		if err := <-stopped; err != nil {
			t.Errorf("test server failed: %v", err)
		}
	}
}

// start запускает сервер в первый раз.
func start(t testing.TB, s *Server) *Server {
	t.Helper()

	s.Address = "127.0.0.1:0"
	s.Database = filepath.Join(t.TempDir(), "server.db")
	s.Restart(t)
	t.Cleanup(s.Stop)

	return s
}
