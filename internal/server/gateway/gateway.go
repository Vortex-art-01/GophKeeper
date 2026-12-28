// Package gateway открывает методы GophKeeper как REST/JSON. Каждый запрос HTTP
// он переводит в вызов gRPC, поэтому проверка токенов, пределы и журнал у обоих
// протоколов общие.
package gateway

import (
	"context"
	"fmt"
	"net/http"

	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	"google.golang.org/grpc"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"

	"github.com/Vortex-art-01/GophKeeper/api/swagger"
	pb "github.com/Vortex-art-01/GophKeeper/internal/proto/gophkeeper/v1"
	"github.com/Vortex-art-01/GophKeeper/internal/protocol"
)

const (
	// SwaggerPath — адрес, по которому сервер отдаёт описание протокола.
	SwaggerPath = "/swagger.json"

	// maxBodySize — предел тела запроса. Содержимое записи приходит в base64 и
	// становится на треть больше; мебибайт сверху оставлен на остальные поля.
	maxBodySize = protocol.MaxPayloadSize/3*4 + 1<<20
)

// New возвращает обработчик HTTP, который передаёт запросы серверу gRPC через
// соединение conn. Кроме методов протокола он отвечает на [SwaggerPath] и
// /healthz.
func New(ctx context.Context, conn *grpc.ClientConn) (http.Handler, error) {
	mux := runtime.NewServeMux(runtime.WithHealthzEndpoint(healthpb.NewHealthClient(conn)))

	if err := pb.RegisterAuthServiceHandler(ctx, mux, conn); err != nil {
		return nil, fmt.Errorf("register auth service: %w", err)
	}

	if err := pb.RegisterVaultServiceHandler(ctx, mux, conn); err != nil {
		return nil, fmt.Errorf("register vault service: %w", err)
	}

	if err := mux.HandlePath(http.MethodGet, SwaggerPath, serveSwagger); err != nil {
		return nil, fmt.Errorf("register swagger: %w", err)
	}

	return http.MaxBytesHandler(mux, maxBodySize), nil
}

// serveSwagger отдаёт описание протокола.
func serveSwagger(w http.ResponseWriter, _ *http.Request, _ map[string]string) {
	w.Header().Set("Content-Type", "application/json")
	// Клиент мог отключиться, исправить это сервер не может.
	_, _ = w.Write(swagger.JSON)
}
