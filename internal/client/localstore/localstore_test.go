package localstore_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/Vortex-art-01/GophKeeper/internal/client/localstore"
	"github.com/Vortex-art-01/GophKeeper/internal/vaultcrypto"
)

var errAbort = errors.New("abort")

// allow разрешает удалить данные, какими бы они ни были.
func allow(*localstore.Tx) error { return nil }

func update(t *testing.T, store *localstore.Store, fn func(tx *localstore.Tx) error) {
	t.Helper()

	if err := store.Update(fn); err != nil {
		t.Fatalf("Update() returned error: %v", err)
	}
}

func view(t *testing.T, store *localstore.Store, fn func(tx *localstore.Tx) error) {
	t.Helper()

	if err := store.View(fn); err != nil {
		t.Fatalf("View() returned error: %v", err)
	}
}

func TestAccountRoundTrip(t *testing.T) {
	store := localstore.New(filepath.Join(t.TempDir(), "nested", "dir"))
	want := localstore.Account{
		Login:      "alice",
		Server:     "localhost:3200",
		CACert:     []byte("pem"),
		Insecure:   true,
		KDF:        vaultcrypto.NewKDFParams(),
		WrappedKey: []byte{1, 2, 3},
		Token:      "token",
	}

	update(t, store, func(tx *localstore.Tx) error {
		if _, err := tx.Account(); !errors.Is(err, localstore.ErrNoAccount) {
			t.Errorf("Account() before SetAccount() = %v, want ErrNoAccount", err)
		}

		return tx.SetAccount(want)
	})

	view(t, store, func(tx *localstore.Tx) error {
		got, err := tx.Account()
		if !reflect.DeepEqual(got, want) {
			t.Errorf("Account() = %+v, want %+v", got, want)
		}

		return err
	})
}

func TestViewWithoutFile(t *testing.T) {
	store := localstore.New(filepath.Join(t.TempDir(), "missing"))

	err := store.View(func(*localstore.Tx) error {
		t.Error("function was called without a file")

		return nil
	})
	if !errors.Is(err, localstore.ErrNoAccount) {
		t.Errorf("View() = %v, want ErrNoAccount", err)
	}

	if _, err := os.Stat(filepath.Dir(store.Path())); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("reading must not create the data directory, Stat() = %v", err)
	}
}

func TestCursor(t *testing.T) {
	store := localstore.New(t.TempDir())

	update(t, store, func(tx *localstore.Tx) error {
		if got := tx.Cursor(); got != 0 {
			t.Errorf("initial cursor = %d, want 0", got)
		}

		return tx.SetCursor(42)
	})

	view(t, store, func(tx *localstore.Tx) error {
		if got := tx.Cursor(); got != 42 {
			t.Errorf("cursor = %d, want 42", got)
		}

		return nil
	})
}

func TestRecords(t *testing.T) {
	store := localstore.New(t.TempDir())
	first := localstore.Record{
		ID: "a", Revision: 7, Version: 1, Dirty: true,
		UpdatedAt: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC), Payload: []byte("one"),
	}
	second := localstore.Record{ID: "b", Deleted: true, Version: 2, Payload: []byte("two")}

	update(t, store, func(tx *localstore.Tx) error {
		return errors.Join(tx.PutRecord(second), tx.PutRecord(first))
	})

	view(t, store, func(tx *localstore.Tx) error {
		got, err := tx.Record("a")
		if !reflect.DeepEqual(got, first) {
			t.Errorf("Record() = %+v, want %+v", got, first)
		}

		var all []localstore.Record

		for rec, err := range tx.Records() {
			if err != nil {
				return err
			}

			rec.Payload = bytes.Clone(rec.Payload)
			all = append(all, rec)
		}

		if want := []localstore.Record{first, second}; !reflect.DeepEqual(all, want) {
			t.Errorf("Records() = %+v, want %+v", all, want)
		}

		for range tx.Records() {
			break // досрочный выход из перебора не должен ничего ломать
		}

		return err
	})

	update(t, store, func(tx *localstore.Tx) error {
		// Запись без содержимого меняет только служебные поля.
		if err := tx.PutRecord(localstore.Record{ID: "a", Revision: 8, Version: 1}); err != nil {
			return err
		}

		got, err := tx.Record("a")
		if got.Revision != 8 || got.Dirty || string(got.Payload) != "one" {
			t.Errorf("record after metadata update = %+v", got)
		}

		return errors.Join(err, tx.DeleteRecord("b"), tx.DeleteRecord("missing"))
	})

	view(t, store, func(tx *localstore.Tx) error {
		if _, err := tx.Record("b"); !errors.Is(err, localstore.ErrNotFound) {
			t.Errorf("Record() of deleted record = %v, want ErrNotFound", err)
		}

		return nil
	})
}

func TestNextVersionIsUnique(t *testing.T) {
	store := localstore.New(t.TempDir())
	seen := make(map[uint64]bool)

	for range 3 {
		update(t, store, func(tx *localstore.Tx) error {
			version, err := tx.NextVersion()
			if seen[version] {
				t.Errorf("version %d was issued twice", version)
			}

			seen[version] = true

			return err
		})
	}
}

