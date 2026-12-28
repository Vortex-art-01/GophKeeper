package vault_test

import (
	"context"
	"errors"
	"io"
	"maps"
	"os"
	"strings"
	"testing"

	"github.com/Vortex-art-01/GophKeeper/internal/client/localstore"
	"github.com/Vortex-art-01/GophKeeper/internal/client/remote"
	"github.com/Vortex-art-01/GophKeeper/internal/client/vault"
	"github.com/Vortex-art-01/GophKeeper/internal/server/servertest"
)

// proxy — соединение с настоящим сервером, в которое тест может вмешаться.
type proxy struct {
	vault.Server

	put     func(ctx context.Context, id string, base int64, payload []byte) (remote.Saved, error)
	delete  func(ctx context.Context, id string, base int64) (remote.Saved, error)
	changes func(ctx context.Context, since int64) (remote.Page, error)
}

func (p *proxy) Put(ctx context.Context, id string, base int64, payload []byte) (remote.Saved, error) {
	if p.put != nil {
		return p.put(ctx, id, base, payload)
	}

	return p.Server.Put(ctx, id, base, payload)
}

func (p *proxy) Delete(ctx context.Context, id string, base int64) (remote.Saved, error) {
	if p.delete != nil {
		return p.delete(ctx, id, base)
	}

	return p.Server.Delete(ctx, id, base)
}

func (p *proxy) Changes(ctx context.Context, since int64) (remote.Page, error) {
	if p.changes != nil {
		return p.changes(ctx, since)
	}

	return p.Server.Changes(ctx, since)
}

// through возвращает функцию подключения, все соединения которой идут через p.
func through(p *proxy) vault.Dialer {
	return func(opts remote.Options) (vault.Server, error) {
		client, err := remote.Dial(opts)
		if err != nil {
			return nil, err
		}

		p.Server = client

		return p, nil
	}
}

// checkTexts проверяет, что на обоих устройствах после синхронизации одни и те же
// записи. Время в названиях копий заменяется многоточием.
func checkTexts(t *testing.T, want map[string]string, devices ...*device) {
	t.Helper()

	for i, d := range devices {
		got := make(map[string]string)

		for name, content := range d.texts(t) {
			if base, _, found := strings.Cut(name, " (конфликт "); found {
				name = base + " (конфликт …)"
			}

			got[name] = content
		}

		if !maps.Equal(got, want) {
			t.Errorf("device %d has %v, want %v", i+1, got, want)
		}
	}
}

func TestSyncDeliversChanges(t *testing.T) {
	srv := servertest.Start(t)
	first := register(t, srv, nil)
	rec := first.add(t, text("Заметка", "первая"))
	first.add(t, text("Лишняя", "текст"))
	first.sync(t)

	second := enter(t, srv, nil)
	second.sync(t)
	second.setText(t, rec.ID, "вторая")

	extra, err := second.Find("Лишняя")
	if err != nil {
		t.Fatalf("Find() returned error: %v", err)
	}

	second.delete(t, extra.ID)

	if report := second.sync(t); report.Sent != 2 || report.Received != 0 || len(report.Conflicts) != 0 {
		t.Errorf("second device sync = %+v, want 2 sent", report)
	}

	if report := first.sync(t); report.Received != 2 || report.Sent != 0 || len(report.Conflicts) != 0 {
		t.Errorf("first device sync = %+v, want 2 received", report)
	}

	checkTexts(t, map[string]string{"Заметка": "вторая"}, first, second)
}

