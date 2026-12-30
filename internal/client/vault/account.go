// Package vault содержит рабочую логику клиента: вход в учётную запись, работу с
// записями и синхронизацию с сервером.
//
// Всё, что попадает на диск или уходит на сервер, пакет сначала шифрует. Ключи и
// расшифрованные данные существуют только в памяти, пока хранилище открыто.
//
// Изменения сохраняются на этом устройстве сразу, а сервер узнаёт о них при
// синхронизации, см. [Vault.Sync]. Поэтому клиент работает и без связи.
package vault

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"unicode/utf8"

	"github.com/Vortex-art-01/GophKeeper/internal/client/localstore"
	"github.com/Vortex-art-01/GophKeeper/internal/client/remote"
	"github.com/Vortex-art-01/GophKeeper/internal/protocol"
	"github.com/Vortex-art-01/GophKeeper/internal/vaultcrypto"
)

// MinPasswordLength — наименьшая длина мастер-пароля в символах.
const MinPasswordLength = 8

// Ошибки входа и выхода.
var (
	// ErrWeakPassword возвращается при регистрации со слишком коротким паролем.
	ErrWeakPassword = fmt.Errorf("мастер-пароль должен быть не короче %d символов", MinPasswordLength)
	// ErrWrongCredentials возвращается, если сервер не принял логин и пароль.
	ErrWrongCredentials = errors.New("неверный логин или мастер-пароль")
	// ErrWrongPassword возвращается, если пароль не подошёл к локальным данным.
	ErrWrongPassword = errors.New("неверный мастер-пароль")
	// ErrAlreadyLoggedIn возвращается, если на устройстве уже есть данные другой
	// учётной записи.
	ErrAlreadyLoggedIn = errors.New("на этом устройстве уже открыта другая учётная запись, сначала выполните gophkeeper logout")
	// ErrUnsynced возвращается при выходе, если он привёл бы к потере изменений.
	ErrUnsynced = errors.New("есть изменения, которые сервер не подтвердил: выполните gophkeeper sync или, если они не нужны, повторите выход с флагом --force")
	// ErrSessionLeft возвращается, если локальные данные удалены, но сервер не
	// подтвердил закрытие сессии.
	ErrSessionLeft = errors.New("локальные данные удалены, но закрыть сессию на сервере не удалось")
)

// Server — методы сервера, которые нужны клиенту. Их реализует [remote.Client].
type Server interface {
	// SetToken задаёт токен сессии для следующих вызовов.
	SetToken(token string)
	// KDFParams возвращает параметры вывода ключей пользователя.
	KDFParams(ctx context.Context, login string) (vaultcrypto.KDFParams, error)
	// Register создаёт учётную запись и возвращает токен сессии.
	Register(ctx context.Context, reg remote.Registration) (string, error)
	// Login открывает сессию.
	Login(ctx context.Context, login string, authKey []byte) (remote.Session, error)
	// Logout закрывает сессию.
	Logout(ctx context.Context) error
	// Changes возвращает изменения после ревизии since.
	Changes(ctx context.Context, since int64) (remote.Page, error)
	// Record возвращает запись.
	Record(ctx context.Context, id string) (remote.Record, error)
	// Put создаёт или изменяет запись.
	Put(ctx context.Context, id string, base int64, payload []byte) (remote.Saved, error)
	// Delete удаляет запись.
	Delete(ctx context.Context, id string, base int64) (remote.Saved, error)
	// Close закрывает соединение.
	Close() error
}

// Dialer подключается к серверу.
type Dialer func(opts remote.Options) (Server, error)

// Status — сведения, которые доступны без мастер-пароля.
type Status struct {
	// Login — логин.
	Login string
	// Server — адрес сервера.
	Server string
	// Insecure — соединение с сервером не шифруется.
	Insecure bool
	// Records — число записей на этом устройстве.
	Records int
	// Pending — число изменений, которые сервер ещё не подтвердил.
	Pending int
}

// Manager открывает и закрывает хранилище пользователя на этом устройстве.
type Manager struct {
	store *localstore.Store
	dial  Dialer
}

