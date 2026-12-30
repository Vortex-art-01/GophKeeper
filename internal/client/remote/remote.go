// Package remote вызывает сервер GophKeeper по gRPC. Он прячет от остального
// клиента сообщения протокола и коды ответа: снаружи видны обычные типы и ошибки,
// по которым понятно, что делать дальше.
package remote

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/backoff"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	pb "github.com/Vortex-art-01/GophKeeper/internal/proto/gophkeeper/v1"
	"github.com/Vortex-art-01/GophKeeper/internal/protocol"
	"github.com/Vortex-art-01/GophKeeper/internal/vaultcrypto"
)

const (
	// defaultPort — порт сервера, если пользователь его не указал.
	defaultPort = "3200"

	// connectTimeout — сколько ждать соединения с сервером. Дольше ждать нет
	// смысла: клиент умеет работать и без связи.
	connectTimeout = 5 * time.Second

	// callTimeout — предел одного вызова. Его должно хватить, чтобы передать
	// самую большую запись по медленной сети.
	callTimeout = 2 * time.Minute
)

// Ошибки, которые различает клиент.
var (
	// ErrUnavailable возвращается, если с сервером нет связи.
	ErrUnavailable = errors.New("сервер недоступен")
	// ErrUnauthenticated возвращается, если сервер не узнал пользователя: логин
	// или пароль неверны либо сессия закончилась.
	ErrUnauthenticated = errors.New("сервер не принял учётные данные")
	// ErrTooManyAttempts возвращается, если в учётную запись слишком часто
	// пытаются войти.
	ErrTooManyAttempts = errors.New("слишком много попыток входа, повторите через минуту")
	// ErrLoginTaken возвращается при регистрации с занятым логином.
	ErrLoginTaken = errors.New("логин уже занят")
	// ErrConflict возвращается, если запись на сервере изменилась после ревизии,
	// которую видел клиент.
	ErrConflict = errors.New("запись изменена на другом устройстве")
	// ErrNotFound возвращается, если записи на сервере нет.
	ErrNotFound = errors.New("записи нет на сервере")
	// ErrRejected возвращается, если сервер отклонил запрос по другой причине.
	ErrRejected = errors.New("сервер отклонил запрос")
	// ErrInvalidCACert возвращается, если в файле нет сертификата.
	ErrInvalidCACert = errors.New("файл не содержит сертификата в формате PEM")
)

// Options — сведения о сервере, к которому подключается клиент.
type Options struct {
	// Address — адрес вида host или host:port.
	Address string
	// CACert — сертификат в формате PEM, которому доверяет клиент. Пустой —
	// доверять сертификатам системы.
	CACert []byte
	// Insecure — не шифровать соединение.
	Insecure bool
}

// Registration — данные новой учётной записи.
type Registration struct {
	// Login — логин.
	Login string
	// AuthKey — ключ аутентификации.
	AuthKey []byte
	// KDF — параметры, с которыми он выведен.
	KDF vaultcrypto.KDFParams
	// WrappedKey — зашифрованный ключ хранилища.
	WrappedKey []byte
}

// Session — результат входа.
type Session struct {
	// Token — токен сессии.
	Token string
	// WrappedKey — зашифрованный ключ хранилища.
	WrappedKey []byte
}

// Record — запись, какой её хранит сервер.
type Record struct {
	// ID — идентификатор записи.
	ID string
	// Revision — ревизия последнего изменения.
	Revision int64
	// Deleted — запись удалена.
	Deleted bool
	// Payload — зашифрованное содержимое.
	Payload []byte
	// UpdatedAt — время последнего изменения по часам сервера.
	UpdatedAt time.Time
}

// Page — часть изменений.
type Page struct {
	// Records — изменённые записи по возрастанию ревизий.
	Records []Record
	// NextRevision — ревизия, после которой нужно читать дальше.
	NextRevision int64
	// HasMore — есть ли ещё изменения.
	HasMore bool
}

// Saved — подтверждение изменения.
type Saved struct {
	// Revision — ревизия, которую получила запись.
	Revision int64
	// UpdatedAt — время изменения по часам сервера.
	UpdatedAt time.Time
}

