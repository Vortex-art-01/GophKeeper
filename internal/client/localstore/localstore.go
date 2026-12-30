// Package localstore хранит на диске клиента копию данных пользователя, чтобы с
// ними можно было работать без связи с сервером.
//
// Записи лежат в том же зашифрованном виде, в каком их хранит сервер, а ключ
// хранилища зашифрован ключом из мастер-пароля. В открытом виде в файле есть
// только служебные сведения: адрес сервера, логин, ревизии и токен сессии. С
// украденным токеном можно скачать или удалить зашифрованные записи, но не
// прочитать их.
//
// Файл открывается на время каждой транзакции, а не на всё время работы
// программы. Поэтому терминальный интерфейс и отдельные команды могут работать
// одновременно.
//
// Рядом с данными лежит файл блокировки. Его занимает всякий, кто меняет данные или
// удаляет их, поэтому [Store.Remove] не сотрёт изменение, которого не видела
// проверка перед удалением.
package localstore

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"iter"
	"os"
	"path/filepath"
	"time"

	"go.etcd.io/bbolt"
	bbolterrors "go.etcd.io/bbolt/errors"

	"github.com/Vortex-art-01/GophKeeper/internal/vaultcrypto"
)

// fileName — имя файла в каталоге данных клиента.
const fileName = "vault.db"

// lockTimeout — сколько ждать, пока файлы освободит другой процесс.
const lockTimeout = 5 * time.Second

// Ошибки, которые различают вызывающие.
var (
	// ErrNoAccount возвращается, если на этом устройстве не выполнен вход.
	ErrNoAccount = errors.New("вход не выполнен: сначала запустите gophkeeper register или gophkeeper login")
	// ErrNotFound возвращается, если записи с таким идентификатором нет.
	ErrNotFound = errors.New("запись не найдена")
	// ErrBusy возвращается, если файл долго занят другим процессом.
	ErrBusy = errors.New("файл с данными занят другим процессом gophkeeper")
)

// Имена разделов и ключей в файле.
var (
	metaBucket    = []byte("meta")
	recordsBucket = []byte("records")
	payloadBucket = []byte("payloads")

	accountKey = []byte("account")
	cursorKey  = []byte("cursor")
)

// Account — учётная запись, в которую выполнен вход на этом устройстве.
type Account struct {
	// Login — нормализованный логин.
	Login string `json:"login"`
	// Server — адрес сервера.
	Server string `json:"server"`
	// CACert — сертификат в формате PEM, которому доверяет клиент; пустой —
	// доверять сертификатам системы.
	CACert []byte `json:"ca_cert,omitempty"`
	// Insecure — соединение с сервером не шифруется.
	Insecure bool `json:"insecure,omitempty"`
	// KDF — параметры вывода ключей из мастер-пароля.
	KDF vaultcrypto.KDFParams `json:"kdf"`
	// WrappedKey — ключ хранилища, зашифрованный ключом из мастер-пароля.
	WrappedKey []byte `json:"wrapped_key"`
	// Token — токен сессии.
	Token string `json:"token"`
}

// Record — локальная копия записи.
type Record struct {
	// ID — идентификатор записи.
	ID string `json:"-"`
	// Revision — ревизия сервера, на которой основана копия; 0 — сервер о записи
	// ещё не знает.
	Revision int64 `json:"revision"`
	// Version — номер содержимого, который выдаёт [Tx.NextVersion]. По нему видно,
	// изменилась ли запись с тех пор, как её прочитали.
	Version uint64 `json:"version"`
	// Dirty — запись изменена или удалена здесь, и сервер этого ещё не подтвердил.
	Dirty bool `json:"dirty,omitempty"`
	// Deleted — запись удалена. Когда сервер это подтвердит, отметка останется:
	// по ней видно, что запись вернулась на сервер из старой резервной копии.
	Deleted bool `json:"deleted,omitempty"`
	// Unconfirmed — хеши содержимого, которое сервер мог получить, но не
	// подтвердил. По ним видно, что версия на сервере — это прошлое изменение,
	// сделанное здесь, а не чужое.
	Unconfirmed [][]byte `json:"unconfirmed,omitempty"`
	// UpdatedAt — время последнего изменения.
	UpdatedAt time.Time `json:"updated_at"`
	// Payload — зашифрованное содержимое. Если запись удалена, а сервер этого ещё
	// не подтвердил, — последнее, какое было.
	Payload []byte `json:"-"`
}

