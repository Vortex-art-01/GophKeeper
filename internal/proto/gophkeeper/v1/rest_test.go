package gophkeeperv1_test

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/Vortex-art-01/GophKeeper/internal/proto/gophkeeper/v1"
)

// recorder — сервер gRPC, который запоминает последний вызов и отвечает заранее
// заданным сообщением.
type recorder struct {
	method   string
	request  proto.Message
	response proto.Message
}

func (r *recorder) intercept(_ context.Context, req any, info *grpc.UnaryServerInfo, _ grpc.UnaryHandler) (any, error) {
	r.method, r.request = info.FullMethod, req.(proto.Message)

	return r.response, nil
}

// start возвращает обработчик REST, который передаёт вызовы этому серверу.
func (r *recorder) start(t *testing.T) http.Handler {
	t.Helper()

	listener := bufconn.Listen(1 << 20)
	srv := grpc.NewServer(grpc.UnaryInterceptor(r.intercept))
	pb.RegisterAuthServiceServer(srv, pb.UnimplementedAuthServiceServer{})
	pb.RegisterVaultServiceServer(srv, pb.UnimplementedVaultServiceServer{})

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

	mux := runtime.NewServeMux()
	if err := pb.RegisterAuthServiceHandler(t.Context(), mux, conn); err != nil {
		t.Fatalf("RegisterAuthServiceHandler() returned error: %v", err)
	}

	if err := pb.RegisterVaultServiceHandler(t.Context(), mux, conn); err != nil {
		t.Fatalf("RegisterVaultServiceHandler() returned error: %v", err)
	}

	return mux
}

