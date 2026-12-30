package grpcapi_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	pb "github.com/Vortex-art-01/GophKeeper/internal/proto/gophkeeper/v1"
	"github.com/Vortex-art-01/GophKeeper/internal/protocol"
	"github.com/Vortex-art-01/GophKeeper/internal/server/auth"
	"github.com/Vortex-art-01/GophKeeper/internal/server/grpcapi"
	"github.com/Vortex-art-01/GophKeeper/internal/server/storage"
	"github.com/Vortex-art-01/GophKeeper/internal/server/vault"
	"github.com/Vortex-art-01/GophKeeper/internal/vaultcrypto"
)

const recordID = "22222222-2222-4222-8222-222222222222"

// realServices собирает настоящие сервисы поверх базы во временном каталоге.
func realServices(t *testing.T) grpcapi.Services {
	t.Helper()

	store, err := storage.Open(t.Context(), "sqlite:"+filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("failed to open storage: %v", err)
	}

	t.Cleanup(func() { store.Close() })

	authService, err := auth.New(store, auth.Config{SessionTTL: time.Hour, Pepper: []byte("pepper"), HashCost: bcrypt.MinCost})
	if err != nil {
		t.Fatalf("failed to create auth service: %v", err)
	}

	return grpcapi.Services{
		Auth:  authService,
		Vault: vault.New(store, nil),
		Ping:  store.Ping,
		Log:   slog.New(slog.DiscardHandler),
	}
}

// connect запускает сервер в памяти и возвращает соединение с ним.
func connect(t *testing.T, services grpcapi.Services) *grpc.ClientConn {
	t.Helper()

	listener := bufconn.Listen(1 << 20)
	server := grpcapi.NewServer(services)

	go func() {
		if err := server.Serve(listener); err != nil {
			t.Errorf("Serve() returned error: %v", err)
		}
	}()
	t.Cleanup(server.Stop)

	conn, err := grpc.NewClient("passthrough:///test",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return listener.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(protocol.MaxMessageSize)))
	if err != nil {
		t.Fatalf("failed to connect: %v", err)
	}

	t.Cleanup(func() { conn.Close() })

	return conn
}

func withToken(ctx context.Context, token string) context.Context {
	return metadata.AppendToOutgoingContext(ctx, protocol.AuthorizationKey, protocol.FormatBearer(token))
}

func registerRequest(login string) *pb.RegisterRequest {
	return &pb.RegisterRequest{
		Login:           login,
		AuthKey:         bytes.Repeat([]byte{1}, 32),
		Kdf:             protocol.KDFToProto(vaultcrypto.NewKDFParams()),
		WrappedVaultKey: []byte("wrapped key"),
	}
}

// register регистрирует пользователя и возвращает контекст с его токеном.
func register(t *testing.T, conn *grpc.ClientConn, login string) context.Context {
	t.Helper()

	resp, err := pb.NewAuthServiceClient(conn).Register(t.Context(), registerRequest(login))
	if err != nil {
		t.Fatalf("Register(%q) returned error: %v", login, err)
	}

	return withToken(t.Context(), resp.GetSession().GetToken())
}

func wantCode(t *testing.T, err error, want codes.Code) {
	t.Helper()

	if got := status.Code(err); got != want {
		t.Errorf("code = %s (%v), want %s", got, err, want)
	}
}

func TestAuthScenario(t *testing.T) {
	conn := connect(t, realServices(t))
	client := pb.NewAuthServiceClient(conn)
	req := registerRequest("alice")

	registered, err := client.Register(t.Context(), req)
	if err != nil {
		t.Fatalf("Register() returned error: %v", err)
	}

	if registered.GetSession().GetExpiresAt().AsTime().Before(time.Now()) {
		t.Error("the session is already expired")
	}

	params, err := client.GetKDFParams(t.Context(), &pb.GetKDFParamsRequest{Login: "alice"})
	if err != nil {
		t.Fatalf("GetKDFParams() returned error: %v", err)
	}

	if !bytes.Equal(params.GetKdf().GetSalt(), req.GetKdf().GetSalt()) {
		t.Error("the server returned another salt")
	}

	loggedIn, err := client.Login(t.Context(), &pb.LoginRequest{Login: "alice", AuthKey: req.GetAuthKey()})
	if err != nil {
		t.Fatalf("Login() returned error: %v", err)
	}

	if string(loggedIn.GetWrappedVaultKey()) != "wrapped key" {
		t.Errorf("Login() returned the wrapped key %q", loggedIn.GetWrappedVaultKey())
	}

	ctx := withToken(t.Context(), loggedIn.GetSession().GetToken())
	if _, err := client.Logout(ctx, &pb.LogoutRequest{}); err != nil {
		t.Fatalf("Logout() returned error: %v", err)
	}

	_, err = client.Logout(ctx, &pb.LogoutRequest{})
	wantCode(t, err, codes.Unauthenticated)
}

