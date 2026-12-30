package grpcapi

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	pb "github.com/Vortex-art-01/GophKeeper/internal/proto/gophkeeper/v1"
	"github.com/Vortex-art-01/GophKeeper/internal/protocol"
	"github.com/Vortex-art-01/GophKeeper/internal/server/auth"
	"github.com/Vortex-art-01/GophKeeper/internal/server/storage"
	"github.com/Vortex-art-01/GophKeeper/internal/server/vault"
)

// publicMethods — методы, которые доступны без токена. Все остальные, в том числе
// добавленные позже, его требуют.
var publicMethods = map[string]bool{
	pb.AuthService_GetKDFParams_FullMethodName: true,
	pb.AuthService_Register_FullMethodName:     true,
	pb.AuthService_Login_FullMethodName:        true,
	healthpb.Health_Check_FullMethodName:       true,
}

// errorCodes сопоставляет ошибки сервисов с кодами gRPC.
var errorCodes = []struct {
	err  error
	code codes.Code
}{
	{auth.ErrInvalidArgument, codes.InvalidArgument},
	{vault.ErrInvalidArgument, codes.InvalidArgument},
	{auth.ErrInvalidCredentials, codes.Unauthenticated},
	{auth.ErrInvalidSession, codes.Unauthenticated},
	{auth.ErrTooManyAttempts, codes.ResourceExhausted},
	{storage.ErrLoginTaken, codes.AlreadyExists},
	{storage.ErrNotFound, codes.NotFound},
	{storage.ErrRevisionConflict, codes.Aborted},
}

// caller — тот, кто прислал запрос.
type caller struct {
	userID string
	token  string
}

// callerKey — ключ, под которым caller лежит в контексте запроса.
type callerKey struct{}

// callerFrom возвращает того, кто прислал запрос. Методы, которым он нужен,
// выполняются только после authenticate.
func callerFrom(ctx context.Context) caller {
	c, _ := ctx.Value(callerKey{}).(caller)

	return c
}

// logging пишет в журнал имя метода, код ответа и длительность каждого вызова.
// Содержимое запросов в журнал не попадает.
func logging(log *slog.Logger) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		start := time.Now()

		resp, err := handler(ctx, req)

		log.LogAttrs(ctx, slog.LevelInfo, "rpc handled",
			slog.String("method", info.FullMethod),
			slog.String("code", status.Code(err).String()),
			slog.Duration("duration", time.Since(start)),
		)

		return resp, err
	}
}

// pingTimeout — сколько ждать ответа хранилища, чтобы понять причину ошибки.
const pingTimeout = 2 * time.Second

// convertErrors переводит ошибки сервисов в коды gRPC. Непредвиденную ошибку он
// пишет в журнал, а клиенту сообщает только о том, что она случилась.
//
// Если при этом не отвечает хранилище, что проверяет функция ping, клиент получает
// код Unavailable: сервер сейчас бесполезен, и запрос стоит повторить позже.
func convertErrors(log *slog.Logger, ping func(ctx context.Context) error) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		resp, err := handler(ctx, req)
		if err == nil {
			return resp, nil
		}

		for _, known := range errorCodes {
			if errors.Is(err, known.err) {
				return nil, status.Error(known.code, err.Error())
			}
		}

		// Клиент ушёл или не дождался ответа — это не сбой сервера.
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, status.FromContextError(ctxErr).Err()
		}

		log.LogAttrs(ctx, slog.LevelError, "rpc failed",
			slog.String("method", info.FullMethod),
			slog.Any("error", err),
		)

		pingCtx, cancel := context.WithTimeout(ctx, pingTimeout)
		defer cancel()

		if ping(pingCtx) != nil {
			return nil, status.Error(codes.Unavailable, "storage is unavailable")
		}

		return nil, status.Error(codes.Internal, "internal error")
	}
}

// recoverPanics превращает панику обработчика в ошибку, чтобы один запрос не
// остановил весь сервер.
func recoverPanics(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (resp any, err error) {
	defer func() {
		if r := recover(); r != nil {
			resp, err = nil, fmt.Errorf("panic: %v\n%s", r, debug.Stack())
		}
	}()

	return handler(ctx, req)
}

// authenticate проверяет токен сессии и кладёт в контекст сведения о
// пользователе.
func authenticate(service AuthService) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		if publicMethods[info.FullMethod] {
			return handler(ctx, req)
		}

		token, ok := tokenFrom(ctx)
		if !ok {
			return nil, auth.ErrInvalidSession
		}

		userID, err := service.Authenticate(ctx, token)
		if err != nil {
			return nil, err
		}

		return handler(context.WithValue(ctx, callerKey{}, caller{userID: userID, token: token}), req)
	}
}

// tokenFrom достаёт токен из метаданных запроса.
func tokenFrom(ctx context.Context) (string, bool) {
	values := metadata.ValueFromIncomingContext(ctx, protocol.AuthorizationKey)
	if len(values) == 0 {
		return "", false
	}

	return protocol.ParseBearer(values[0])
}