func TestSyncResolvesConflicts(t *testing.T) {
	tests := []struct {
		name string
		// Первое устройство меняет запись и отправляет изменение раньше второго.
		first, second func(t *testing.T, d *device, id string)
		want          map[string]string
		conflict      string
	}{
		{
			name:     "изменена на обоих устройствах",
			first:    func(t *testing.T, d *device, id string) { d.setText(t, id, "версия 1") },
			second:   func(t *testing.T, d *device, id string) { d.setText(t, id, "версия 2") },
			want:     map[string]string{"Заметка": "версия 1", "Заметка (конфликт …)": "версия 2"},
			conflict: "изменена и здесь, и на другом устройстве",
		},
		{
			name:   "изменена одинаково",
			first:  func(t *testing.T, d *device, id string) { d.setText(t, id, "версия 1") },
			second: func(t *testing.T, d *device, id string) { d.setText(t, id, "версия 1") },
			want:   map[string]string{"Заметка": "версия 1"},
		},
		{
			name:     "изменена, а потом удалена на другом устройстве",
			first:    func(t *testing.T, d *device, id string) { d.setText(t, id, "версия 1") },
			second:   func(t *testing.T, d *device, id string) { d.delete(t, id) },
			want:     map[string]string{"Заметка": "версия 1"},
			conflict: "удалена здесь, но изменена на другом устройстве",
		},
		{
			name:     "удалена, а потом изменена на другом устройстве",
			first:    func(t *testing.T, d *device, id string) { d.delete(t, id) },
			second:   func(t *testing.T, d *device, id string) { d.setText(t, id, "версия 2") },
			want:     map[string]string{"Заметка": "версия 2"},
			conflict: "удалена на другом устройстве, но изменена здесь",
		},
		{
			name:   "удалена на обоих устройствах",
			first:  func(t *testing.T, d *device, id string) { d.delete(t, id) },
			second: func(t *testing.T, d *device, id string) { d.delete(t, id) },
			want:   map[string]string{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			srv := servertest.Start(t)
			first := register(t, srv, nil)
			id := first.add(t, text("Заметка", "исходная")).ID
			first.sync(t)

			second := enter(t, srv, nil)
			second.sync(t)

			tt.first(t, first, id)
			tt.second(t, second, id)

			if report := first.sync(t); len(report.Conflicts) != 0 {
				t.Errorf("first device reported conflicts: %v", report.Conflicts)
			}

			report := second.sync(t)
			if got := strings.Join(report.Conflicts, "\n"); (got == "") != (tt.conflict == "") || !strings.Contains(got, tt.conflict) {
				t.Errorf("conflicts = %q, want %q", got, tt.conflict)
			}

			first.sync(t)
			checkTexts(t, tt.want, first, second)

			for _, d := range []*device{first, second} {
				if status, err := d.manager.Status(); err != nil || status.Pending != 0 {
					t.Errorf("Status() = %+v, %v; want nothing pending", status, err)
				}
			}
		})
	}
}

func TestSyncOffline(t *testing.T) {
	srv := servertest.Start(t)
	d := register(t, srv, nil)
	srv.Stop()
	d.add(t, text("Заметка", "текст"))

	if _, err := d.Sync(t.Context()); !errors.Is(err, remote.ErrUnavailable) {
		t.Errorf("Sync() without server = %v, want ErrUnavailable", err)
	}

	canceled, cancel := context.WithCancel(t.Context())
	cancel()

	if _, err := d.Sync(canceled); !errors.Is(err, context.Canceled) {
		t.Errorf("Sync() with canceled context = %v, want context.Canceled", err)
	}

	srv.Restart(t)

	// Новый процесс клиента не ждёт паузы между попытками соединения.
	v, err := d.manager.Unlock([]byte(password))
	if err != nil {
		t.Fatalf("Unlock() returned error: %v", err)
	}

	if report := d.opened(t, v).sync(t); report.Sent != 1 {
		t.Errorf("Sync() after reconnect = %+v, want 1 sent", report)
	}
}

// TestSyncAfterLostConfirmation проверяет случай, когда сервер выполнил запрос, но
// ответ до клиента не дошёл.
func TestSyncAfterLostConfirmation(t *testing.T) {
	srv := servertest.Start(t)
	p := &proxy{}
	d := register(t, srv, through(p))
	kept := d.add(t, text("Останется", "текст"))
	gone := d.add(t, text("Удалится", "текст"))

	p.put = func(ctx context.Context, id string, base int64, payload []byte) (remote.Saved, error) {
		if _, err := p.Server.Put(ctx, id, base, payload); err != nil {
			t.Errorf("server rejected record: %v", err)
		}

		if id == kept.ID || id == gone.ID {
			// Записи отправляются по порядку идентификаторов, поэтому ошибка,
			// которая прерывает синхронизацию, возвращается только на последней.
			if id == max(kept.ID, gone.ID) {
				return remote.Saved{}, remote.ErrUnavailable
			}
		}

		return remote.Saved{}, remote.ErrRejected
	}

	if _, err := d.Sync(t.Context()); !errors.Is(err, remote.ErrUnavailable) {
		t.Fatalf("Sync() = %v, want ErrUnavailable", err)
	}

	p.put = nil
	d.delete(t, gone.ID)

	if report := d.sync(t); len(report.Conflicts) != 0 {
		t.Errorf("own changes were reported as conflicts: %v", report.Conflicts)
	}

	second := enter(t, srv, nil)
	second.sync(t)
	checkTexts(t, map[string]string{"Останется": "текст"}, d, second)
}