func TestAuthErrors(t *testing.T) {
	conn := connect(t, realServices(t))
	client := pb.NewAuthServiceClient(conn)
	register(t, conn, "alice")

	t.Run("логин занят", func(t *testing.T) {
		_, err := client.Register(t.Context(), registerRequest("alice"))
		wantCode(t, err, codes.AlreadyExists)
	})

	t.Run("нет параметров вывода ключей", func(t *testing.T) {
		req := registerRequest("bob")
		req.Kdf = nil

		_, err := client.Register(t.Context(), req)
		wantCode(t, err, codes.InvalidArgument)
	})

	t.Run("пустой логин", func(t *testing.T) {
		_, err := client.GetKDFParams(t.Context(), &pb.GetKDFParamsRequest{})
		wantCode(t, err, codes.InvalidArgument)
	})

	t.Run("неверный ключ и перебор", func(t *testing.T) {
		req := &pb.LoginRequest{Login: "alice", AuthKey: bytes.Repeat([]byte{9}, 32)}

		for range 10 {
			_, err := client.Login(t.Context(), req)
			wantCode(t, err, codes.Unauthenticated)
		}

		_, err := client.Login(t.Context(), req)
		wantCode(t, err, codes.ResourceExhausted)
	})
}

func TestVaultScenario(t *testing.T) {
	conn := connect(t, realServices(t))
	client := pb.NewVaultServiceClient(conn)
	ctx := register(t, conn, "alice")

	created, err := client.PutRecord(ctx, &pb.PutRecordRequest{Id: recordID, Payload: []byte("v1")})
	if err != nil {
		t.Fatalf("PutRecord() returned error: %v", err)
	}

	if created.GetRevision() != 1 || created.GetUpdatedAt() == nil {
		t.Errorf("PutRecord() = %v, want revision 1 and the time", created)
	}

	got, err := client.GetRecord(ctx, &pb.GetRecordRequest{Id: recordID})
	if err != nil {
		t.Fatalf("GetRecord() returned error: %v", err)
	}

	if rec := got.GetRecord(); rec.GetId() != recordID || rec.GetRevision() != 1 || string(rec.GetPayload()) != "v1" {
		t.Errorf("GetRecord() = %v", rec)
	}

	// Второй клиент работает с устаревшей ревизией.
	_, err = client.PutRecord(ctx, &pb.PutRecordRequest{Id: recordID, Payload: []byte("other")})
	wantCode(t, err, codes.Aborted)

	if _, err := client.DeleteRecord(ctx, &pb.DeleteRecordRequest{Id: recordID, BaseRevision: 1}); err != nil {
		t.Fatalf("DeleteRecord() returned error: %v", err)
	}

	changes, err := client.ListChanges(ctx, &pb.ListChangesRequest{SinceRevision: 1})
	if err != nil {
		t.Fatalf("ListChanges() returned error: %v", err)
	}

	if len(changes.GetRecords()) != 1 || !changes.GetRecords()[0].GetDeleted() || changes.GetNextRevision() != 2 || changes.GetHasMore() {
		t.Errorf("ListChanges() = %v, want one deletion", changes)
	}
}

