package storage_test

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Vortex-art-01/GophKeeper/internal/server/storage"
)

func newRecord(payload string) storage.Record {
	return storage.Record{ID: uuid.NewString(), Payload: []byte(payload), UpdatedAt: now}
}

// save сохраняет запись и проваливает тест, если это не удалось.
func save(t *testing.T, s *storage.Storage, userID string, rec storage.Record, base int64) storage.Record {
	t.Helper()

	saved, err := s.SaveRecord(t.Context(), userID, rec, base)
	if err != nil {
		t.Fatalf("SaveRecord() returned error: %v", err)
	}

	return saved
}

func TestSaveRecord(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dsn string) {
		s := open(t, dsn)
		userID := createUser(t, s, "alice")
		rec := newRecord("v1")

		if saved := save(t, s, userID, rec, 0); saved.Revision != 1 {
			t.Errorf("the first change got revision %d, want 1", saved.Revision)
		}

		rec.Payload, rec.UpdatedAt = []byte("v2"), now.Add(time.Minute)
		if saved := save(t, s, userID, rec, 1); saved.Revision != 2 {
			t.Errorf("the second change got revision %d, want 2", saved.Revision)
		}

		got, err := s.Record(t.Context(), userID, rec.ID)
		if err != nil {
			t.Fatalf("Record() returned error: %v", err)
		}

		if got.ID != rec.ID || got.Revision != 2 || got.Deleted || string(got.Payload) != "v2" || !got.UpdatedAt.Equal(rec.UpdatedAt) {
			t.Errorf("Record() = %+v, want version 2", got)
		}

		if saved := save(t, s, userID, storage.Record{ID: rec.ID, Deleted: true, UpdatedAt: now}, 2); saved.Revision != 3 {
			t.Errorf("the deletion got revision %d, want 3", saved.Revision)
		}

		got, err = s.Record(t.Context(), userID, rec.ID)
		if err != nil {
			t.Fatalf("Record() returned error: %v", err)
		}

		if !got.Deleted || len(got.Payload) != 0 || got.Revision != 3 {
			t.Errorf("Record() after deletion = %+v, want an empty tombstone with revision 3", got)
		}
	})
}

func TestSaveRecordConflicts(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dsn string) {
		s := open(t, dsn)
		userID := createUser(t, s, "alice")

		rec := newRecord("v1")
		save(t, s, userID, rec, 0)
		rec.Payload = []byte("v2")
		save(t, s, userID, rec, 1)

		tests := []struct {
			name   string
			userID string
			rec    storage.Record
			base   int64
			want   error
		}{
			{name: "запись уже создана", userID: userID, rec: rec, want: storage.ErrRevisionConflict},
			{name: "устаревшая ревизия", userID: userID, rec: rec, base: 1, want: storage.ErrRevisionConflict},
			{name: "ревизия из будущего", userID: userID, rec: rec, base: 7, want: storage.ErrRevisionConflict},
			{name: "записи нет", userID: userID, rec: newRecord("x"), base: 1, want: storage.ErrNotFound},
			{name: "пользователя нет", userID: uuid.NewString(), rec: newRecord("x"), want: storage.ErrNotFound},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				if _, err := s.SaveRecord(t.Context(), tt.userID, tt.rec, tt.base); !errors.Is(err, tt.want) {
					t.Errorf("SaveRecord() error = %v, want %v", err, tt.want)
				}
			})
		}

		// Отклонённые изменения не должны расходовать ревизии: пропусков в них
		// клиент не ждёт.
		if saved := save(t, s, userID, newRecord("x"), 0); saved.Revision != 3 {
			t.Errorf("the next change got revision %d, want 3", saved.Revision)
		}
	})
}

// Идентификаторы выбирают клиенты, поэтому у разных пользователей они могут
// совпасть — случайно или намеренно.
func TestRecordsOfUsersAreIsolated(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dsn string) {
		s := open(t, dsn)
		alice, bob := createUser(t, s, "alice"), createUser(t, s, "bob")

		rec := newRecord("секрет Алисы")
		save(t, s, alice, rec, 0)

		if _, err := s.Record(t.Context(), bob, rec.ID); !errors.Is(err, storage.ErrNotFound) {
			t.Errorf("Bob reads Alice's record, error = %v", err)
		}

		if page, err := s.Changes(t.Context(), bob, 0, 10, 1000); err != nil || len(page.Records) != 0 {
			t.Errorf("Bob sees Alice's changes: %+v, %v", page, err)
		}

		if _, err := s.SaveRecord(t.Context(), bob, rec, 1); !errors.Is(err, storage.ErrNotFound) {
			t.Errorf("Bob changes Alice's record, error = %v", err)
		}

		rec.Payload = []byte("секрет Боба")
		save(t, s, bob, rec, 0)

		if got, err := s.Record(t.Context(), alice, rec.ID); err != nil || string(got.Payload) != "секрет Алисы" {
			t.Errorf("Alice's record = %q, %v, want it unchanged", got.Payload, err)
		}
	})
}

func TestRecordNotFound(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dsn string) {
		s := open(t, dsn)
		userID := createUser(t, s, "alice")

		if _, err := s.Record(t.Context(), userID, uuid.NewString()); !errors.Is(err, storage.ErrNotFound) {
			t.Errorf("Record() error = %v, want ErrNotFound", err)
		}
	})
}

