package localstore

import (
	"errors"
	"testing"
	"time"
)

// TestDamagedValues проверяет, что испорченные значения дают ошибку, а не
// молча превращаются в пустые.
func TestDamagedValues(t *testing.T) {
	store := New(t.TempDir())

	err := store.Update(func(tx *Tx) error {
		if err := tx.tx.Bucket(metaBucket).Put(accountKey, []byte("{")); err != nil {
			return err
		}

		return tx.tx.Bucket(recordsBucket).Put([]byte("id"), []byte("{"))
	})
	if err != nil {
		t.Fatalf("failed to write damaged values: %v", err)
	}

	err = store.View(func(tx *Tx) error {
		if _, err := tx.Account(); err == nil {
			t.Error("Account() ignored damaged value")
		}

		if _, err := tx.Record("id"); err == nil {
			t.Error("Record() ignored damaged value")
		}

		for _, err := range tx.Records() {
			if err == nil {
				t.Error("Records() ignored damaged value")
			}
		}

		return nil
	})
	if err != nil {
		t.Fatalf("View() returned error: %v", err)
	}
}

// TestBusyFile проверяет, что файл, который занят другим процессом, клиент ждёт не
// бесконечно.
func TestBusyFile(t *testing.T) {
	store := New(t.TempDir())
	store.timeout = 100 * time.Millisecond

	err := store.Update(func(*Tx) error {
		for name, access := range map[string]func(func(*Tx) error) error{
			"View":   store.View,
			"Update": store.Update,
			"Remove": store.Remove,
		} {
			if err := access(func(*Tx) error { return nil }); !errors.Is(err, ErrBusy) {
				t.Errorf("%s() while the file is being changed = %v, want ErrBusy", name, err)
			}
		}

		return nil
	})
	if err != nil {
		t.Fatalf("Update() returned error: %v", err)
	}
}
