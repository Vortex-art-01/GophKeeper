package vault

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Vortex-art-01/GophKeeper/internal/client/localstore"
	"github.com/Vortex-art-01/GophKeeper/internal/client/remote"
	"github.com/Vortex-art-01/GophKeeper/internal/secret"
)

// maxAttempts — сколько раз подряд отправлять одну запись. Повторять приходится,
// если её в это же время меняют на другом устройстве.
const maxAttempts = 5

// errBadResponse возвращается, если ответ сервера не имеет смысла.
var errBadResponse = errors.New("сервер вернул некорректный ответ")

// Report — итог синхронизации.
type Report struct {
	// Received — сколько записей обновлено по данным сервера.
	Received int
	// Sent — сколько изменений принял сервер.
	Sent int
	// Conflicts — пояснения для пользователя: как разрешены конфликты.
	Conflicts []string
}

// Sync обменивается изменениями с сервером: сначала получает чужие, потом
// отправляет свои.
//
// Если запись изменилась и здесь, и на другом устройстве, ничего не теряется:
//
//   - из двух изменённых версий сервер хранит ту, что пришла первой, а вторая
//     сохраняется отдельной записью;
//   - изменение важнее удаления: запись, которую на одном устройстве удалили, а на
//     другом изменили, остаётся.
//
// Если отправить не удалось только некоторые записи, остальные всё равно
// отправляются, а ошибка возвращается вместе с итогом.
func (v *Vault) Sync(ctx context.Context) (Report, error) {
	v.syncing.Lock()
	defer v.syncing.Unlock()

	s := &syncer{Vault: v}

	err := s.pull(ctx)
	if err == nil {
		err = s.push(ctx)
	}

	return s.report, err
}

// syncer выполняет одну синхронизацию.
type syncer struct {
	*Vault

	report Report
	// queue — идентификаторы записей, которые осталось отправить.
	queue []string
}

// pull получает изменения с сервера.
func (s *syncer) pull(ctx context.Context) error {
	for {
		cursor, err := s.cursor()
		if err != nil {
			return err
		}

		var page remote.Page

		err = s.call(ctx, func() (err error) {
			page, err = s.server.Changes(ctx, cursor)

			return err
		})
		if err != nil {
			return err
		}

		switch {
		case page.NextRevision < 0, page.HasMore && page.NextRevision == cursor:
			return errBadResponse
		case page.NextRevision < cursor:
			// Сервер забыл то, что клиент уже видел: его базу восстановили из
			// резервной копии.
			if err := s.rewind(); err != nil {
				return err
			}

			continue
		}

		if err := s.apply(page); err != nil {
			return err
		}

		if !page.HasMore {
			return nil
		}
	}
}

// cursor возвращает ревизию, до которой локальные данные совпадают с сервером.
func (s *syncer) cursor() (int64, error) {
	var cursor int64

	err := s.view(func(tx *localstore.Tx) error {
		cursor = tx.Cursor()

		return nil
	})

	return cursor, err
}

// apply сохраняет страницу изменений. Записи, которые изменены и здесь,
// пропускает: конфликт разрешится при отправке.
func (s *syncer) apply(page remote.Page) error {
	return s.update(func(tx *localstore.Tx) error {
		for _, rec := range page.Records {
			local, err := tx.Record(rec.ID)

			switch {
			case errors.Is(err, localstore.ErrNotFound):
				if rec.Deleted {
					continue
				}
			case err != nil:
				return err
			case local.Dirty || local.Revision >= rec.Revision:
				continue
			}

			if err := accept(tx, rec); err != nil {
				return err
			}

			s.report.Received++
		}

		// Другой процесс мог уйти вперёд, пока этот ждал ответа сервера.
		if page.NextRevision <= tx.Cursor() {
			return nil
		}

		return tx.SetCursor(page.NextRevision)
	})
}

// rewind готовит полную сверку с сервером: все записи отправляются заново, как
// новые. Те, что на сервере уже есть, он не примет, и дальше они разбираются как
// обычный конфликт.
func (s *syncer) rewind() error {
	return s.update(func(tx *localstore.Tx) error {
		var records []localstore.Record

		for rec, err := range tx.Records() {
			if err != nil {
				return err
			}

			rec.Revision, rec.Dirty, rec.Payload = 0, true, nil
			records = append(records, rec)
		}

		for _, rec := range records {
			if err := tx.PutRecord(rec); err != nil {
				return err
			}
		}

		return tx.SetCursor(0)
	})
}