// payloads собирает содержимое записей страницы.
func payloads(page storage.Page) []string {
	var got []string
	for _, rec := range page.Records {
		got = append(got, string(rec.Payload))
	}

	return got
}

func TestChanges(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dsn string) {
		s := open(t, dsn)
		userID := createUser(t, s, "alice")

		a, b, c := newRecord("a1"), newRecord("b1"), newRecord("c1")
		for _, rec := range []storage.Record{a, b, c} {
			save(t, s, userID, rec, 0)
		}

		// После правки запись переезжает в конец: она приходит один раз и уже с
		// новым содержимым.
		a.Payload = []byte("a2")
		save(t, s, userID, a, 1)

		tests := []struct {
			name     string
			since    int64
			limit    int
			maxBytes int
			want     []string
			next     int64
			more     bool
		}{
			{name: "всё с начала", limit: 10, maxBytes: 1000, want: []string{"b1", "c1", "a2"}, next: 4},
			{name: "после ревизии", since: 2, limit: 10, maxBytes: 1000, want: []string{"c1", "a2"}, next: 4},
			{name: "ограничение числа", limit: 2, maxBytes: 1000, want: []string{"b1", "c1"}, next: 3, more: true},
			{name: "ровно столько, сколько есть", limit: 3, maxBytes: 1000, want: []string{"b1", "c1", "a2"}, next: 4},
			{name: "ограничение объёма", limit: 10, maxBytes: 3, want: []string{"b1", "c1"}, next: 3, more: true},
			{name: "запись больше объёма", limit: 10, maxBytes: 1, want: []string{"b1"}, next: 2, more: true},
			{name: "изменений нет", since: 4, limit: 10, maxBytes: 1000, next: 4},
			{name: "клиент новее сервера", since: 100, limit: 10, maxBytes: 1000, next: 4},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				page, err := s.Changes(t.Context(), userID, tt.since, tt.limit, tt.maxBytes)
				if err != nil {
					t.Fatalf("Changes() returned error: %v", err)
				}

				if got := payloads(page); !slices.Equal(got, tt.want) {
					t.Errorf("payloads = %q, want %q", got, tt.want)
				}

				if page.NextRevision != tt.next || page.HasMore != tt.more {
					t.Errorf("next revision = %d, more = %v, want %d, %v", page.NextRevision, page.HasMore, tt.next, tt.more)
				}
			})
		}
	})
}

func TestChangesOfUnknownUser(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dsn string) {
		if _, err := open(t, dsn).Changes(t.Context(), uuid.NewString(), 0, 10, 1000); !errors.Is(err, storage.ErrNotFound) {
			t.Errorf("Changes() error = %v, want ErrNotFound", err)
		}
	})
}

func TestChangesIncludeDeletions(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dsn string) {
		s := open(t, dsn)
		userID := createUser(t, s, "alice")

		rec := newRecord("secret")
		save(t, s, userID, rec, 0)
		save(t, s, userID, storage.Record{ID: rec.ID, Deleted: true, UpdatedAt: now}, 1)

		page, err := s.Changes(t.Context(), userID, 1, 10, 1000)
		if err != nil {
			t.Fatalf("Changes() returned error: %v", err)
		}

		if len(page.Records) != 1 || !page.Records[0].Deleted || page.Records[0].ID != rec.ID {
			t.Errorf("Changes() = %+v, want the deletion of %s", page.Records, rec.ID)
		}
	})
}

// Несколько клиентов пишут одновременно, а один всё это время читает изменения.
// Он не должен пропустить ни одного: пропущенное изменение осталось бы
// незамеченным навсегда.
func TestConcurrentChangesAreNotLost(t *testing.T) {
	const (
		writers = 4
		each    = 10
	)

	eachDatabase(t, func(t *testing.T, dsn string) {
		s := open(t, dsn)
		userID := createUser(t, s, "alice")

		var wg sync.WaitGroup
		for w := range writers {
			wg.Go(func() {
				for i := range each {
					if _, err := s.SaveRecord(t.Context(), userID, newRecord(fmt.Sprintf("%d-%d", w, i)), 0); err != nil {
						t.Errorf("SaveRecord() returned error: %v", err)
					}
				}
			})
		}

		written := make(chan struct{})
		go func() {
			wg.Wait()
			close(written)
		}()

		var (
			cursor int64
			seen   []string
		)

		for done := false; !done; {
			select {
			case <-written:
				// Писатели закончили: ещё один проход дочитает остаток.
				done = true
			default:
			}

			for more := true; more; {
				page, err := s.Changes(t.Context(), userID, cursor, 3, 1000)
				if err != nil {
					t.Fatalf("Changes() returned error: %v", err)
				}

				seen = append(seen, payloads(page)...)
				cursor, more = page.NextRevision, page.HasMore
			}
		}

		if len(seen) != writers*each {
			t.Errorf("the reader saw %d changes, want %d: %s", len(seen), writers*each, strings.Join(seen, " "))
		}

		if cursor != writers*each {
			t.Errorf("the last revision is %d, want %d", cursor, writers*each)
		}
	})
}