// Client — соединение с сервером. Готово к одновременному использованию из
// нескольких горутин.
type Client struct {
	conn  *grpc.ClientConn
	auth  pb.AuthServiceClient
	vault pb.VaultServiceClient
	token atomic.Pointer[string]
}

// NormalizeAddress проверяет адрес сервера и дополняет его портом по умолчанию.
func NormalizeAddress(address string) (string, error) {
	if address == "" {
		return "", errors.New("не указан адрес сервера")
	}

	host, port, err := net.SplitHostPort(address)
	if err != nil {
		host, port = strings.Trim(address, "[]"), defaultPort
	}

	if _, err := strconv.ParseUint(port, 10, 16); err != nil || host == "" || strings.Contains(host, "/") {
		return "", fmt.Errorf("некорректный адрес сервера %q, нужен вид имя:порт", address)
	}

	return net.JoinHostPort(host, port), nil
}

// Dial готовит соединение с сервером. Само соединение устанавливается при первом
// вызове, поэтому недоступный сервер здесь ошибкой не считается.
func Dial(opts Options) (*Client, error) {
	address, err := NormalizeAddress(opts.Address)
	if err != nil {
		return nil, err
	}

	creds, err := opts.credentials()
	if err != nil {
		return nil, err
	}

	c := &Client{}

	c.conn, err = grpc.NewClient(address,
		grpc.WithTransportCredentials(creds),
		grpc.WithConnectParams(grpc.ConnectParams{Backoff: backoff.DefaultConfig, MinConnectTimeout: connectTimeout}),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(protocol.MaxMessageSize)),
		grpc.WithUnaryInterceptor(c.intercept),
	)
	if err != nil {
		return nil, fmt.Errorf("некорректный адрес сервера %q: %w", opts.Address, err)
	}

	c.auth = pb.NewAuthServiceClient(c.conn)
	c.vault = pb.NewVaultServiceClient(c.conn)

	return c, nil
}

// Close закрывает соединение.
func (c *Client) Close() error {
	return c.conn.Close()
}

// SetToken задаёт токен, которым подписываются следующие вызовы.
func (c *Client) SetToken(token string) {
	c.token.Store(&token)
}

// KDFParams запрашивает параметры, с которыми нужно вывести ключи перед входом.
func (c *Client) KDFParams(ctx context.Context, login string) (vaultcrypto.KDFParams, error) {
	resp, err := c.auth.GetKDFParams(ctx, &pb.GetKDFParamsRequest{Login: login})
	if err != nil {
		return vaultcrypto.KDFParams{}, err
	}

	return protocol.KDFFromProto(resp.GetKdf())
}

// Register создаёт учётную запись и возвращает токен первой сессии.
func (c *Client) Register(ctx context.Context, reg Registration) (string, error) {
	resp, err := c.auth.Register(ctx, &pb.RegisterRequest{
		Login:           reg.Login,
		AuthKey:         reg.AuthKey,
		Kdf:             protocol.KDFToProto(reg.KDF),
		WrappedVaultKey: reg.WrappedKey,
	})
	if err != nil {
		return "", err
	}

	return resp.GetSession().GetToken(), nil
}

// Login открывает сессию.
func (c *Client) Login(ctx context.Context, login string, authKey []byte) (Session, error) {
	resp, err := c.auth.Login(ctx, &pb.LoginRequest{Login: login, AuthKey: authKey})
	if err != nil {
		return Session{}, err
	}

	return Session{Token: resp.GetSession().GetToken(), WrappedKey: resp.GetWrappedVaultKey()}, nil
}

// Logout закрывает текущую сессию.
func (c *Client) Logout(ctx context.Context) error {
	_, err := c.auth.Logout(ctx, &pb.LogoutRequest{})

	return err
}

// Changes возвращает изменения после ревизии since.
func (c *Client) Changes(ctx context.Context, since int64) (Page, error) {
	resp, err := c.vault.ListChanges(ctx, &pb.ListChangesRequest{SinceRevision: since})
	if err != nil {
		return Page{}, err
	}

	page := Page{NextRevision: resp.GetNextRevision(), HasMore: resp.GetHasMore()}
	for _, rec := range resp.GetRecords() {
		page.Records = append(page.Records, recordFromProto(rec))
	}

	return page, nil
}