// Store — локальная копия данных. Готова к одновременному использованию из
// нескольких горутин и процессов.
type Store struct {
	path    string
	timeout time.Duration
}

// New возвращает хранилище, которое держит свой файл в каталоге dir. Файл
// появится при первой записи.
func New(dir string) *Store {
	return &Store{path: filepath.Join(dir, fileName), timeout: lockTimeout}
}

// Path возвращает путь к файлу с данными.
func (s *Store) Path() string {
	return s.path
}

// View выполняет fn в транзакции, которая только читает. Если вход ещё не
// выполнялся, возвращает [ErrNoAccount].
func (s *Store) View(fn func(tx *Tx) error) error {
	db, err := s.open(true)
	if errors.Is(err, fs.ErrNotExist) {
		return ErrNoAccount
	}

	if err != nil {
		return err
	}

	err = db.View(func(tx *bbolt.Tx) error { return fn(&Tx{tx: tx}) })

	return errors.Join(err, db.Close())
}

// Update выполняет fn в транзакции. Если fn вернула ошибку, изменения не
// сохраняются.
func (s *Store) Update(fn func(tx *Tx) error) error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return fmt.Errorf("не удалось создать каталог данных: %w", err)
	}

	return s.exclusively(func() error {
		db, err := s.open(false)
		if err != nil {
			return err
		}

		err = db.Update(func(tx *bbolt.Tx) error {
			for _, name := range [][]byte{metaBucket, recordsBucket, payloadBucket} {
				if _, err := tx.CreateBucketIfNotExists(name); err != nil {
					return fmt.Errorf("не удалось создать раздел %s: %w", name, err)
				}
			}

			return fn(&Tx{tx: tx})
		})

		return errors.Join(err, db.Close())
	})
}

// Remove удаляет файл со всеми данными, если функция check, которая может их
// прочитать, не вернула ошибку. Между проверкой и удалением данные никто не
// изменит. Если вход ещё не выполнялся, возвращает [ErrNoAccount].
func (s *Store) Remove(check func(tx *Tx) error) error {
	// Иначе файл блокировки появился бы и там, где удалять нечего.
	if _, err := os.Stat(s.path); errors.Is(err, fs.ErrNotExist) {
		return ErrNoAccount
	}

	return s.exclusively(func() error {
		if err := s.View(check); err != nil {
			return err
		}

		if err := os.Remove(s.path); err != nil {
			return fmt.Errorf("не удалось удалить локальные данные: %w", err)
		}

		return nil
	})
}

// open открывает файл. Читать его могут несколько процессов сразу, писать —
// только один.
func (s *Store) open(readOnly bool) (*bbolt.DB, error) {
	db, err := bbolt.Open(s.path, 0o600, &bbolt.Options{ReadOnly: readOnly, Timeout: s.timeout})
	if errors.Is(err, bbolterrors.ErrTimeout) {
		return nil, ErrBusy
	}

	if err != nil {
		return nil, fmt.Errorf("не удалось открыть %s: %w", s.path, err)
	}

	return db, nil
}

// Tx — транзакция. Действительна только внутри функции, которой передана.
type Tx struct {
	tx *bbolt.Tx
}

// Account возвращает учётную запись. Если вход не выполнен, возвращает
// [ErrNoAccount].
func (t *Tx) Account() (Account, error) {
	raw := t.get(metaBucket, accountKey)
	if raw == nil {
		return Account{}, ErrNoAccount
	}

	var account Account
	if err := json.Unmarshal(raw, &account); err != nil {
		return Account{}, fmt.Errorf("сведения об учётной записи повреждены: %w", err)
	}

	return account, nil
}