// NewManager возвращает Manager, который держит данные в store и подключается к
// серверу функцией dial; nil — [remote.Dial].
func NewManager(store *localstore.Store, dial Dialer) *Manager {
	if dial == nil {
		dial = func(opts remote.Options) (Server, error) {
			client, err := remote.Dial(opts)
			if err != nil {
				return nil, err
			}

			return client, nil
		}
	}

	return &Manager{store: store, dial: dial}
}

// Register создаёт учётную запись на сервере и открывает пустое хранилище.
func (m *Manager) Register(ctx context.Context, server remote.Options, login string, password []byte) (*Vault, error) {
	login, err := protocol.NormalizeLogin(login)
	if err != nil {
		return nil, err
	}

	if utf8.RuneCount(password) < MinPasswordLength {
		return nil, ErrWeakPassword
	}

	switch _, err := m.account(); {
	case err == nil:
		return nil, ErrAlreadyLoggedIn
	case !errors.Is(err, localstore.ErrNoAccount):
		return nil, err
	}

	conn, err := m.dial(server)
	if err != nil {
		return nil, err
	}

	account := newAccount(server, login, vaultcrypto.NewKDFParams())

	vault, err := m.register(ctx, conn, account, password)
	if err != nil {
		return nil, errors.Join(err, conn.Close())
	}

	return vault, nil
}

// register создаёт ключи, регистрирует учётную запись и сохраняет её локально.
func (m *Manager) register(ctx context.Context, conn Server, account localstore.Account, password []byte) (*Vault, error) {
	master, err := vaultcrypto.DeriveMasterKey(password, account.KDF)
	if err != nil {
		return nil, err
	}
	defer master.Wipe()

	key := vaultcrypto.NewVaultKey()

	if account.WrappedKey, err = master.WrapVaultKey(key); err != nil {
		return nil, err
	}

	account.Token, err = conn.Register(ctx, remote.Registration{
		Login:      account.Login,
		AuthKey:    master.AuthKey(),
		KDF:        account.KDF,
		WrappedKey: account.WrappedKey,
	})
	if err != nil {
		return nil, err
	}

	return m.enter(conn, account, master, key)
}

// Login входит в учётную запись и открывает хранилище. Записи появятся в нём после
// первой синхронизации.
//
// Если вход в эту же учётную запись уже выполнен, меняются только сведения о
// сервере и сессия, а локальные данные остаются на месте.
func (m *Manager) Login(ctx context.Context, server remote.Options, login string, password []byte) (*Vault, error) {
	login, err := protocol.NormalizeLogin(login)
	if err != nil {
		return nil, err
	}

	switch current, err := m.account(); {
	case err == nil && current.Login != login:
		return nil, ErrAlreadyLoggedIn
	case err != nil && !errors.Is(err, localstore.ErrNoAccount):
		return nil, err
	}

	conn, err := m.dial(server)
	if err != nil {
		return nil, err
	}

	vault, err := m.login(ctx, conn, server, login, password)
	if errors.Is(err, remote.ErrUnauthenticated) {
		err = ErrWrongCredentials
	}

	if err != nil {
		return nil, errors.Join(err, conn.Close())
	}

	return vault, nil
}

// login выводит ключи с параметрами, которые хранит сервер, и открывает сессию.
func (m *Manager) login(ctx context.Context, conn Server, server remote.Options, login string, password []byte) (*Vault, error) {
	params, err := conn.KDFParams(ctx, login)
	if err != nil {
		return nil, err
	}

	master, err := vaultcrypto.DeriveMasterKey(password, params)
	if err != nil {
		return nil, err
	}
	defer master.Wipe()

	session, err := conn.Login(ctx, login, master.AuthKey())
	if err != nil {
		return nil, err
	}

	key, err := master.UnwrapVaultKey(session.WrappedKey)
	if err != nil {
		return nil, err
	}

	account := newAccount(server, login, params)
	account.WrappedKey = session.WrappedKey
	account.Token = session.Token

	return m.enter(conn, account, master, key)
}

