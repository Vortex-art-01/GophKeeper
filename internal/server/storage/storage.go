// Package storage хранит учётные записи, сессии и зашифрованные записи
// пользователей в PostgreSQL или SQLite.
//
// Обе СУБД работают с одной схемой и одними запросами: пакет пользуется только
// тем подмножеством SQL, которое они понимают одинаково. PostgreSQL рассчитан на
// много пользователей, и с одной базой могут работать несколько серверов. SQLite
// подходит для небольшой установки, которой отдельная СУБД не нужна.
//
// # Ревизии
//
// У каждого пользователя есть счётчик ревизий. Транзакция, которая меняет запись,
// сначала увеличивает счётчик и тем самым блокирует строку пользователя до
// фиксации. Поэтому изменения одного пользователя выстраиваются в очередь, а их
// ревизии становятся видны строго по порядку: клиент, прочитавший изменения до
// ревизии N, уже не пропустит изменение с меньшим номером.
package storage

import (
	"context"
	"crypto/rand"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib" // Драйвер PostgreSQL для database/sql.
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"
	_ "modernc.org/sqlite" // Драйвер SQLite для database/sql, не требует cgo.
)

//go:embed migrations/*.sql
var migrations embed.FS

// Ошибки, которые различают вызывающие.
var (
	// ErrNotFound возвращается, если искомой строки нет.
	ErrNotFound = errors.New("not found")
	// ErrLoginTaken возвращается при создании пользователя с занятым логином.
	ErrLoginTaken = errors.New("login is already taken")
	// ErrRevisionConflict возвращается, если запись изменилась после ревизии,
	// которую видел клиент.
	ErrRevisionConflict = errors.New("record has another revision")
	// ErrInvalidDSN возвращается, если строка подключения не относится ни к одной
	// из поддерживаемых СУБД.
	ErrInvalidDSN = errors.New("database DSN needs a postgres:// or sqlite: prefix")
)

const (
	sqlitePrefix = "sqlite:"

	// sqliteParams настраивают каждое соединение с SQLite: ждать занятую базу до
	// пяти секунд, проверять внешние ключи, вести журнал WAL, чтобы читатели не
	// ждали писателя, и брать блокировку записи в начале транзакции — иначе две
	// транзакции, начавшие с чтения, могли бы помешать друг другу.
	sqliteParams = "?_busy_timeout=5000&_foreign_keys=1&_journal_mode=WAL&_txlock=immediate"
)

// Storage — хранилище сервера. Готово к одновременному использованию из
// нескольких горутин.
type Storage struct {
	db *sql.DB
}

// Open подключается к базе и приводит её схему к текущей версии. Вид строки
// подключения определяет СУБД:
//
//	postgres://user:password@host:5432/dbname
//	sqlite:путь/к/файлу.db
//
// Файл SQLite и каталог для него создаются сами.
func Open(ctx context.Context, dsn string) (*Storage, error) {
	var (
		db      *sql.DB
		dialect goose.Dialect
		err     error
	)

	switch {
	case strings.HasPrefix(dsn, "postgres://"), strings.HasPrefix(dsn, "postgresql://"):
		dialect = goose.DialectPostgres
		db, err = sql.Open("pgx", dsn)
	case strings.HasPrefix(dsn, sqlitePrefix):
		dialect = goose.DialectSQLite3
		db, err = openSQLite(strings.TrimPrefix(dsn, sqlitePrefix))
	default:
		return nil, ErrInvalidDSN
	}

	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}

	if err := migrate(ctx, db, dialect); err != nil {
		return nil, errors.Join(err, db.Close())
	}

	return &Storage{db: db}, nil
}

// Close закрывает соединения с базой.
func (s *Storage) Close() error {
	return s.db.Close()
}

// Ping проверяет, что база отвечает.
func (s *Storage) Ping(ctx context.Context) error {
	return s.db.PingContext(ctx)
}

// Secret возвращает случайный секрет сервера с указанным именем и создаёт его
// при первом обращении. Секрет хранится в базе, поэтому переживает перезапуск и
// одинаков у всех серверов, которые с ней работают.
func (s *Storage) Secret(ctx context.Context, name string) ([]byte, error) {
	candidate := make([]byte, 32)
	rand.Read(candidate)

	// Если секрет уже есть, вставка ничего не меняет, и чтение вернёт прежний.
	const insert = `INSERT INTO settings (name, value) VALUES ($1, $2) ON CONFLICT (name) DO NOTHING`
	if _, err := s.db.ExecContext(ctx, insert, name, candidate); err != nil {
		return nil, fmt.Errorf("save server secret: %w", err)
	}

	var value []byte
	if err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE name = $1`, name).Scan(&value); err != nil {
		return nil, fmt.Errorf("read server secret: %w", err)
	}

	return value, nil
}

// inTx выполняет fn в транзакции: фиксирует её, если fn завершилась без ошибки,
// и откатывает в остальных случаях.
func (s *Storage) inTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}

	if err := fn(tx); err != nil {
		if rollbackErr := tx.Rollback(); rollbackErr != nil && !errors.Is(rollbackErr, sql.ErrTxDone) {
			return errors.Join(err, fmt.Errorf("roll back transaction: %w", rollbackErr))
		}

		return err
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit transaction: %w", err)
	}

	return nil
}

// openSQLite открывает файл базы. Каталог доступен только владельцу: в базе
// лежат хеши ключей и токенов.
func openSQLite(path string) (*sql.DB, error) {
	// Всё после знака вопроса драйвер принял бы за параметры и открыл бы другой
	// файл.
	if path == "" || strings.Contains(path, "?") {
		return nil, fmt.Errorf("invalid SQLite file name %q", path)
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create database directory: %w", err)
	}

	return sql.Open("sqlite", path+sqliteParams)
}

// migrate применяет миграции, которых в базе ещё нет.
func migrate(ctx context.Context, db *sql.DB, dialect goose.Dialect) error {
	files, err := fs.Sub(migrations, "migrations")
	if err != nil {
		return fmt.Errorf("read migrations: %w", err)
	}

	var options []goose.ProviderOption

	if dialect == goose.DialectPostgres {
		// С одной базой могут работать несколько серверов. Если они запустились
		// одновременно, миграции применяет один из них, а остальные ждут: до пяти
		// минут, проверяя раз в секунду. Свою служебную таблицу goose создаёт ещё до
		// блокировки, но при столкновении повторяет попытку.
		locker, err := lock.NewPostgresSessionLocker(lock.WithLockTimeout(1, 300))
		if err != nil {
			return fmt.Errorf("prepare migration lock: %w", err)
		}

		options = append(options, goose.WithSessionLocker(locker))
	}

	provider, err := goose.NewProvider(dialect, db, files, options...)
	if err != nil {
		return fmt.Errorf("prepare migrations: %w", err)
	}

	if _, err := provider.Up(ctx); err != nil {
		return fmt.Errorf("apply migrations: %w", err)
	}

	return nil
}

// toMicros переводит время в вид, в котором оно хранится в базе.
func toMicros(t time.Time) int64 {
	return t.UnixMicro()
}

// fromMicros восстанавливает время, прочитанное из базы.
func fromMicros(micros int64) time.Time {
	return time.UnixMicro(micros).UTC()
}