func TestVaultErrors(t *testing.T) {
	conn := connect(t, realServices(t))
	client := pb.NewVaultServiceClient(conn)
	ctx := register(t, conn, "alice")

	_, err := client.GetRecord(ctx, &pb.GetRecordRequest{Id: recordID})
	wantCode(t, err, codes.NotFound)

	_, err = client.DeleteRecord(ctx, &pb.DeleteRecordRequest{Id: recordID, BaseRevision: 1})
	wantCode(t, err, codes.NotFound)

	_, err = client.PutRecord(ctx, &pb.PutRecordRequest{Id: "not a uuid", Payload: []byte("x")})
	wantCode(t, err, codes.InvalidArgument)

	_, err = client.ListChanges(ctx, &pb.ListChangesRequest{SinceRevision: -1})
	wantCode(t, err, codes.InvalidArgument)
}

// Пользователь не должен дотянуться до чужой записи, даже зная её идентификатор.
func TestUsersAreIsolated(t *testing.T) {
	conn := connect(t, realServices(t))
	client := pb.NewVaultServiceClient(conn)
	alice, bob := register(t, conn, "alice"), register(t, conn, "bob")

	if _, err := client.PutRecord(alice, &pb.PutRecordRequest{Id: recordID, Payload: []byte("alice")}); err != nil {
		t.Fatalf("PutRecord() returned error: %v", err)
	}

	_, err := client.GetRecord(bob, &pb.GetRecordRequest{Id: recordID})
	wantCode(t, err, codes.NotFound)

	_, err = client.DeleteRecord(bob, &pb.DeleteRecordRequest{Id: recordID, BaseRevision: 1})
	wantCode(t, err, codes.NotFound)

	changes, err := client.ListChanges(bob, &pb.ListChangesRequest{})
	if err != nil || len(changes.GetRecords()) != 0 {
		t.Errorf("ListChanges() = %v, %v, want nothing", changes, err)
	}
}

// Токен требуют все методы, кроме явно открытых. Список методов берётся из
// описания сервисов, поэтому новый метод попадёт в тест сам.
func TestMethodsRequireToken(t *testing.T) {
	public := map[string]bool{"GetKDFParams": true, "Register": true, "Login": true}

	conn := connect(t, realServices(t))

	for _, service := range []grpc.ServiceDesc{pb.AuthService_ServiceDesc, pb.VaultService_ServiceDesc} {
		for _, method := range service.Methods {
			if public[method.MethodName] {
				continue
			}

			name := "/" + service.ServiceName + "/" + method.MethodName

			for _, authorization := range []string{"", "Bearer", "Basic YWxpY2U6cGFzcw==", "Bearer unknown"} {
				ctx := t.Context()
				if authorization != "" {
					ctx = metadata.AppendToOutgoingContext(ctx, protocol.AuthorizationKey, authorization)
				}

				// Содержимое запроса не важно: до метода он дойти не должен.
				err := conn.Invoke(ctx, name, &pb.LogoutRequest{}, &pb.LogoutResponse{})
				if status.Code(err) != codes.Unauthenticated {
					t.Errorf("%s with authorization %q: error = %v, want Unauthenticated", name, authorization, err)
				}
			}
		}
	}
}

func TestLargePayload(t *testing.T) {
	conn := connect(t, realServices(t))
	client := pb.NewVaultServiceClient(conn)
	ctx := register(t, conn, "alice")

	payload := bytes.Repeat([]byte{7}, protocol.MaxPayloadSize)
	if _, err := client.PutRecord(ctx, &pb.PutRecordRequest{Id: recordID, Payload: payload}); err != nil {
		t.Fatalf("the largest allowed payload was rejected: %v", err)
	}

	changes, err := client.ListChanges(ctx, &pb.ListChangesRequest{})
	if err != nil {
		t.Fatalf("ListChanges() returned error: %v", err)
	}

	if len(changes.GetRecords()) != 1 || !bytes.Equal(changes.GetRecords()[0].GetPayload(), payload) {
		t.Error("the payload was changed on the way")
	}

	_, err = client.PutRecord(ctx, &pb.PutRecordRequest{Id: recordID, BaseRevision: 1, Payload: append(payload, 0)})
	wantCode(t, err, codes.InvalidArgument)
}