func TestSyncAfterLostDeleteConfirmation(t *testing.T) {
	srv := servertest.Start(t)
	p := &proxy{}
	d := register(t, srv, through(p))
	rec := d.add(t, text("Заметка", "текст"))
	d.sync(t)
	d.delete(t, rec.ID)

	p.delete = func(ctx context.Context, id string, base int64) (remote.Saved, error) {
		if _, err := p.Server.Delete(ctx, id, base); err != nil {
			t.Errorf("server rejected deletion: %v", err)
		}

		return remote.Saved{}, remote.ErrUnavailable
	}

	if _, err := d.Sync(t.Context()); !errors.Is(err, remote.ErrUnavailable) {
		t.Fatalf("Sync() = %v, want ErrUnavailable", err)
	}

	p.delete = nil

	if report := d.sync(t); len(report.Conflicts) != 0 {
		t.Errorf("own deletion was reported as a conflict: %v", report.Conflicts)
	}

	if status, err := d.manager.Status(); err != nil || status.Pending != 0 || status.Records != 0 {
		t.Errorf("Status() = %+v, %v; want nothing left", status, err)
	}
}

// TestSyncRejectedRecord проверяет, что одна отклонённая запись не мешает
// отправить остальные.
func TestSyncRejectedRecord(t *testing.T) {
	srv := servertest.Start(t)
	p := &proxy{}
	d := register(t, srv, through(p))
	rejected := d.add(t, text("Плохая", "текст"))

	for _, name := range []string{"Первая", "Вторая", "Третья"} {
		d.add(t, text(name, "текст"))
	}

	p.put = func(ctx context.Context, id string, base int64, payload []byte) (remote.Saved, error) {
		if id == rejected.ID {
			return remote.Saved{}, remote.ErrRejected
		}

		return p.Server.Put(ctx, id, base, payload)
	}

	report, err := d.Sync(t.Context())
	if !errors.Is(err, remote.ErrRejected) || !strings.Contains(err.Error(), "«Плохая»") {
		t.Errorf("Sync() = %v, want ErrRejected with the record name", err)
	}

	if report.Sent != 3 {
		t.Errorf("sent %d records, want 3", report.Sent)
	}

	if !d.get(t, rejected.ID).Pending {
		t.Error("rejected record is not pending any more")
	}
}

// TestSyncGivesUpOnEndlessConflict проверяет, что клиент не отправляет одну запись
// бесконечно.
func TestSyncGivesUpOnEndlessConflict(t *testing.T) {
	srv := servertest.Start(t)
	p := &proxy{}
	d := register(t, srv, through(p))
	d.add(t, text("Заметка", "текст"))

	attempts := 0
	p.put = func(context.Context, string, int64, []byte) (remote.Saved, error) {
		attempts++

		return remote.Saved{}, remote.ErrNotFound
	}

	if _, err := d.Sync(t.Context()); !errors.Is(err, remote.ErrConflict) {
		t.Errorf("Sync() = %v, want ErrConflict", err)
	}

	if attempts == 0 || attempts > 10 {
		t.Errorf("client made %d attempts", attempts)
	}
}

func TestSyncRejectsNonsense(t *testing.T) {
	srv := servertest.Start(t)
	p := &proxy{}
	d := register(t, srv, through(p))

	for _, page := range []remote.Page{{NextRevision: -1}, {HasMore: true}} {
		p.changes = func(context.Context, int64) (remote.Page, error) { return page, nil }

		if _, err := d.Sync(t.Context()); err == nil {
			t.Errorf("Sync() accepted page %+v", page)
		}
	}
}

