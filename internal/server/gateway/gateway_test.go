package gateway_test

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	"github.com/Vortex-art-01/GophKeeper/api/swagger"
	pb "github.com/Vortex-art-01/GophKeeper/internal/proto/gophkeeper/v1"
	"github.com/Vortex-art-01/GophKeeper/internal/server/gateway"
)

// authStub заменяет сервис аутентификации: запоминает токен и отвечает заданной
// ошибкой.
type authStub struct {
	pb.UnimplementedAuthServiceServer

	token []string
	code  codes.Code
}

func (s *authStub) Logout(ctx context.Context, _ *pb.LogoutRequest) (*pb.LogoutResponse, error) {
	s.token = metadata.ValueFromIncomingContext(ctx, "authorization")

	return &pb.LogoutResponse{}, status.Error(s.code, "reason")
}

// newGateway возвращает шлюз к серверу gRPC, который работает в памяти.
func newGateway(t *testing.T, auth *authStub) (http.Handler, *health.Server) {
	t.Helper()

	listener := bufconn.Listen(1 << 20)
	srv := grpc.NewServer()
	healthServer := health.NewServer()

	pb.RegisterAuthServiceServer(srv, auth)
	healthpb.RegisterHealthServer(srv, healthServer)

	go srv.Serve(listener)
	t.Cleanup(srv.Stop)

	conn, err := grpc.NewClient("passthrough:///memory",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return listener.DialContext(ctx) }),
	)
	if err != nil {
		t.Fatalf("NewClient() returned error: %v", err)
	}

	t.Cleanup(func() { conn.Close() })

	handler, err := gateway.New(t.Context(), conn)
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}

	return handler, healthServer
}

func serve(handler http.Handler, method, path, body string) *http.Response {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer token")

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	return rec.Result()
}

func TestErrorCodes(t *testing.T) {
	tests := map[codes.Code]int{
		codes.OK:                http.StatusOK,
		codes.InvalidArgument:   http.StatusBadRequest,
		codes.Unauthenticated:   http.StatusUnauthorized,
		codes.NotFound:          http.StatusNotFound,
		codes.AlreadyExists:     http.StatusConflict,
		codes.Aborted:           http.StatusConflict,
		codes.ResourceExhausted: http.StatusTooManyRequests,
		codes.Unavailable:       http.StatusServiceUnavailable,
		codes.Internal:          http.StatusInternalServerError,
	}

	for code, want := range tests {
		t.Run(code.String(), func(t *testing.T) {
			auth := &authStub{code: code}
			handler, _ := newGateway(t, auth)

			if got := serve(handler, http.MethodPost, "/v1/auth/logout", "{}").StatusCode; got != want {
				t.Errorf("status = %d, want %d", got, want)
			}

			if len(auth.token) != 1 || auth.token[0] != "Bearer token" {
				t.Errorf("gRPC server received token %q", auth.token)
			}
		})
	}
}

func TestSwagger(t *testing.T) {
	handler, _ := newGateway(t, &authStub{})
	resp := serve(handler, http.MethodGet, gateway.SwaggerPath, "")

	body, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusOK || !bytes.Equal(body, swagger.JSON) {
		t.Errorf("%s returned %d, %d bytes, %v", gateway.SwaggerPath, resp.StatusCode, len(body), err)
	}

	if got := resp.Header.Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q", got)
	}
}

func TestHealth(t *testing.T) {
	handler, healthServer := newGateway(t, &authStub{})

	if got := serve(handler, http.MethodGet, "/healthz", "").StatusCode; got != http.StatusOK {
		t.Errorf("status of a working server = %d, want 200", got)
	}

	healthServer.Shutdown()

	if got := serve(handler, http.MethodGet, "/healthz", "").StatusCode; got != http.StatusServiceUnavailable {
		t.Errorf("status of a stopping server = %d, want 503", got)
	}
}

func TestUnknownPath(t *testing.T) {
	handler, _ := newGateway(t, &authStub{})

	if got := serve(handler, http.MethodGet, "/v1/unknown", "").StatusCode; got != http.StatusNotFound {
		t.Errorf("status = %d, want 404", got)
	}
}
