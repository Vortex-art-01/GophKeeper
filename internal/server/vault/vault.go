// Package vault проверяет запросы к записям пользователей и передаёт их
// хранилищу.
//
// Содержимое записей для сервиса — непрозрачные байты: он не знает ни их типа, ни
// названия. Разрешать конфликты поэтому тоже приходится клиенту, а сервис только
// замечает их по ревизиям.
package vault

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/Vortex-art-01/GophKeeper/internal/protocol"
	"github.com/Vortex-art-01/GophKeeper/internal/server/storage"
)

// ErrInvalidArgument возвращается для запроса, который не может быть правильным.
var ErrInvalidArgument = errors.New("invalid argument")

const (
	// defaultPageSize — число записей на странице, если клиент его не указал.
	defaultPageSize = 100

	// maxPageSize — наибольшее число записей на странице.
	maxPageSize = 500
)

// Store — хранилище записей.
type Store interface {
	// SaveRecord сохраняет новую версию записи, если на сервере ревизия base.
	SaveRecord(ctx context.Context, userID string, rec storage.Record, base int64) (storage.Record, error)
	// Record возвращает запись пользователя.
	Record(ctx context.Context, userID, id string) (storage.Record, error)
	// Changes возвращает записи, изменённые после ревизии since.
	Changes(ctx context.Context, userID string, since int64, limit, maxBytes int) (storage.Page, error)
}

// Service управляет записями пользователей. Готов к одновременному использованию
// из нескольких горутин.
type Service struct {
	store Store
	now   func() time.Time
}

// New создаёт сервис. Время изменения записей он берёт у now; nil — [time.Now].
func New(store Store, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}

	return &Service{store: store, now: now}
}

// Put создаёт запись или заменяет её содержимое. Параметр base — ревизия, на
// основе которой клиент сделал изменение, 0 — для новой записи. Если на сервере
// другая ревизия, возвращает [storage.ErrRevisionConflict].
func (s *Service) Put(ctx context.Context, userID, id string, base int64, payload []byte) (storage.Record, error) {
	if err := validateRecord(id, base); err != nil {
		return storage.Record{}, err
	}

	if n := len(payload); n == 0 || n > protocol.MaxPayloadSize {
		return storage.Record{}, fmt.Errorf("%w: payload of %d bytes, want 1 to %d", ErrInvalidArgument, n, protocol.MaxPayloadSize)
	}

	return s.store.SaveRecord(ctx, userID, storage.Record{ID: id, Payload: payload, UpdatedAt: s.now()}, base)
}

// Delete удаляет запись. Содержимое стирается, остаётся отметка об удалении.
// Записи, которой на сервере не было, соответствует [storage.ErrNotFound].
func (s *Service) Delete(ctx context.Context, userID, id string, base int64) (storage.Record, error) {
	if err := validateRecord(id, base); err != nil {
		return storage.Record{}, err
	}

	// Ревизия 0 значит, что клиент не видел запись на сервере. Сохранять отметку
	// об удалении того, чего нет, незачем, а если запись есть — это конфликт.
	if base == 0 {
		if _, err := s.store.Record(ctx, userID, id); err != nil {
			return storage.Record{}, err
		}

		return storage.Record{}, storage.ErrRevisionConflict
	}

	return s.store.SaveRecord(ctx, userID, storage.Record{ID: id, Deleted: true, UpdatedAt: s.now()}, base)
}

// Get возвращает запись, в том числе удалённую.
func (s *Service) Get(ctx context.Context, userID, id string) (storage.Record, error) {
	if err := validateRecord(id, 0); err != nil {
		return storage.Record{}, err
	}

	return s.store.Record(ctx, userID, id)
}

// Changes возвращает страницу записей, изменённых после ревизии since. Размер
// страницы 0 значит «на усмотрение сервера».
func (s *Service) Changes(ctx context.Context, userID string, since int64, pageSize int) (storage.Page, error) {
	if since < 0 {
		return storage.Page{}, fmt.Errorf("%w: negative revision %d", ErrInvalidArgument, since)
	}

	if pageSize < 0 {
		return storage.Page{}, fmt.Errorf("%w: negative page size %d", ErrInvalidArgument, pageSize)
	}

	if pageSize == 0 {
		pageSize = defaultPageSize
	}

	return s.store.Changes(ctx, userID, since, min(pageSize, maxPageSize), protocol.PageBytes)
}

// validateRecord проверяет идентификатор и ревизию записи. Идентификатор должен
// быть записан в основной форме UUID: иначе одна и та же запись могла бы
// называться по-разному.
func validateRecord(id string, base int64) error {
	if parsed, err := uuid.Parse(id); err != nil || parsed.String() != id {
		return fmt.Errorf("%w: record ID must be a UUID in the canonical form", ErrInvalidArgument)
	}

	if base < 0 {
		return fmt.Errorf("%w: negative revision %d", ErrInvalidArgument, base)
	}

	return nil
}