// TestREST закрепляет адреса и формат REST API. Их задают аннотации в api/proto, и
// неосторожная правка сломала бы программы, которые уже пользуются протоколом.
func TestREST(t *testing.T) {
	const id = "22222222-2222-4222-8222-222222222222"

	var (
		now     = timestamppb.New(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC))
		kdf     = &pb.KDFParams{Salt: []byte("salt"), Time: 3, MemoryKib: 65536, Threads: 4}
		session = &pb.Session{Token: "token", ExpiresAt: now}
	)

	const (
		kdfJSON     = `{"salt": "c2FsdA==", "time": 3, "memoryKib": 65536, "threads": 4}`
		sessionJSON = `{"token": "token", "expiresAt": "2026-12-28T12:00:00Z"}`
		changedJSON = `{"revision": "8", "updatedAt": "2026-12-28T12:00:00Z"}`
	)

	tests := []struct {
		method string // метод HTTP
		path   string
		body   string

		call     string // метод gRPC
		request  proto.Message
		response proto.Message
		want     string // ответ REST
	}{
		{
			method: http.MethodPost, path: "/v1/auth/kdf-params", body: `{"login": "alice"}`,
			call:     pb.AuthService_GetKDFParams_FullMethodName,
			request:  &pb.GetKDFParamsRequest{Login: "alice"},
			response: &pb.GetKDFParamsResponse{Kdf: kdf},
			want:     `{"kdf": ` + kdfJSON + `}`,
		},
		{
			method: http.MethodPost, path: "/v1/auth/register",
			body:     `{"login": "alice", "authKey": "a2V5", "wrappedVaultKey": "d3JhcA==", "kdf": ` + kdfJSON + `}`,
			call:     pb.AuthService_Register_FullMethodName,
			request:  &pb.RegisterRequest{Login: "alice", AuthKey: []byte("key"), Kdf: kdf, WrappedVaultKey: []byte("wrap")},
			response: &pb.RegisterResponse{Session: session},
			want:     `{"session": ` + sessionJSON + `}`,
		},
		{
			method: http.MethodPost, path: "/v1/auth/login", body: `{"login": "alice", "authKey": "a2V5"}`,
			call:     pb.AuthService_Login_FullMethodName,
			request:  &pb.LoginRequest{Login: "alice", AuthKey: []byte("key")},
			response: &pb.LoginResponse{Session: session, WrappedVaultKey: []byte("wrap")},
			want:     `{"session": ` + sessionJSON + `, "wrappedVaultKey": "d3JhcA=="}`,
		},
		{
			method: http.MethodPost, path: "/v1/auth/logout", body: `{}`,
			call:     pb.AuthService_Logout_FullMethodName,
			request:  &pb.LogoutRequest{},
			response: &pb.LogoutResponse{},
			want:     `{}`,
		},
		{
			method: http.MethodGet, path: "/v1/records?sinceRevision=5&pageSize=10",
			call:    pb.VaultService_ListChanges_FullMethodName,
			request: &pb.ListChangesRequest{SinceRevision: 5, PageSize: 10},
			response: &pb.ListChangesResponse{
				Records:      []*pb.Record{{Id: id, Revision: 7, Deleted: true, UpdatedAt: now}},
				NextRevision: 7, HasMore: true,
			},
			want: `{"records": [{"id": "` + id + `", "revision": "7", "deleted": true, "payload": "", "updatedAt": "2026-12-28T12:00:00Z"}],
				"nextRevision": "7", "hasMore": true}`,
		},
		{
			method: http.MethodGet, path: "/v1/records/" + id,
			call:     pb.VaultService_GetRecord_FullMethodName,
			request:  &pb.GetRecordRequest{Id: id},
			response: &pb.GetRecordResponse{Record: &pb.Record{Id: id, Revision: 7, Payload: []byte("data"), UpdatedAt: now}},
			want:     `{"record": {"id": "` + id + `", "revision": "7", "deleted": false, "payload": "ZGF0YQ==", "updatedAt": "2026-12-28T12:00:00Z"}}`,
		},
		{
			method: http.MethodPut, path: "/v1/records/" + id, body: `{"baseRevision": "7", "payload": "ZGF0YQ=="}`,
			call:     pb.VaultService_PutRecord_FullMethodName,
			request:  &pb.PutRecordRequest{Id: id, BaseRevision: 7, Payload: []byte("data")},
			response: &pb.PutRecordResponse{Revision: 8, UpdatedAt: now},
			want:     changedJSON,
		},
		{
			method: http.MethodDelete, path: "/v1/records/" + id + "?baseRevision=7",
			call:     pb.VaultService_DeleteRecord_FullMethodName,
			request:  &pb.DeleteRecordRequest{Id: id, BaseRevision: 7},
			response: &pb.DeleteRecordResponse{Revision: 8, UpdatedAt: now},
			want:     changedJSON,
		},
	}

	for _, tt := range tests {
		t.Run(tt.method+" "+tt.path, func(t *testing.T) {
			server := &recorder{response: tt.response}
			rec := httptest.NewRecorder()
			server.start(t).ServeHTTP(rec, httptest.NewRequest(tt.method, tt.path, strings.NewReader(tt.body)))

			if server.method != tt.call || !proto.Equal(server.request, tt.request) {
				t.Errorf("gRPC call = %s(%v), want %s(%v)", server.method, server.request, tt.call, tt.request)
			}

			var got, want any
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatalf("response is not JSON: %v\n%s", err, rec.Body)
			}

			if err := json.Unmarshal([]byte(tt.want), &want); err != nil {
				t.Fatalf("test expects malformed JSON: %v", err)
			}

			if rec.Code != http.StatusOK || !reflect.DeepEqual(got, want) {
				t.Errorf("response = %d %s, want 200 %s", rec.Code, rec.Body, tt.want)
			}
		})
	}

	// Новый метод должен попасть и в эту таблицу.
	methods := len(pb.AuthService_ServiceDesc.Methods) + len(pb.VaultService_ServiceDesc.Methods)
	if len(tests) != methods {
		t.Errorf("protocol has %d methods, the test covers %d", methods, len(tests))
	}
}