// SetAccount сохраняет учётную запись.
func (t *Tx) SetAccount(account Account) error {
	raw, err := json.Marshal(account)
	if err != nil {
		return fmt.Errorf("encode account: %w", err)
	}

	return t.tx.Bucket(metaBucket).Put(accountKey, raw)
}

// Cursor возвращает ревизию, до которой копия совпадает с сервером.
func (t *Tx) Cursor() int64 {
	raw := t.get(metaBucket, cursorKey)
	if len(raw) != 8 {
		return 0
	}

	return int64(binary.BigEndian.Uint64(raw))
}

// SetCursor запоминает ревизию, до которой копия совпадает с сервером.
func (t *Tx) SetCursor(revision int64) error {
	return t.tx.Bucket(metaBucket).Put(cursorKey, binary.BigEndian.AppendUint64(nil, uint64(revision)))
}

// NextVersion возвращает номер для нового содержимого записи. Номера не
// повторяются.
func (t *Tx) NextVersion() (uint64, error) {
	return t.tx.Bucket(recordsBucket).NextSequence()
}

// Record возвращает запись по идентификатору. Если её нет, возвращает
// [ErrNotFound].
func (t *Tx) Record(id string) (Record, error) {
	raw := t.get(recordsBucket, []byte(id))
	if raw == nil {
		return Record{}, ErrNotFound
	}

	rec, err := t.decode([]byte(id), raw)
	// Память, которую возвращает bbolt, действительна только до конца транзакции.
	rec.Payload = bytes.Clone(rec.Payload)

	return rec, err
}

// Records перебирает все записи, включая удалённые. Поле Payload указывает прямо
// на данные в файле: его нельзя менять и нельзя использовать после транзакции.
// Сохранять и стирать записи во время перебора тоже нельзя.
func (t *Tx) Records() iter.Seq2[Record, error] {
	return func(yield func(Record, error) bool) {
		bucket := t.tx.Bucket(recordsBucket)
		if bucket == nil {
			return
		}

		cursor := bucket.Cursor()
		for id, raw := cursor.First(); id != nil; id, raw = cursor.Next() {
			if !yield(t.decode(id, raw)) {
				return
			}
		}
	}
}

// PutRecord сохраняет запись. Если поле Payload равно nil, её содержимое остаётся
// прежним.
func (t *Tx) PutRecord(rec Record) error {
	raw, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("encode record: %w", err)
	}

	err = t.tx.Bucket(recordsBucket).Put([]byte(rec.ID), raw)
	if err == nil && rec.Payload != nil {
		err = t.tx.Bucket(payloadBucket).Put([]byte(rec.ID), rec.Payload)
	}

	if err != nil {
		return fmt.Errorf("не удалось сохранить запись: %w", err)
	}

	return nil
}

// DeleteRecord стирает запись из локальной копии. Если её нет, это не ошибка.
func (t *Tx) DeleteRecord(id string) error {
	return errors.Join(
		t.tx.Bucket(recordsBucket).Delete([]byte(id)),
		t.tx.Bucket(payloadBucket).Delete([]byte(id)),
	)
}

// decode восстанавливает запись из байтов, прочитанных из файла. Содержимое не
// копируется.
func (t *Tx) decode(id, raw []byte) (Record, error) {
	rec := Record{ID: string(id)}
	if err := json.Unmarshal(raw, &rec); err != nil {
		return Record{}, fmt.Errorf("запись %s повреждена: %w", id, err)
	}

	rec.Payload = t.get(payloadBucket, id)

	return rec, nil
}

// get возвращает значение ключа или nil, если нет ключа или раздела. Раздела нет,
// пока в файл ничего не записали.
func (t *Tx) get(bucket, key []byte) []byte {
	b := t.tx.Bucket(bucket)
	if b == nil {
		return nil
	}

	return b.Get(key)
}
