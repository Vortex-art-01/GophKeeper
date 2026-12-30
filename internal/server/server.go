// Package server собирает сервер GophKeeper из частей и управляет его жизнью:
// открывает хранилище, принимает соединения gRPC и HTTP и завершает работу, не
// обрывая начатые запросы.
package server

import (
	"cmp"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"

	"golang.org/x/sync/errgroup"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"

	"github.com/Vortex-art-01/GophKeeper/internal/protocol"
	"github.com/Vortex-art-01/GophKeeper/internal/server/auth"
	"github.com/Vortex-art-01/GophKeeper/internal/server/gateway"
	"github.com/Vortex-art-01/GophKeeper/internal/server/grpcapi"
	"github.com/Vortex-art-01/GophKeeper/internal/server/storage"
	"github.com/Vortex-art-01/GophKeeper/internal/server/vault"
)

const (
	// defaultShutdownTimeout — сколько сервер ждёт начатые запросы при остановке, если
	// в настройках не указано другое.
	defaultShutdownTimeout = 10 * time.Second

	// headerTimeout — сколько HTTP-сервер ждёт заголовки запроса.
	headerTimeout = 10 * time.Second

	// pipeSize — буфер соединения, через которое шлюз обращается к gRPC.
	pipeSize = 1 << 20

	// pepperName — имя секрета сервера в хранилище.
	pepperName = "kdf-pepper"
)

// Config — настройки сервера.
type Config struct {
	// Address — адрес gRPC, например localhost:3200.
	Address string
	// HTTPAddress — адрес REST/JSON. Пустой — REST выключен.
	HTTPAddress string
	// DatabaseDSN — строка подключения к базе, см. [storage.Open].
	DatabaseDSN string
	// TLS — настройки шифрования соединений; nil — соединения не шифруются.
	TLS *tls.Config
	// SessionTTL — срок жизни сессии.
	SessionTTL time.Duration
	// HashCost — трудоёмкость bcrypt; 0 — значение по умолчанию.
	HashCost int
	// ShutdownTimeout — сколько ждать начатые запросы при остановке; 0 — значение по
	// умолчанию.
	ShutdownTimeout time.Duration
}

// Server — сервер GophKeeper. Создаётся функцией [New], работает, пока выполняется
// [Server.Run].
type Server struct {
	log             *slog.Logger
	store           *storage.Storage
	shutdownTimeout time.Duration

	grpc     *grpc.Server
	listener net.Listener

	// Поля ниже заполнены, только если включён REST.
	http         *http.Server
	httpListener net.Listener
	internal     *grpc.Server
	pipe         *bufconn.Listener
	conn         *grpc.ClientConn
}

// New открывает хранилище и занимает адреса. Запросы сервер начнёт принимать в
// [Server.Run].
func New(ctx context.Context, cfg Config, log *slog.Logger) (_ *Server, err error) {
	s := &Server{log: log, shutdownTimeout: cmp.Or(cfg.ShutdownTimeout, defaultShutdownTimeout)}

	// Если что-то не удалось, всё открытое к этому моменту нужно закрыть.
	defer func() {
		if err != nil {
			err = errors.Join(err, s.close())
		}
	}()

	if s.store, err = storage.Open(ctx, cfg.DatabaseDSN); err != nil {
		return nil, err
	}

	services, err := s.services(ctx, cfg)
	if err != nil {
		return nil, err
	}

	var opts []grpc.ServerOption
	if cfg.TLS != nil {
		opts = append(opts, grpc.Creds(credentials.NewTLS(cfg.TLS)))
	}

	s.grpc = grpcapi.NewServer(services, opts...)

	if s.listener, err = net.Listen("tcp", cfg.Address); err != nil {
		return nil, fmt.Errorf("listen gRPC address: %w", err)
	}

	if cfg.HTTPAddress != "" {
		if err := s.setupHTTP(ctx, cfg, services); err != nil {
			return nil, err
		}
	}

	return s, nil
}

// Address возвращает адрес, на котором сервер принимает gRPC. Полезен, если в
// настройках указан порт 0.
func (s *Server) Address() string {
	return s.listener.Addr().String()
}

// HTTPAddress возвращает адрес REST/JSON или пустую строку, если REST выключен.
func (s *Server) HTTPAddress() string {
	if s.httpListener == nil {
		return ""
	}

	return s.httpListener.Addr().String()
}

// Run принимает запросы, пока не отменён ctx, а затем дожидается завершения
// начатых и закрывает хранилище. Запросы, которые не успели завершиться за
// отведённое на остановку время, прерывает. Повторно запустить сервер нельзя.
func (s *Server) Run(ctx context.Context) error {
	group, ctx := errgroup.WithContext(ctx)

	s.log.Info("server started", slog.String("grpc", s.Address()), slog.String("http", s.HTTPAddress()))

	group.Go(func() error { return serveGRPC(s.grpc, s.listener) })

	if s.http != nil {
		group.Go(func() error { return serveGRPC(s.internal, s.pipe) })
		group.Go(s.serveHTTP)
	}

	// Контекст отменяется и по просьбе вызывающего, и если один из серверов
	// остановился с ошибкой. В обоих случаях нужно остановить остальные.
	group.Go(func() error {
		<-ctx.Done()
		s.log.Info("server is shutting down")

		return s.shutdown()
	})

	return errors.Join(group.Wait(), s.close())
}