// Record возвращает запись по идентификатору, в том числе удалённую.
func (c *Client) Record(ctx context.Context, id string) (Record, error) {
	resp, err := c.vault.GetRecord(ctx, &pb.GetRecordRequest{Id: id})
	if err != nil {
		return Record{}, err
	}

	return recordFromProto(resp.GetRecord()), nil
}

// Put создаёт или изменяет запись. Параметр base — ревизия, на основе которой
// сделано изменение, 0 — для новой записи.
func (c *Client) Put(ctx context.Context, id string, base int64, payload []byte) (Saved, error) {
	resp, err := c.vault.PutRecord(ctx, &pb.PutRecordRequest{Id: id, BaseRevision: base, Payload: payload})
	if err != nil {
		return Saved{}, err
	}

	return Saved{Revision: resp.GetRevision(), UpdatedAt: resp.GetUpdatedAt().AsTime()}, nil
}

// Delete удаляет запись. Параметр base имеет тот же смысл, что и в [Client.Put].
func (c *Client) Delete(ctx context.Context, id string, base int64) (Saved, error) {
	resp, err := c.vault.DeleteRecord(ctx, &pb.DeleteRecordRequest{Id: id, BaseRevision: base})
	if err != nil {
		return Saved{}, err
	}

	return Saved{Revision: resp.GetRevision(), UpdatedAt: resp.GetUpdatedAt().AsTime()}, nil
}

// credentials возвращает настройки шифрования соединения.
func (o Options) credentials() (credentials.TransportCredentials, error) {
	if o.Insecure {
		return insecure.NewCredentials(), nil
	}

	config := &tls.Config{MinVersion: tls.VersionTLS13}

	if len(o.CACert) > 0 {
		config.RootCAs = x509.NewCertPool()
		if !config.RootCAs.AppendCertsFromPEM(o.CACert) {
			return nil, ErrInvalidCACert
		}
	}

	return credentials.NewTLS(config), nil
}

// intercept ограничивает время вызова, подписывает его токеном и переводит коды
// gRPC в ошибки пакета.
func (c *Client) intercept(
	ctx context.Context, method string, req, reply any, conn *grpc.ClientConn, invoke grpc.UnaryInvoker, opts ...grpc.CallOption,
) error {
	callCtx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()

	if token := c.token.Load(); token != nil && *token != "" {
		callCtx = metadata.AppendToOutgoingContext(callCtx, protocol.AuthorizationKey, protocol.FormatBearer(*token))
	}

	err := invoke(callCtx, method, req, reply, conn, opts...)
	if err == nil {
		return nil
	}

	// Вызов отменил сам клиент: это не ошибка сервера.
	if ctx.Err() != nil {
		return ctx.Err()
	}

	return convertError(method, err)
}

// convertError переводит код gRPC в ошибку пакета. Пояснение сервера сохраняется:
// по нему видно, например, что не так с сертификатом.
func convertError(method string, err error) error {
	st := status.Convert(err)

	switch st.Code() {
	case codes.Unavailable, codes.DeadlineExceeded:
		return fmt.Errorf("%w: %s", ErrUnavailable, st.Message())
	case codes.Unauthenticated:
		return ErrUnauthenticated
	case codes.AlreadyExists:
		return ErrLoginTaken
	case codes.Aborted:
		return ErrConflict
	case codes.NotFound:
		return ErrNotFound
	case codes.ResourceExhausted:
		// Тем же кодом gRPC отвечает на слишком большое сообщение.
		if method == pb.AuthService_Login_FullMethodName {
			return ErrTooManyAttempts
		}
	}

	return fmt.Errorf("%w: %s", ErrRejected, st.Message())
}

// recordFromProto переводит сообщение протокола в запись.
func recordFromProto(rec *pb.Record) Record {
	return Record{
		ID:        rec.GetId(),
		Revision:  rec.GetRevision(),
		Deleted:   rec.GetDeleted(),
		Payload:   rec.GetPayload(),
		UpdatedAt: rec.GetUpdatedAt().AsTime(),
	}
}