// Unlock открывает хранилище, вход в которое уже выполнен на этом устройстве. К
// серверу не обращается.
func (m *Manager) Unlock(password []byte) (*Vault, error) {
	account, err := m.account()
	if err != nil {
		return nil, err
	}

	master, err := vaultcrypto.DeriveMasterKey(password, account.KDF)
	if err != nil {
		return nil, err
	}
	defer master.Wipe()

	key, err := master.UnwrapVaultKey(account.WrappedKey)
	if errors.Is(err, vaultcrypto.ErrDecrypt) {
		return nil, ErrWrongPassword
	}

	if err != nil {
		return nil, err
	}

	conn, err := m.dial(options(account))
	if err != nil {
		return nil, err
	}

	return newVault(m.store, conn, account, master, key), nil
}

// Logout закрывает сессию и удаляет данные с этого устройства. Мастер-пароль для
// этого не нужен. Если сервер подтвердил не все изменения, а force не задан,
// возвращает [ErrUnsynced].
func (m *Manager) Logout(ctx context.Context, force bool) error {
	var account localstore.Account

	err := m.store.Remove(func(tx *localstore.Tx) error {
		status, err := readStatus(tx)
		if err != nil {
			return err
		}

		if status.Pending > 0 && !force {
			return ErrUnsynced
		}

		account, err = tx.Account()

		return err
	})
	if err != nil {
		return err
	}

	if err := m.closeSession(ctx, account); err != nil {
		return fmt.Errorf("%w: %w", ErrSessionLeft, err)
	}

	return nil
}

// Status возвращает сведения об учётной записи на этом устройстве.
func (m *Manager) Status() (Status, error) {
	var status Status

	err := m.store.View(func(tx *localstore.Tx) (err error) {
		status, err = readStatus(tx)

		return err
	})

	return status, err
}

// readStatus собирает сведения об учётной записи по локальным данным.
func readStatus(tx *localstore.Tx) (Status, error) {
	account, err := tx.Account()
	if err != nil {
		return Status{}, err
	}

	status := Status{Login: account.Login, Server: account.Server, Insecure: account.Insecure}

	for rec, err := range tx.Records() {
		if err != nil {
			return Status{}, err
		}

		if !rec.Deleted {
			status.Records++
		}

		if rec.Dirty {
			status.Pending++
		}
	}

	return status, nil
}

// account возвращает учётную запись, вход в которую выполнен на устройстве.
func (m *Manager) account() (localstore.Account, error) {
	var account localstore.Account

	err := m.store.View(func(tx *localstore.Tx) (err error) {
		account, err = tx.Account()

		return err
	})

	return account, err
}

// enter запоминает учётную запись на устройстве и открывает хранилище.
func (m *Manager) enter(conn Server, account localstore.Account, master *vaultcrypto.MasterKey, key *vaultcrypto.VaultKey) (*Vault, error) {
	err := m.store.Update(func(tx *localstore.Tx) error {
		current, err := tx.Account()

		switch {
		case errors.Is(err, localstore.ErrNoAccount):
		case err != nil:
			return err
		case !bytes.Equal(current.WrappedKey, account.WrappedKey):
			return ErrAlreadyLoggedIn
		}

		return tx.SetAccount(account)
	})
	if err != nil {
		return nil, err
	}

	conn.SetToken(account.Token)

	return newVault(m.store, conn, account, master, key), nil
}

// closeSession закрывает сессию на сервере. Если она уже закончилась, это не
// ошибка.
func (m *Manager) closeSession(ctx context.Context, account localstore.Account) error {
	conn, err := m.dial(options(account))
	if err != nil {
		return err
	}
	defer conn.Close()

	conn.SetToken(account.Token)

	if err := conn.Logout(ctx); err != nil && !errors.Is(err, remote.ErrUnauthenticated) {
		return err
	}

	return nil
}

// newAccount возвращает учётную запись без ключа и токена: их ещё предстоит
// получить.
func newAccount(server remote.Options, login string, params vaultcrypto.KDFParams) localstore.Account {
	return localstore.Account{
		Login:    login,
		Server:   server.Address,
		CACert:   server.CACert,
		Insecure: server.Insecure,
		KDF:      params,
	}
}

// options возвращает сведения о сервере, сохранённые в учётной записи.
func options(account localstore.Account) remote.Options {
	return remote.Options{Address: account.Server, CACert: account.CACert, Insecure: account.Insecure}
}