// services создаёт сервисы, которые отвечают на запросы.
func (s *Server) services(ctx context.Context, cfg Config) (grpcapi.Services, error) {
	pepper, err := s.store.Secret(ctx, pepperName)
	if err != nil {
		return grpcapi.Services{}, err
	}

	authService, err := auth.New(s.store, auth.Config{
		SessionTTL: cfg.SessionTTL,
		Pepper:     pepper,
		HashCost:   cfg.HashCost,
	})
	if err != nil {
		return grpcapi.Services{}, err
	}

	return grpcapi.Services{
		Auth:  authService,
		Vault: vault.New(s.store, nil),
		Ping:  s.store.Ping,
		Log:   s.log,
	}, nil
}

// setupHTTP готовит REST/JSON.
//
// Шлюз обращается к отдельному экземпляру gRPC-сервера через соединение в памяти.
// Так запросы REST проходят те же проверки, что и gRPC, но не выходят в сеть и не
// шифруются второй раз.
func (s *Server) setupHTTP(ctx context.Context, cfg Config, services grpcapi.Services) error {
	s.pipe = bufconn.Listen(pipeSize)
	s.internal = grpcapi.NewServer(services)

	var err error

	s.conn, err = grpc.NewClient("passthrough:///internal",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return s.pipe.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(protocol.MaxMessageSize)),
	)
	if err != nil {
		return fmt.Errorf("connect gateway: %w", err)
	}

	handler, err := gateway.New(ctx, s.conn)
	if err != nil {
		return err
	}

	s.http = &http.Server{
		Handler:           handler,
		TLSConfig:         cfg.TLS.Clone(),
		ReadHeaderTimeout: headerTimeout,
		ErrorLog:          slog.NewLogLogger(s.log.Handler(), slog.LevelWarn),
	}

	if s.httpListener, err = net.Listen("tcp", cfg.HTTPAddress); err != nil {
		return fmt.Errorf("listen HTTP address: %w", err)
	}

	return nil
}

// serveHTTP принимает запросы REST/JSON до остановки сервера.
func (s *Server) serveHTTP() error {
	serve := s.http.Serve
	if s.http.TLSConfig != nil {
		serve = func(l net.Listener) error { return s.http.ServeTLS(l, "", "") }
	}

	if err := serve(s.httpListener); !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("HTTP server: %w", err)
	}

	return nil
}

// shutdown перестаёт принимать запросы и ждёт завершения начатых. Шлюз
// останавливается первым: ему нужен работающий gRPC.
func (s *Server) shutdown() error {
	var err error

	if s.http != nil {
		// Контекст Run уже отменён, ждать по нему нельзя.
		ctx, cancel := context.WithTimeout(context.Background(), s.shutdownTimeout)
		defer cancel()

		// Когда время выходит, Shutdown только перестаёт ждать. Соединения он
		// оставляет открытыми, хотя gRPC, без которого запросы не выполнить, сейчас
		// остановится.
		if err = s.http.Shutdown(ctx); err != nil {
			err = errors.Join(fmt.Errorf("stop HTTP server: %w", err), s.http.Close())
		}

		stopGRPC(s.internal, s.shutdownTimeout)
	}

	stopGRPC(s.grpc, s.shutdownTimeout)

	return err
}

// close освобождает всё, что открыл New. Listener, который уже закрыл
// остановившийся сервер, повторно закрывается без последствий.
func (s *Server) close() error {
	var errs []error

	for _, listener := range []net.Listener{s.listener, s.httpListener} {
		if listener == nil {
			continue
		}

		if err := listener.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			errs = append(errs, err)
		}
	}

	if s.conn != nil {
		errs = append(errs, s.conn.Close())
	}

	if s.store != nil {
		errs = append(errs, s.store.Close())
	}

	return errors.Join(errs...)
}

// serveGRPC принимает вызовы до остановки сервера.
func serveGRPC(server *grpc.Server, listener net.Listener) error {
	// ErrServerStopped приходит, если остановить сервер раньше, чем он начал
	// принимать соединения.
	if err := server.Serve(listener); err != nil && !errors.Is(err, grpc.ErrServerStopped) {
		return fmt.Errorf("gRPC server: %w", err)
	}

	return nil
}

// stopGRPC дожидается начатых запросов, но не дольше timeout.
func stopGRPC(server *grpc.Server, timeout time.Duration) {
	timer := time.AfterFunc(timeout, server.Stop)
	defer timer.Stop()

	server.GracefulStop()
}