// push отправляет на сервер изменённые записи.
func (s *syncer) push(ctx context.Context) error {
	err := s.view(func(tx *localstore.Tx) error {
		for rec, err := range tx.Records() {
			if err != nil {
				return err
			}

			if rec.Dirty {
				s.queue = append(s.queue, rec.ID)
			}
		}

		return nil
	})
	if err != nil {
		return err
	}

	var failed []error

	for len(s.queue) > 0 {
		id := s.queue[0]
		s.queue = s.queue[1:]

		var problem *recordError

		switch err := s.pushRecord(ctx, id); {
		case errors.As(err, &problem):
			failed = append(failed, err)
		case err != nil:
			return errors.Join(append(failed, err)...)
		}
	}

	return errors.Join(failed...)
}

// recordError — ошибка, которая касается одной записи и не мешает отправить
// остальные.
type recordError struct {
	name string
	err  error
}

// Error возвращает текст ошибки с названием записи.
func (e *recordError) Error() string {
	return fmt.Sprintf("запись «%s» не отправлена: %v", e.name, e.err)
}

// Unwrap возвращает исходную ошибку.
func (e *recordError) Unwrap() error {
	return e.err
}

// pushRecord отправляет изменение одной записи и, если нужно, разрешает конфликт.
func (s *syncer) pushRecord(ctx context.Context, id string) error {
	for range maxAttempts {
		var rec localstore.Record

		err := s.view(func(tx *localstore.Tx) (err error) {
			rec, err = tx.Record(id)

			return err
		})
		if errors.Is(err, localstore.ErrNotFound) || err == nil && !rec.Dirty {
			return nil
		}

		if err != nil {
			return err
		}

		saved, err := s.send(ctx, rec)

		switch {
		case err == nil:
			s.report.Sent++

			return s.confirm(rec, saved)
		case errors.Is(err, remote.ErrNotFound):
			err = s.resolveMissing(rec)
		case errors.Is(err, remote.ErrConflict):
			err = s.resolveConflict(ctx, rec)
		case errors.Is(err, remote.ErrRejected):
			err = &recordError{name: s.name(rec), err: err}
		}

		if err != nil {
			return err
		}
	}

	return &recordError{name: shortID(id), err: remote.ErrConflict}
}

// send отправляет изменение записи.
func (s *syncer) send(ctx context.Context, rec localstore.Record) (remote.Saved, error) {
	var saved remote.Saved

	err := s.call(ctx, func() (err error) {
		if rec.Deleted {
			saved, err = s.server.Delete(ctx, rec.ID, rec.Revision)
		} else {
			saved, err = s.server.Put(ctx, rec.ID, rec.Revision, rec.Payload)
		}

		return err
	})

	return saved, err
}

// confirm отмечает, что сервер принял изменение. Если запись успели изменить ещё
// раз, она останется неотправленной, но уже на основе новой ревизии.
func (s *syncer) confirm(sent localstore.Record, saved remote.Saved) error {
	return s.update(func(tx *localstore.Tx) error {
		local, err := tx.Record(sent.ID)
		if errors.Is(err, localstore.ErrNotFound) {
			return nil
		}

		if err != nil {
			return err
		}

		local.Payload = nil // содержимое не изменилось
		local.Revision = saved.Revision

		switch {
		case local.Version != sent.Version:
			err = tx.PutRecord(local)
		case local.Deleted:
			err = tx.DeleteRecord(local.ID)
		default:
			local.Dirty = false
			local.UpdatedAt = saved.UpdatedAt
			err = tx.PutRecord(local)
		}

		// Если между прошлой синхронизацией и этим изменением на сервере ничего не
		// происходило, в следующий раз своё изменение можно не скачивать.
		if err == nil && saved.Revision == tx.Cursor()+1 {
			err = tx.SetCursor(saved.Revision)
		}

		return err
	})
}

// resolveMissing решает, что делать с записью, о которой сервер не знает.
func (s *syncer) resolveMissing(rec localstore.Record) error {
	_, err := s.settle(rec, func(tx *localstore.Tx) error {
		if rec.Deleted {
			return tx.DeleteRecord(rec.ID)
		}

		return rebase(tx, rec, 0)
	})

	return err
}

// resolveConflict решает, что делать с записью, которая на сервере изменилась.
func (s *syncer) resolveConflict(ctx context.Context, rec localstore.Record) error {
	var current remote.Record

	err := s.call(ctx, func() (err error) {
		current, err = s.server.Record(ctx, rec.ID)

		return err
	})
	if err != nil {
		return err
	}

	acceptTheirs := func(tx *localstore.Tx) error { return accept(tx, current) }
	keepOurs := func(tx *localstore.Tx) error { return rebase(tx, rec, current.Revision) }
	same := !current.Deleted && bytes.Equal(current.Payload, rec.Payload)

	switch {
	case current.Deleted && rec.Deleted, same && !rec.Deleted:
		_, err = s.settle(rec, acceptTheirs)

		return err
	case same:
		// Сервер получил прошлое изменение, но подтверждение не дошло.
		_, err = s.settle(rec, keepOurs)

		return err
	case current.Deleted:
		return s.decide(rec, keepOurs, "запись «%s» удалена на другом устройстве, но изменена здесь: она сохранена", s.name(rec))
	case rec.Deleted:
		return s.decide(rec, acceptTheirs, "запись «%s» удалена здесь, но изменена на другом устройстве: она сохранена", s.name(rec))
	default:
		return s.keepBoth(rec, current)
	}
}