func TestUpdateRollsBackOnError(t *testing.T) {
	store := localstore.New(t.TempDir())

	err := store.Update(func(tx *localstore.Tx) error {
		if err := tx.SetCursor(5); err != nil {
			return err
		}

		return errAbort
	})
	if !errors.Is(err, errAbort) {
		t.Fatalf("Update() = %v, want %v", err, errAbort)
	}

	// Файл уже есть, но записать в него ничего не успели.
	view(t, store, func(tx *localstore.Tx) error {
		if got := tx.Cursor(); got != 0 {
			t.Errorf("cursor = %d after rollback, want 0", got)
		}

		if _, err := tx.Account(); !errors.Is(err, localstore.ErrNoAccount) {
			t.Errorf("Account() = %v, want ErrNoAccount", err)
		}

		for range tx.Records() {
			t.Error("Records() returned a record from an empty file")
		}

		return nil
	})
}

func TestRemove(t *testing.T) {
	store := localstore.New(t.TempDir())

	if err := store.Remove(allow); !errors.Is(err, localstore.ErrNoAccount) {
		t.Errorf("Remove() without a file = %v, want ErrNoAccount", err)
	}

	if files, err := os.ReadDir(filepath.Dir(store.Path())); err != nil || len(files) != 0 {
		t.Errorf("Remove() without a file created %v, %v", files, err)
	}

	update(t, store, func(tx *localstore.Tx) error { return tx.SetCursor(1) })

	err := store.Remove(func(tx *localstore.Tx) error {
		if got := tx.Cursor(); got != 1 {
			t.Errorf("cursor = %d, want 1", got)
		}

		return errAbort
	})
	if !errors.Is(err, errAbort) {
		t.Errorf("Remove() with a failed check = %v, want %v", err, errAbort)
	}

	if _, err := os.Stat(store.Path()); err != nil {
		t.Errorf("file disappeared although the check failed: %v", err)
	}

	if err := store.Remove(allow); err != nil {
		t.Errorf("Remove() returned error: %v", err)
	}

	if _, err := os.Stat(store.Path()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("file still exists, Stat() = %v", err)
	}
}

// TestRemoveKeepsLateChange проверяет, что изменение, которое другой процесс начал
// сохранять между проверкой и удалением, не пропадает вместе с файлом.
func TestRemoveKeepsLateChange(t *testing.T) {
	store := localstore.New(t.TempDir())
	update(t, store, func(tx *localstore.Tx) error { return tx.SetCursor(1) })

	saved := make(chan error, 1)

	err := store.Remove(func(*localstore.Tx) error {
		go func() {
			saved <- store.Update(func(tx *localstore.Tx) error {
				return tx.PutRecord(localstore.Record{ID: "late"})
			})
		}()

		// Без блокировки этого времени хватило бы, чтобы открыть прежний файл.
		select {
		case err := <-saved:
			t.Errorf("Update() during the check = %v, want it to wait", err)
		case <-time.After(200 * time.Millisecond):
		}

		return nil
	})
	if err != nil {
		t.Fatalf("Remove() returned error: %v", err)
	}

	if err := <-saved; err != nil {
		t.Fatalf("Update() returned error: %v", err)
	}

	view(t, store, func(tx *localstore.Tx) error {
		if got := tx.Cursor(); got != 0 {
			t.Errorf("cursor = %d, want the old data to be removed", got)
		}

		_, err := tx.Record("late")

		return err
	})
}

func TestOpenErrors(t *testing.T) {
	t.Run("вместо файла мусор", func(t *testing.T) {
		store := localstore.New(t.TempDir())
		if err := os.WriteFile(store.Path(), bytes.Repeat([]byte("garbage"), 10_000), 0o600); err != nil {
			t.Fatal(err)
		}

		if err := store.View(func(*localstore.Tx) error { return nil }); err == nil {
			t.Error("View() of a damaged file succeeded")
		}

		if err := store.Update(func(*localstore.Tx) error { return nil }); err == nil {
			t.Error("Update() of a damaged file succeeded")
		}
	})

	t.Run("вместо каталога файл", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "file")
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}

		if err := localstore.New(path).Update(func(*localstore.Tx) error { return nil }); err == nil {
			t.Error("Update() succeeded although the directory cannot be created")
		}
	})

	t.Run("вместо файла каталог", func(t *testing.T) {
		store := localstore.New(t.TempDir())
		if err := os.MkdirAll(filepath.Join(store.Path(), "child"), 0o700); err != nil {
			t.Fatal(err)
		}

		if err := store.Remove(allow); err == nil {
			t.Error("Remove() of a non-empty directory succeeded")
		}
	})

	t.Run("вместо файла блокировки каталог", func(t *testing.T) {
		store := localstore.New(t.TempDir())
		if err := os.Mkdir(filepath.Join(filepath.Dir(store.Path()), "vault.lock"), 0o700); err != nil {
			t.Fatal(err)
		}

		if err := store.Update(func(*localstore.Tx) error { return nil }); err == nil {
			t.Error("Update() succeeded although the lock file cannot be opened")
		}
	})
}
