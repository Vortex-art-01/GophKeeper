package vault

import (
	"bytes"
	"errors"
	"fmt"
	"iter"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"golang.org/x/text/unicode/norm"

	"github.com/Vortex-art-01/GophKeeper/internal/client/localstore"
	"github.com/Vortex-art-01/GophKeeper/internal/protocol"
	"github.com/Vortex-art-01/GophKeeper/internal/secret"
	"github.com/Vortex-art-01/GophKeeper/internal/vaultcrypto"
)

const (
	// shortIDLength — сколько первых символов идентификатора видит пользователь.
	shortIDLength = 8

	// minPrefixLength — с какой длины начало идентификатора годится для поиска.
	minPrefixLength = 4
)

// Ошибки работы с записями.
var (
	// ErrNotFound возвращается, если записи нет.
	ErrNotFound = localstore.ErrNotFound
	// ErrAmbiguous возвращается, если под описание подходит несколько записей.
	ErrAmbiguous = errors.New("подходит несколько записей, укажите идентификатор")
	// ErrClosed возвращается, если хранилище уже закрыто.
	ErrClosed = errors.New("хранилище закрыто")
)

// Item — сведения о записи для списка. Секретных значений среди них нет.
type Item struct {
	// ID — идентификатор записи.
	ID string
	// Kind — тип данных.
	Kind secret.Kind
	// Name — название.
	Name string
	// Hint — краткое описание содержимого.
	Hint string
	// Metadata — метаинформация.
	Metadata string
	// UpdatedAt — время последнего изменения.
	UpdatedAt time.Time
	// Pending — сервер ещё не подтвердил изменения записи.
	Pending bool
	// Err — почему запись не удалось прочитать. В этом случае заполнены только
	// ID, UpdatedAt и Pending.
	Err error
}

// ShortID возвращает начало идентификатора. Его достаточно, чтобы найти запись.
func (i Item) ShortID() string {
	return shortID(i.ID)
}

// Matches сообщает, есть ли строка query в названии, описании или
// метаинформации. Регистр букв не учитывается. Пустой строке соответствует любая
// запись.
func (i Item) Matches(query string) bool {
	query = strings.ToLower(normalizeName(query))

	return slices.ContainsFunc([]string{i.Name, i.Hint, i.Metadata}, func(text string) bool {
		return strings.Contains(strings.ToLower(text), query)
	})
}

// Record — запись целиком, вместе с секретными значениями.
type Record struct {
	// ID — идентификатор записи.
	ID string
	// Secret — содержимое.
	Secret secret.Secret
	// UpdatedAt — время последнего изменения.
	UpdatedAt time.Time
	// Pending — сервер ещё не подтвердил изменения записи.
	Pending bool

	// version — номер содержимого, которое прочитано. Нужен, чтобы заметить, что
	// запись изменилась, пока её редактировали.
	version uint64
}

// ShortID возвращает начало идентификатора. Его достаточно, чтобы найти запись.
func (r Record) ShortID() string {
	return shortID(r.ID)
}

// Vault — открытое хранилище пользователя. Готово к одновременному использованию
// из нескольких горутин.
type Vault struct {
	store  *localstore.Store
	server Server
	login  string

	// wrappedKey отличает эту учётную запись от другой, вход в которую могли
	// выполнить тем временем из другого процесса.
	wrappedKey []byte

	// syncing не даёт выполнять две синхронизации сразу.
	syncing sync.Mutex

	// mu защищает ключи: их нельзя стирать, пока ими пользуются.
	mu      sync.RWMutex
	key     *vaultcrypto.VaultKey
	authKey []byte
	closed  bool
}

// newVault возвращает открытое хранилище.
func newVault(store *localstore.Store, server Server, account localstore.Account, master *vaultcrypto.MasterKey, key *vaultcrypto.VaultKey) *Vault {
	server.SetToken(account.Token)

	return &Vault{
		store:      store,
		server:     server,
		login:      account.Login,
		wrappedKey: account.WrappedKey,
		key:        key,
		authKey:    master.AuthKey(),
	}
}

// Login возвращает логин владельца хранилища.
func (v *Vault) Login() string {
	return v.login
}

// Close стирает ключи из памяти и закрывает соединение с сервером. Начатая
// синхронизация сначала завершится.
func (v *Vault) Close() error {
	v.syncing.Lock()
	defer v.syncing.Unlock()

	v.mu.Lock()
	defer v.mu.Unlock()

	if v.closed {
		return nil
	}

	v.closed = true
	v.key.Wipe()
	clear(v.authKey)

	return v.server.Close()
}