// keepBoth разрешает конфликт двух изменений: версия сервера остаётся на месте, а
// здешняя становится отдельной записью.
func (s *syncer) keepBoth(rec localstore.Record, current remote.Record) error {
	ours, err := s.decrypt(rec.ID, rec.Payload)
	if err != nil {
		return &recordError{name: shortID(rec.ID), err: err}
	}

	theirs, err := s.decrypt(current.ID, current.Payload)
	if err == nil && ours.Equal(theirs) {
		_, err = s.settle(rec, func(tx *localstore.Tx) error { return accept(tx, current) })

		return err
	}

	name := ours.Name
	ours.Name = conflictName(name)

	return s.decide(rec, func(tx *localstore.Tx) error {
		if err := accept(tx, current); err != nil {
			return err
		}

		added, err := s.create(tx, ours)
		s.queue = append(s.queue, added.ID)

		return err
	}, "запись «%s» изменена и здесь, и на другом устройстве: здешняя версия сохранена как «%s»", name, ours.Name)
}

// decide применяет решение, о котором должен узнать пользователь.
func (s *syncer) decide(rec localstore.Record, apply func(tx *localstore.Tx) error, format string, args ...any) error {
	applied, err := s.settle(rec, apply)
	if applied {
		s.report.Conflicts = append(s.report.Conflicts, fmt.Sprintf(format, args...))
	}

	return err
}

// settle применяет решение, если запись не успели изменить ещё раз. Иначе решение
// нужно принимать заново.
func (s *syncer) settle(rec localstore.Record, apply func(tx *localstore.Tx) error) (applied bool, err error) {
	err = s.update(func(tx *localstore.Tx) error {
		local, err := tx.Record(rec.ID)
		if errors.Is(err, localstore.ErrNotFound) || err == nil && local.Version != rec.Version {
			return nil
		}

		if err != nil {
			return err
		}

		applied = true

		return apply(tx)
	})

	return applied && err == nil, err
}

// call обращается к серверу. Если сессия закончилась, открывает новую и повторяет
// обращение.
func (s *syncer) call(ctx context.Context, fn func() error) error {
	err := fn()
	if !errors.Is(err, remote.ErrUnauthenticated) {
		return err
	}

	session, err := s.server.Login(ctx, s.login, s.authKey)
	if err != nil {
		return err
	}

	s.server.SetToken(session.Token)

	err = s.update(func(tx *localstore.Tx) error {
		account, err := tx.Account()
		if err != nil {
			return err
		}

		account.Token = session.Token

		return tx.SetAccount(account)
	})
	if err != nil {
		return err
	}

	return fn()
}

// name возвращает название записи, а если прочитать её нельзя — идентификатор.
func (s *syncer) name(rec localstore.Record) string {
	content, err := s.decrypt(rec.ID, rec.Payload)
	if err != nil {
		return shortID(rec.ID)
	}

	return content.Name
}

// accept заменяет локальную версию записи версией сервера.
func accept(tx *localstore.Tx, rec remote.Record) error {
	if rec.Deleted {
		return tx.DeleteRecord(rec.ID)
	}

	version, err := tx.NextVersion()
	if err != nil {
		return err
	}

	return tx.PutRecord(localstore.Record{
		ID:        rec.ID,
		Revision:  rec.Revision,
		Version:   version,
		UpdatedAt: rec.UpdatedAt,
		Payload:   rec.Payload,
	})
}

// rebase меняет ревизию, на которой основано локальное изменение.
func rebase(tx *localstore.Tx, rec localstore.Record, revision int64) error {
	rec.Revision = revision
	rec.Payload = nil // содержимое не изменилось

	return tx.PutRecord(rec)
}

// conflictName возвращает название для копии записи, которая разошлась с другой
// версией. Время в нём помогает отличить копии друг от друга.
func conflictName(name string) string {
	suffix := []rune(" (конфликт " + time.Now().Format("02.01.2006 15:04") + ")")
	runes := []rune(name)

	return string(slices.Concat(runes[:min(len(runes), secret.MaxNameLength-len(suffix))], suffix))
}
