// Package grpcapi отвечает на вызовы gRPC: переводит сообщения протокола в вызовы
// сервисов, проверяет токены и превращает ошибки в коды ответа.
package grpcapi

import (
	"context"
	"log/slog"

	"google.golang.org/grpc"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"

	pb "github.com/Vortex-art-01/GophKeeper/internal/proto/gophkeeper/v1"
	"github.com/Vortex-art-01/GophKeeper/internal/protocol"
	"github.com/Vortex-art-01/GophKeeper/internal/server/auth"
	"github.com/Vortex-art-01/GophKeeper/internal/server/storage"
	"github.com/Vortex-art-01/GophKeeper/internal/vaultcrypto"
)

// AuthService регистрирует пользователей и управляет сессиями.
type AuthService interface {
	// KDFParams возвращает параметры вывода ключей для логина.
	KDFParams(ctx context.Context, login string) (vaultcrypto.KDFParams, error)
	// Register создаёт учётную запись и открывает сессию.
	Register(ctx context.Context, reg auth.Registration) (auth.Token, error)
	// Login открывает сессию и возвращает зашифрованный ключ хранилища.
	Login(ctx context.Context, login string, authKey []byte) (auth.Token, []byte, error)
	// Logout закрывает сессию.
	Logout(ctx context.Context, token string) error
	// Authenticate возвращает идентификатор владельца токена.
	Authenticate(ctx context.Context, token string) (string, error)
}

// VaultService управляет записями пользователя.
type VaultService interface {
	// Put создаёт или изменяет запись.
	Put(ctx context.Context, userID, id string, base int64, payload []byte) (storage.Record, error)
	// Delete удаляет запись.
	Delete(ctx context.Context, userID, id string, base int64) (storage.Record, error)
	// Get возвращает запись.
	Get(ctx context.Context, userID, id string) (storage.Record, error)
	// Changes возвращает записи, изменённые после ревизии.
	Changes(ctx context.Context, userID string, since int64, pageSize int) (storage.Page, error)
}

// Services — то, без чего сервер не может отвечать на запросы.
type Services struct {
	// Auth — учётные записи и сессии.
	Auth AuthService
	// Vault — записи пользователей.
	Vault VaultService
	// Ping проверяет, что хранилище доступно. От ответа зависят результат проверки
	// работоспособности и то, как клиент узнаёт о непредвиденной ошибке.
	Ping func(ctx context.Context) error
	// Log — журнал запросов и ошибок.
	Log *slog.Logger
}

// NewServer создаёт gRPC-сервер со всеми методами GophKeeper и стандартной
// проверкой работоспособности. Параметры opts дополняют настройки, например
// задают сертификат.
func NewServer(services Services, opts ...grpc.ServerOption) *grpc.Server {
	opts = append(opts,
		grpc.MaxRecvMsgSize(protocol.MaxMessageSize),
		grpc.ChainUnaryInterceptor(
			logging(services.Log),
			convertErrors(services.Log, services.Ping),
			recoverPanics,
			authenticate(services.Auth),
		),
	)

	server := grpc.NewServer(opts...)
	pb.RegisterAuthServiceServer(server, &authServer{auth: services.Auth})
	pb.RegisterVaultServiceServer(server, &vaultServer{vault: services.Vault})
	healthpb.RegisterHealthServer(server, &healthServer{ping: services.Ping})

	return server
}

// healthServer отвечает на стандартный запрос работоспособности.
type healthServer struct {
	healthpb.UnimplementedHealthServer

	ping func(ctx context.Context) error
}

// Check сообщает, может ли сервер работать с хранилищем.
func (s *healthServer) Check(ctx context.Context, _ *healthpb.HealthCheckRequest) (*healthpb.HealthCheckResponse, error) {
	if err := s.ping(ctx); err != nil {
		return &healthpb.HealthCheckResponse{Status: healthpb.HealthCheckResponse_NOT_SERVING}, nil
	}

	return &healthpb.HealthCheckResponse{Status: healthpb.HealthCheckResponse_SERVING}, nil
}