// List возвращает сведения обо всех записях в алфавитном порядке названий. Записи,
// которые не удалось прочитать, тоже есть в списке, см. [Item.Err].
func (v *Vault) List() ([]Item, error) {
	var items []Item

	err := v.view(func(tx *localstore.Tx) error {
		for rec, err := range tx.Records() {
			if err != nil {
				return err
			}

			if !rec.Deleted {
				items = append(items, v.item(rec))
			}
		}

		return nil
	})
	if err != nil {
		return nil, err
	}

	slices.SortFunc(items, func(a, b Item) int {
		if order := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); order != 0 {
			return order
		}

		return strings.Compare(a.ID, b.ID)
	})

	return items, nil
}

// Find ищет запись по названию, идентификатору или его началу не короче четырёх
// символов. Если точного названия нет, регистр букв не учитывается. Если подходит
// несколько записей, возвращает [ErrAmbiguous].
func (v *Vault) Find(ref string) (Item, error) {
	items, err := v.List()
	if err != nil {
		return Item{}, err
	}

	ref = normalizeName(ref)
	id := strings.ToLower(ref)

	for _, match := range []func(Item) bool{
		func(i Item) bool { return i.ID == id },
		func(i Item) bool { return i.Err == nil && i.Name == ref },
		func(i Item) bool { return i.Err == nil && strings.EqualFold(i.Name, ref) },
		func(i Item) bool { return len(id) >= minPrefixLength && strings.HasPrefix(i.ID, id) },
	} {
		found := slices.Collect(matching(items, match))

		switch len(found) {
		case 0:
		case 1:
			return found[0], nil
		default:
			return Item{}, ambiguous(found)
		}
	}

	return Item{}, fmt.Errorf("%w: %s", ErrNotFound, ref)
}

// Get возвращает запись по полному идентификатору.
func (v *Vault) Get(id string) (Record, error) {
	var rec Record

	err := v.view(func(tx *localstore.Tx) error {
		stored, err := tx.Record(id)
		if err != nil {
			return err
		}

		if stored.Deleted {
			return ErrNotFound
		}

		content, err := v.decrypt(stored.ID, stored.Payload)
		if err != nil {
			return err
		}

		rec = newRecord(stored, content)

		return nil
	})

	return rec, err
}

// Add сохраняет новую запись.
func (v *Vault) Add(content secret.Secret) (Record, error) {
	content.Name = normalizeName(content.Name)
	if err := content.Validate(); err != nil {
		return Record{}, err
	}

	var added localstore.Record

	err := v.update(func(tx *localstore.Tx) (err error) {
		added, err = v.create(tx, content)

		return err
	})
	if err != nil {
		return Record{}, err
	}

	return newRecord(added, content), nil
}

// Update сохраняет новое содержимое записи, полученной от [Vault.Get].
//
// Если запись тем временем изменилась, чужое изменение остаётся на месте, а новое
// содержимое сохраняется отдельной записью. Её идентификатор и название в
// результате отличаются от исходных.
func (v *Vault) Update(rec Record) (Record, error) {
	content := rec.Secret
	content.Name = normalizeName(content.Name)

	if err := content.Validate(); err != nil {
		return Record{}, err
	}

	var updated localstore.Record

	err := v.update(func(tx *localstore.Tx) error {
		current, err := tx.Record(rec.ID)

		switch {
		case errors.Is(err, localstore.ErrNotFound), err == nil && current.Deleted && !current.Dirty:
			// Запись удалили на другом устройстве, а здесь она нужна: синхронизация
			// восстановит её.
			current = localstore.Record{ID: rec.ID}
		case err != nil:
			return err
		case !current.Deleted && current.Version != rec.version:
			content.Name = conflictName(content.Name)
			updated, err = v.create(tx, content)

			return err
		}

		current.Dirty, current.Deleted = true, false
		current.UpdatedAt = now()
		updated, err = v.write(tx, current, content)

		return err
	})
	if err != nil {
		return Record{}, err
	}

	return newRecord(updated, content), nil
}

// Delete удаляет запись. С сервера и других устройств она пропадёт после
// синхронизации.
func (v *Vault) Delete(id string) error {
	return v.update(func(tx *localstore.Tx) error {
		rec, err := tx.Record(id)
		if err != nil {
			return err
		}

		if rec.Deleted {
			return ErrNotFound
		}

		rec.Dirty, rec.Deleted = true, true
		rec.UpdatedAt = now()
		rec.Payload = nil // последнее содержимое остаётся: оно нужно, чтобы распознать конфликт

		if rec.Version, err = tx.NextVersion(); err != nil {
			return err
		}

		return tx.PutRecord(rec)
	})
}