// TestSyncKeepsChangeMadeMeanwhile проверяет, что изменение, сделанное во время
// отправки прошлого, не теряется.
func TestSyncKeepsChangeMadeMeanwhile(t *testing.T) {
	srv := servertest.Start(t)
	p := &proxy{}
	d := register(t, srv, through(p))
	rec := d.add(t, text("Заметка", "первая"))

	p.put = func(ctx context.Context, id string, base int64, payload []byte) (remote.Saved, error) {
		p.put = nil
		d.setText(t, rec.ID, "вторая")

		return p.Server.Put(ctx, id, base, payload)
	}

	d.sync(t)

	if !d.get(t, rec.ID).Pending {
		t.Error("newer change was marked as sent")
	}

	if report := d.sync(t); report.Sent != 1 || len(report.Conflicts) != 0 {
		t.Errorf("next sync = %+v, want 1 sent without conflicts", report)
	}

	second := enter(t, srv, nil)
	second.sync(t)
	checkTexts(t, map[string]string{"Заметка": "вторая"}, d, second)
}

// TestSyncReopensSession проверяет, что после окончания сессии клиент входит
// заново сам.
func TestSyncReopensSession(t *testing.T) {
	srv := servertest.Start(t)
	d := register(t, srv, nil)
	d.add(t, text("Заметка", "текст"))

	setToken := func(token string) {
		err := d.store.Update(func(tx *localstore.Tx) error {
			account, err := tx.Account()
			if err != nil {
				return err
			}

			account.Token = token

			return tx.SetAccount(account)
		})
		if err != nil {
			t.Fatalf("failed to change token: %v", err)
		}
	}

	setToken("expired")

	v, err := d.manager.Unlock([]byte(password))
	if err != nil {
		t.Fatalf("Unlock() returned error: %v", err)
	}

	if report := d.opened(t, v).sync(t); report.Sent != 1 {
		t.Errorf("Sync() = %+v, want 1 sent", report)
	}

	err = d.store.View(func(tx *localstore.Tx) error {
		account, err := tx.Account()
		if account.Token == "expired" || account.Token == "" {
			t.Errorf("new token was not saved, token = %q", account.Token)
		}

		return err
	})
	if err != nil {
		t.Fatalf("failed to read token: %v", err)
	}
}

// TestSyncAfterServerRestore проверяет, что после восстановления сервера из
// резервной копии данные клиента не теряются и снова оказываются на сервере.
func TestSyncAfterServerRestore(t *testing.T) {
	srv := servertest.Start(t)
	d := register(t, srv, nil)
	d.add(t, text("Старая", "первая"))
	changed := d.add(t, text("Изменённая", "до копии"))
	d.sync(t)

	srv.Stop()
	copyFile(t, srv.Database, srv.Database+".bak")
	srv.Restart(t)

	reopen := func() {
		v, err := d.manager.Unlock([]byte(password))
		if err != nil {
			t.Fatalf("Unlock() returned error: %v", err)
		}

		d.opened(t, v)
	}

	reopen()
	d.setText(t, changed.ID, "после копии")
	d.add(t, text("Новая", "вторая"))
	d.sync(t)

	srv.Stop()

	for _, suffix := range []string{"-wal", "-shm"} {
		if err := os.Remove(srv.Database + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
	}

	copyFile(t, srv.Database+".bak", srv.Database)
	srv.Restart(t)
	reopen()

	if report := d.sync(t); len(report.Conflicts) != 1 {
		t.Errorf("Sync() = %+v, want 1 conflict", report)
	}

	second := enter(t, srv, nil)
	second.sync(t)
	checkTexts(t, map[string]string{
		"Старая":     "первая",
		"Новая":      "вторая",
		"Изменённая": "до копии",
		"Изменённая (конфликт …)": "после копии",
	}, d, second)
}

func copyFile(t *testing.T, from, to string) {
	t.Helper()

	src, err := os.Open(from)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()

	dst, err := os.Create(to)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := io.Copy(dst, src); err != nil {
		t.Fatal(err)
	}

	if err := dst.Close(); err != nil {
		t.Fatal(err)
	}
}
