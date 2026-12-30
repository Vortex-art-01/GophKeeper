package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Record — зашифрованная запись пользователя.
type Record struct {
	// ID — идентификатор записи, UUID.
	ID string
	// Revision — ревизия последнего изменения.
	Revision int64
	// Deleted — запись удалена, осталась только отметка об этом.
	Deleted bool
	// Payload — зашифрованное содержимое. У удалённой записи пустое.
	Payload []byte
	// UpdatedAt — время последнего изменения.
	UpdatedAt time.Time
}

// Page — часть изменений в хранилище пользователя.
type Page struct {
	// Records — изменённые записи по возрастанию ревизий.
	Records []Record
	// NextRevision — ревизия, после которой нужно читать дальше.
	NextRevision int64
	// HasMore — есть ли ещё изменения.
	HasMore bool
}

// SaveRecord создаёт запись или заменяет её новой версией, в том числе отметкой
// об удалении. Ревизию назначает хранилище, поэтому значение rec.Revision не
// важно.
//
// Параметр base — ревизия, которую клиент видел последней; 0 значит, что записи
// ещё нет. Если на сервере другая ревизия, возвращается [ErrRevisionConflict],
// если записи с ненулевой base нет вовсе — [ErrNotFound]. В обоих случаях
// хранилище не меняется.
func (s *Storage) SaveRecord(ctx context.Context, userID string, rec Record, base int64) (Record, error) {
	// NULL в столбце запрещён, а драйверы передают пустой срез именно так.
	if rec.Payload == nil {
		rec.Payload = []byte{}
	}

	err := s.inTx(ctx, func(tx *sql.Tx) error {
		const next = `UPDATE users SET revision = revision + 1 WHERE id = $1 RETURNING revision`

		err := tx.QueryRowContext(ctx, next, userID).Scan(&rec.Revision)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}

		if err != nil {
			return fmt.Errorf("increment revision: %w", err)
		}

		saved, err := writeRecord(ctx, tx, userID, rec, base)
		if err != nil {
			return err
		}

		if saved {
			return nil
		}

		// Транзакция откатится, и увеличение счётчика вместе с ней.
		return conflictReason(ctx, tx, userID, rec.ID)
	})
	if err != nil {
		return Record{}, err
	}

	return rec, nil
}