// Pending сообщает, есть ли у записи с полным идентификатором id изменения, которые
// сервер ещё не подтвердил. Удаление записи — тоже изменение.
func (v *Vault) Pending(id string) (bool, error) {
	var pending bool

	err := v.view(func(tx *localstore.Tx) error {
		rec, err := tx.Record(id)
		if errors.Is(err, localstore.ErrNotFound) {
			return nil
		}

		pending = rec.Dirty

		return err
	})

	return pending, err
}

// view читает локальные данные.
func (v *Vault) view(fn func(tx *localstore.Tx) error) error {
	return v.access(v.store.View, fn)
}

// update меняет локальные данные.
func (v *Vault) update(fn func(tx *localstore.Tx) error) error {
	return v.access(v.store.Update, fn)
}

// access выполняет транзакцию, если хранилище открыто и на устройстве всё ещё его
// данные: выйти из учётной записи могли и в другом окне терминала.
func (v *Vault) access(transaction func(func(*localstore.Tx) error) error, fn func(tx *localstore.Tx) error) error {
	v.mu.RLock()
	defer v.mu.RUnlock()

	if v.closed {
		return ErrClosed
	}

	return transaction(func(tx *localstore.Tx) error {
		account, err := tx.Account()
		if err != nil {
			return err
		}

		if !bytes.Equal(account.WrappedKey, v.wrappedKey) {
			return ErrAlreadyLoggedIn
		}

		return fn(tx)
	})
}

// create сохраняет содержимое новой записью.
func (v *Vault) create(tx *localstore.Tx, content secret.Secret) (localstore.Record, error) {
	return v.write(tx, localstore.Record{ID: uuid.NewString(), Dirty: true, UpdatedAt: now()}, content)
}

// write шифрует содержимое и сохраняет запись с ним.
func (v *Vault) write(tx *localstore.Tx, rec localstore.Record, content secret.Secret) (localstore.Record, error) {
	raw, err := content.MarshalBinary()
	if err != nil {
		return rec, err
	}

	if len(raw)+vaultcrypto.Overhead > protocol.MaxPayloadSize {
		return rec, secret.ErrTooLarge
	}

	if rec.Payload, err = v.key.Seal(rec.ID, raw); err != nil {
		return rec, err
	}

	if rec.Version, err = tx.NextVersion(); err != nil {
		return rec, err
	}

	return rec, tx.PutRecord(rec)
}

// decrypt расшифровывает содержимое записи.
func (v *Vault) decrypt(id string, payload []byte) (secret.Secret, error) {
	raw, err := v.key.Open(id, payload)
	if err != nil {
		return secret.Secret{}, err
	}

	var content secret.Secret

	return content, content.UnmarshalBinary(raw)
}

// item расшифровывает запись и оставляет от неё сведения для списка.
func (v *Vault) item(rec localstore.Record) Item {
	item := Item{ID: rec.ID, UpdatedAt: rec.UpdatedAt, Pending: rec.Dirty}

	content, err := v.decrypt(rec.ID, rec.Payload)
	if err != nil {
		item.Err = err

		return item
	}

	item.Kind = content.Payload.Kind()
	item.Name = content.Name
	item.Hint = content.Payload.Hint()
	item.Metadata = content.Metadata

	return item
}

// newRecord соединяет сведения о записи с её содержимым.
func newRecord(rec localstore.Record, content secret.Secret) Record {
	return Record{ID: rec.ID, Secret: content, UpdatedAt: rec.UpdatedAt, Pending: rec.Dirty, version: rec.Version}
}

// matching перебирает записи, для которых match возвращает true.
func matching(items []Item, match func(Item) bool) iter.Seq[Item] {
	return func(yield func(Item) bool) {
		for _, item := range items {
			if match(item) && !yield(item) {
				return
			}
		}
	}
}

// ambiguous перечисляет записи, между которыми нужно выбрать.
func ambiguous(items []Item) error {
	found := make([]string, 0, len(items))
	for _, item := range items {
		found = append(found, fmt.Sprintf("%s «%s»", item.ShortID(), item.Name))
	}

	return fmt.Errorf("%w: %s", ErrAmbiguous, strings.Join(found, ", "))
}

// normalizeName убирает пробелы по краям и приводит название к нормальной форме
// Unicode, чтобы запись нашлась с любой платформы.
func normalizeName(name string) string {
	return norm.NFC.String(strings.TrimSpace(name))
}

// shortID возвращает начало идентификатора.
func shortID(id string) string {
	return id[:min(len(id), shortIDLength)]
}

// now возвращает время изменения записи с точностью, которой достаточно для показа.
func now() time.Time {
	return time.Now().UTC().Truncate(time.Second)
}
