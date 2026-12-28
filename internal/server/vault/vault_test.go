package vault_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Vortex-art-01/GophKeeper/internal/protocol"
	"github.com/Vortex-art-01/GophKeeper/internal/server/storage"
	"github.com/Vortex-art-01/GophKeeper/internal/server/vault"
)

const (
	userID   = "11111111-1111-4111-8111-111111111111"
	recordID = "22222222-2222-4222-8222-222222222222"
)

var now = time.Date(2026, time.December, 28, 12, 0, 0, 0, time.UTC)

// fakeStore запоминает, с чем к нему обратились.
type fakeStore struct {
	existing *storage.Record

	saved     *storage.Record
	base      int64
	limit     int
	maxBytes  int
	requested bool
}

func (s *fakeStore) SaveRecord(_ context.Context, _ string, rec storage.Record, base int64) (storage.Record, error) {
	s.saved, s.base = &rec, base
	rec.Revision = base + 1

	return rec, nil
}

func (s *fakeStore) Record(context.Context, string, string) (storage.Record, error) {
	if s.existing == nil {
		return storage.Record{}, storage.ErrNotFound
	}

	return *s.existing, nil
}

func (s *fakeStore) Changes(_ context.Context, _ string, since int64, limit, maxBytes int) (storage.Page, error) {
	s.requested, s.limit, s.maxBytes = true, limit, maxBytes

	return storage.Page{NextRevision: since}, nil
}

func newService(store vault.Store) *vault.Service {
	return vault.New(store, func() time.Time { return now })
}

func TestPut(t *testing.T) {
	store := &fakeStore{}

	rec, err := newService(store).Put(t.Context(), userID, recordID, 4, []byte("payload"))
	if err != nil {
		t.Fatalf("Put() returned error: %v", err)
	}

	if rec.Revision != 5 {
		t.Errorf("Put() returned revision %d, want 5", rec.Revision)
	}

	if store.base != 4 || store.saved.ID != recordID || store.saved.Deleted ||
		string(store.saved.Payload) != "payload" || !store.saved.UpdatedAt.Equal(now) {
		t.Errorf("the store got %+v with base %d", store.saved, store.base)
	}
}

func TestDelete(t *testing.T) {
	store := &fakeStore{}

	if _, err := newService(store).Delete(t.Context(), userID, recordID, 4); err != nil {
		t.Fatalf("Delete() returned error: %v", err)
	}

	if store.base != 4 || !store.saved.Deleted || len(store.saved.Payload) != 0 || !store.saved.UpdatedAt.Equal(now) {
		t.Errorf("the store got %+v with base %d, want an empty tombstone", store.saved, store.base)
	}
}

// Клиент удаляет запись, которую никогда не видел на сервере: создал её без
// связи и сразу удалил.
func TestDeleteUnseenRecord(t *testing.T) {
	t.Run("на сервере её нет", func(t *testing.T) {
		store := &fakeStore{}

		if _, err := newService(store).Delete(t.Context(), userID, recordID, 0); !errors.Is(err, storage.ErrNotFound) {
			t.Errorf("Delete() error = %v, want ErrNotFound", err)
		}

		if store.saved != nil {
			t.Error("a tombstone was saved for a record that never existed")
		}
	})

	t.Run("на сервере она есть", func(t *testing.T) {
		store := &fakeStore{existing: &storage.Record{ID: recordID, Revision: 1}}

		if _, err := newService(store).Delete(t.Context(), userID, recordID, 0); !errors.Is(err, storage.ErrRevisionConflict) {
			t.Errorf("Delete() error = %v, want ErrRevisionConflict", err)
		}
	})
}

func TestGet(t *testing.T) {
	store := &fakeStore{existing: &storage.Record{ID: recordID, Revision: 3}}

	if rec, err := newService(store).Get(t.Context(), userID, recordID); err != nil || rec.Revision != 3 {
		t.Errorf("Get() = %+v, %v, want revision 3", rec, err)
	}
}

func TestChangesPageSize(t *testing.T) {
	tests := []struct {
		name string
		size int
		want int
	}{
		{name: "по умолчанию", size: 0, want: 100},
		{name: "как попросил клиент", size: 7, want: 7},
		{name: "не больше предела", size: 1_000_000, want: 500},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := &fakeStore{}

			if _, err := newService(store).Changes(t.Context(), userID, 1, tt.size); err != nil {
				t.Fatalf("Changes() returned error: %v", err)
			}

			if store.limit != tt.want || store.maxBytes != protocol.PageBytes {
				t.Errorf("the store got limits %d and %d, want %d and %d", store.limit, store.maxBytes, tt.want, protocol.PageBytes)
			}
		})
	}
}

func TestInvalidArguments(t *testing.T) {
	tests := []struct {
		name string
		call func(ctx context.Context, s *vault.Service) error
	}{
		{name: "идентификатор не UUID", call: func(ctx context.Context, s *vault.Service) error {
			_, err := s.Put(ctx, userID, "record", 0, []byte("x"))
			return err
		}},
		{name: "UUID не в основной форме", call: func(ctx context.Context, s *vault.Service) error {
			_, err := s.Put(ctx, userID, "{"+recordID+"}", 0, []byte("x"))
			return err
		}},
		{name: "отрицательная ревизия записи", call: func(ctx context.Context, s *vault.Service) error {
			_, err := s.Put(ctx, userID, recordID, -1, []byte("x"))
			return err
		}},
		{name: "пустое содержимое", call: func(ctx context.Context, s *vault.Service) error {
			_, err := s.Put(ctx, userID, recordID, 0, nil)
			return err
		}},
		{name: "слишком большое содержимое", call: func(ctx context.Context, s *vault.Service) error {
			_, err := s.Put(ctx, userID, recordID, 0, make([]byte, protocol.MaxPayloadSize+1))
			return err
		}},
		{name: "удаление без идентификатора", call: func(ctx context.Context, s *vault.Service) error {
			_, err := s.Delete(ctx, userID, "", 1)
			return err
		}},
		{name: "чтение без идентификатора", call: func(ctx context.Context, s *vault.Service) error {
			_, err := s.Get(ctx, userID, "")
			return err
		}},
		{name: "отрицательная ревизия", call: func(ctx context.Context, s *vault.Service) error {
			_, err := s.Changes(ctx, userID, -1, 0)
			return err
		}},
		{name: "отрицательный размер страницы", call: func(ctx context.Context, s *vault.Service) error {
			_, err := s.Changes(ctx, userID, 0, -1)
			return err
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := &fakeStore{}

			if err := tt.call(t.Context(), newService(store)); !errors.Is(err, vault.ErrInvalidArgument) {
				t.Errorf("error = %v, want ErrInvalidArgument", err)
			}

			if store.saved != nil || store.requested {
				t.Error("an invalid request reached the store")
			}
		})
	}
}

func TestNewUsesCurrentTime(t *testing.T) {
	store := &fakeStore{}

	before := time.Now()
	if _, err := vault.New(store, nil).Put(t.Context(), userID, recordID, 0, []byte("x")); err != nil {
		t.Fatalf("Put() returned error: %v", err)
	}

	if store.saved.UpdatedAt.Before(before) {
		t.Errorf("the record is dated %v, want the current time", store.saved.UpdatedAt)
	}
}