func TestHealth(t *testing.T) {
	services := realServices(t)

	check := func(ping func(context.Context) error) healthpb.HealthCheckResponse_ServingStatus {
		services.Ping = ping

		resp, err := healthpb.NewHealthClient(connect(t, services)).Check(t.Context(), &healthpb.HealthCheckRequest{})
		if err != nil {
			t.Fatalf("Check() returned error: %v", err)
		}

		return resp.GetStatus()
	}

	if got := check(services.Ping); got != healthpb.HealthCheckResponse_SERVING {
		t.Errorf("status = %s, want SERVING", got)
	}

	if got := check(func(context.Context) error { return errors.New("database is down") }); got != healthpb.HealthCheckResponse_NOT_SERVING {
		t.Errorf("status without a database = %s, want NOT_SERVING", got)
	}
}

// faultyVault ведёт себя так, как настоящий сервис не должен.
type faultyVault struct {
	grpcapi.VaultService

	get func(ctx context.Context) (storage.Record, error)
}

func (v faultyVault) Get(ctx context.Context, _, _ string) (storage.Record, error) {
	return v.get(ctx)
}

func TestUnexpectedErrors(t *testing.T) {
	fail := func(context.Context) (storage.Record, error) { return storage.Record{}, errors.New("secret detail") }

	tests := []struct {
		name string
		get  func(context.Context) (storage.Record, error)
		ping error
		want codes.Code
	}{
		{name: "ошибка", get: fail, want: codes.Internal},
		{
			name: "паника",
			get:  func(context.Context) (storage.Record, error) { panic("secret detail") },
			want: codes.Internal,
		},
		{name: "хранилище не отвечает", get: fail, ping: errors.New("no connection"), want: codes.Unavailable},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var log bytes.Buffer

			services := realServices(t)
			services.Vault = faultyVault{get: tt.get}
			services.Ping = func(context.Context) error { return tt.ping }
			services.Log = slog.New(slog.NewTextHandler(&log, nil))

			conn := connect(t, services)
			_, err := pb.NewVaultServiceClient(conn).GetRecord(register(t, conn, "alice"), &pb.GetRecordRequest{Id: recordID})
			wantCode(t, err, tt.want)

			// Подробности нужны администратору, а клиенту о них знать незачем.
			if strings.Contains(err.Error(), "secret detail") {
				t.Errorf("the client sees the reason of the failure: %v", err)
			}

			if !strings.Contains(log.String(), "secret detail") {
				t.Errorf("the reason of the failure is not logged: %s", log.String())
			}
		})
	}
}

func TestCanceledRequest(t *testing.T) {
	services := realServices(t)
	started := make(chan struct{})
	services.Vault = faultyVault{get: func(ctx context.Context) (storage.Record, error) {
		close(started)
		<-ctx.Done()

		return storage.Record{}, ctx.Err()
	}}

	conn := connect(t, services)
	ctx, cancel := context.WithCancel(register(t, conn, "alice"))

	go func() {
		<-started
		cancel()
	}()

	_, err := pb.NewVaultServiceClient(conn).GetRecord(ctx, &pb.GetRecordRequest{Id: recordID})
	wantCode(t, err, codes.Canceled)
}

// В журнал попадает имя метода и код, но не содержимое запросов.
func TestLogHasNoSecrets(t *testing.T) {
	var log bytes.Buffer

	services := realServices(t)
	services.Log = slog.New(slog.NewTextHandler(&log, nil))

	conn := connect(t, services)
	resp, err := pb.NewAuthServiceClient(conn).Register(t.Context(), registerRequest("alice"))
	if err != nil {
		t.Fatalf("Register() returned error: %v", err)
	}

	if _, err := pb.NewVaultServiceClient(conn).GetRecord(
		withToken(t.Context(), resp.GetSession().GetToken()), &pb.GetRecordRequest{Id: recordID}); err == nil {
		t.Fatal("GetRecord() found a record that does not exist")
	}

	got := log.String()
	for _, want := range []string{"/gophkeeper.v1.AuthService/Register", "code=OK", "code=NotFound"} {
		if !strings.Contains(got, want) {
			t.Errorf("the log does not contain %q: %s", want, got)
		}
	}

	for _, secret := range []string{"alice", "wrapped key", resp.GetSession().GetToken()} {
		if strings.Contains(got, secret) {
			t.Errorf("the log contains %q: %s", secret, got)
		}
	}
}