// Record возвращает запись пользователя, в том числе удалённую. Если её нет,
// возвращает [ErrNotFound].
func (s *Storage) Record(ctx context.Context, userID, id string) (Record, error) {
	const query = `
		SELECT id, revision, deleted, payload, updated_at
		FROM records
		WHERE user_id = $1 AND id = $2`

	rec, err := scanRecord(s.db.QueryRowContext(ctx, query, userID, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Record{}, ErrNotFound
	}

	if err != nil {
		return Record{}, fmt.Errorf("select record: %w", err)
	}

	return rec, nil
}

// Changes возвращает записи, изменённые после ревизии since. Страница
// заканчивается, когда в ней набирается limit записей или maxBytes байт
// содержимого; хотя бы одна запись в неё попадает всегда.
//
// Если изменений нет, NextRevision равна since. Исключение — база, в которой
// ревизия пользователя меньше since: так бывает, когда её восстановили из старой
// копии. Тогда возвращается фактическая ревизия, и клиент узнаёт, что его данные
// новее.
func (s *Storage) Changes(ctx context.Context, userID string, since int64, limit, maxBytes int) (Page, error) {
	upTo, more, err := s.pageEnd(ctx, userID, since, limit, maxBytes)
	if err != nil {
		return Page{}, err
	}

	if upTo == since {
		return s.emptyPage(ctx, userID, since)
	}

	const query = `
		SELECT id, revision, deleted, payload, updated_at
		FROM records
		WHERE user_id = $1 AND revision > $2 AND revision <= $3
		ORDER BY revision`

	rows, err := s.db.QueryContext(ctx, query, userID, since, upTo)
	if err != nil {
		return Page{}, fmt.Errorf("select changes: %w", err)
	}
	defer rows.Close()

	page := Page{NextRevision: upTo, HasMore: more}

	for rows.Next() {
		rec, err := scanRecord(rows)
		if err != nil {
			return Page{}, fmt.Errorf("scan change: %w", err)
		}

		page.Records = append(page.Records, rec)
	}

	if err := rows.Err(); err != nil {
		return Page{}, fmt.Errorf("select changes: %w", err)
	}

	return page, nil
}

// pageEnd определяет, на какой ревизии закончится страница, и есть ли что-то
// после неё. Он читает только размеры записей: содержимое многих больших записей
// могло бы не поместиться в память.
//
// Запись, которую изменят между этим запросом и чтением содержимого, получит
// ревизию больше найденной и попадёт в одну из следующих страниц.
func (s *Storage) pageEnd(
	ctx context.Context, userID string, since int64, limit, maxBytes int,
) (upTo int64, more bool, err error) {
	const query = `
		SELECT revision, length(payload)
		FROM records
		WHERE user_id = $1 AND revision > $2
		ORDER BY revision
		LIMIT $3`

	// Лишняя запись показывает, есть ли продолжение.
	rows, err := s.db.QueryContext(ctx, query, userID, since, int64(limit)+1)
	if err != nil {
		return 0, false, fmt.Errorf("select change sizes: %w", err)
	}
	defer rows.Close()

	upTo = since

	var count, total int

	for rows.Next() {
		var (
			revision int64
			size     int
		)

		if err := rows.Scan(&revision, &size); err != nil {
			return 0, false, fmt.Errorf("scan change size: %w", err)
		}

		if count == limit || total >= maxBytes {
			return upTo, true, nil
		}

		upTo = revision
		total += size
		count++
	}

	if err := rows.Err(); err != nil {
		return 0, false, fmt.Errorf("select change sizes: %w", err)
	}

	return upTo, false, nil
}

// emptyPage возвращает страницу без записей.
func (s *Storage) emptyPage(ctx context.Context, userID string, since int64) (Page, error) {
	var current int64

	err := s.db.QueryRowContext(ctx, `SELECT revision FROM users WHERE id = $1`, userID).Scan(&current)
	if errors.Is(err, sql.ErrNoRows) {
		return Page{}, ErrNotFound
	}

	if err != nil {
		return Page{}, fmt.Errorf("select revision: %w", err)
	}

	return Page{NextRevision: min(since, current)}, nil
}

// writeRecord записывает новую версию, если на сервере та ревизия, которую ждёт
// клиент, и сообщает, удалось ли это.
func writeRecord(ctx context.Context, tx *sql.Tx, userID string, rec Record, base int64) (bool, error) {
	const (
		insert = `
			INSERT INTO records (user_id, id, revision, deleted, payload, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6)
			ON CONFLICT (user_id, id) DO NOTHING`
		update = `
			UPDATE records
			SET revision = $3, deleted = $4, payload = $5, updated_at = $6
			WHERE user_id = $1 AND id = $2 AND revision = $7`
	)

	args := []any{userID, rec.ID, rec.Revision, rec.Deleted, rec.Payload, toMicros(rec.UpdatedAt)}

	query := insert
	if base != 0 {
		query = update
		args = append(args, base)
	}

	res, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return false, fmt.Errorf("write record: %w", err)
	}

	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("write record: %w", err)
	}

	return n > 0, nil
}

// conflictReason объясняет, почему запись не сохранилась: её нет или у неё другая
// ревизия.
func conflictReason(ctx context.Context, tx *sql.Tx, userID, id string) error {
	var revision int64

	err := tx.QueryRowContext(ctx, `SELECT revision FROM records WHERE user_id = $1 AND id = $2`, userID, id).
		Scan(&revision)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}

	if err != nil {
		return fmt.Errorf("select record revision: %w", err)
	}

	return ErrRevisionConflict
}

// scanRecord читает запись из строки результата.
func scanRecord(row interface{ Scan(dest ...any) error }) (Record, error) {
	var (
		rec       Record
		updatedAt int64
	)

	if err := row.Scan(&rec.ID, &rec.Revision, &rec.Deleted, &rec.Payload, &updatedAt); err != nil {
		return Record{}, err
	}

	rec.UpdatedAt = fromMicros(updatedAt)

	return rec, nil
}
