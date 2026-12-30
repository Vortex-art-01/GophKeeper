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
	record  func(ctx context.Context, id string) (remote.Record, error)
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

func (p *proxy) Record(ctx context.Context, id string) (remote.Record, error) {
	if p.record != nil {
		return p.record(ctx, id)
	}

	return p.Server.Record(ctx, id)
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

	// Удалённой записи на третьем устройстве и не было, поэтому она не считается.
	third := enter(t, srv, nil)
	if report := third.sync(t); report.Received != 1 {
		t.Errorf("new device sync = %+v, want 1 received", report)
	}

	checkTexts(t, map[string]string{"Заметка": "вторая"}, first, second, third)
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
	d.reopen(t)

	if report := d.sync(t); report.Sent != 1 {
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

	// Запись открыли для правки ещё до того, как клиент узнал о подтверждении. Её
	// содержимое с тех пор не изменилось, поэтому копия не нужна.
	kept.Secret = text("Останется", "новый текст")
	if saved, err := d.Update(kept); err != nil || saved.ID != kept.ID {
		t.Errorf("Update() = %s %q, %v; want the same record", saved.ID, saved.Secret.Name, err)
	}

	d.sync(t)

	second := enter(t, srv, nil)
	second.sync(t)
	checkTexts(t, map[string]string{"Останется": "новый текст"}, d, second)
}

// TestSyncAfterLostConfirmationAndNewChange проверяет, что клиент узнаёт на сервере
// своё прошлое изменение, даже когда запись здесь уже другая.
func TestSyncAfterLostConfirmationAndNewChange(t *testing.T) {
	tests := []struct {
		name     string
		change   func(t *testing.T, d, second *device, id string)
		want     map[string]string
		conflict string
	}{
		{
			name:   "изменена",
			change: func(t *testing.T, d, _ *device, id string) { d.setText(t, id, "третья") },
			want:   map[string]string{"Заметка": "третья"},
		},
		{
			name:   "удалена",
			change: func(t *testing.T, d, _ *device, id string) { d.delete(t, id) },
			want:   map[string]string{},
		},
		{
			name: "изменена и на другом устройстве",
			change: func(t *testing.T, d, second *device, id string) {
				second.sync(t)
				second.setText(t, id, "чужая")
				second.sync(t)
				d.setText(t, id, "третья")
			},
			want:     map[string]string{"Заметка": "чужая", "Заметка (конфликт …)": "третья"},
			conflict: "изменена и здесь, и на другом устройстве",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			srv := servertest.Start(t)
			p := &proxy{}
			d := register(t, srv, through(p))
			second := enter(t, srv, nil)
			rec := d.add(t, text("Заметка", "первая"))

			interrupted := func() {
				t.Helper()

				if _, err := d.Sync(t.Context()); !errors.Is(err, remote.ErrUnavailable) {
					t.Fatalf("Sync() = %v, want ErrUnavailable", err)
				}
			}

			// Первую версию сервер принимает, но ответ теряется.
			p.put = func(ctx context.Context, id string, base int64, payload []byte) (remote.Saved, error) {
				if _, err := p.Server.Put(ctx, id, base, payload); err != nil {
					t.Errorf("server rejected record: %v", err)
				}

				return remote.Saved{}, remote.ErrUnavailable
			}

			interrupted()

			// Вторая до сервера не доходит.
			p.put = func(context.Context, string, int64, []byte) (remote.Saved, error) {
				return remote.Saved{}, remote.ErrUnavailable
			}

			d.setText(t, rec.ID, "вторая")
			interrupted()

			p.put = nil
			tt.change(t, d, second, rec.ID)

			report := d.sync(t)
			if got := strings.Join(report.Conflicts, "\n"); (got == "") != (tt.conflict == "") || !strings.Contains(got, tt.conflict) {
				t.Errorf("conflicts = %q, want %q", got, tt.conflict)
			}

			second.sync(t)
			checkTexts(t, tt.want, d, second)

			if status, err := d.manager.Status(); err != nil || status.Pending != 0 {
				t.Errorf("Status() = %+v, %v; want nothing pending", status, err)
			}
		})
	}
}

func TestSyncAfterLostDeleteConfirmation(t *testing.T) {
	srv := servertest.Start(t)
	p := &proxy{}
	d := register(t, srv, through(p))
	rec := d.add(t, text("Заметка", "текст"))
	restored := d.add(t, text("Передумали удалять", "текст"))
	d.sync(t)
	d.delete(t, rec.ID)
	d.delete(t, restored.ID)

	p.delete = func(ctx context.Context, id string, base int64) (remote.Saved, error) {
		if _, err := p.Server.Delete(ctx, id, base); err != nil {
			t.Errorf("server rejected deletion: %v", err)
		}

		// Ошибка, которая прерывает синхронизацию, возвращается только на последней
		// записи.
		if id == max(rec.ID, restored.ID) {
			return remote.Saved{}, remote.ErrUnavailable
		}

		return remote.Saved{}, remote.ErrRejected
	}

	if _, err := d.Sync(t.Context()); !errors.Is(err, remote.ErrUnavailable) {
		t.Fatalf("Sync() = %v, want ErrUnavailable", err)
	}

	p.delete = nil

	restored.Secret = text("Передумали удалять", "новый текст")
	if _, err := d.Update(restored); err != nil {
		t.Fatalf("Update() returned error: %v", err)
	}

	if report := d.sync(t); len(report.Conflicts) != 0 {
		t.Errorf("own deletions were reported as conflicts: %v", report.Conflicts)
	}

	second := enter(t, srv, nil)
	second.sync(t)
	checkTexts(t, map[string]string{"Передумали удалять": "новый текст"}, d, second)

	if status, err := d.manager.Status(); err != nil || status.Pending != 0 || status.Records != 1 {
		t.Errorf("Status() = %+v, %v; want 1 record and nothing pending", status, err)
	}
}

// TestSyncIgnoresLateResponses проверяет, что ответ сервера, который пришёл, когда
// другой процесс на этом же устройстве уже ушёл вперёд, не отменяет его работу.
func TestSyncIgnoresLateResponses(t *testing.T) {
	tests := []struct {
		name string
		// late задерживает ответ, который идёт через p, и выполняет тем временем
		// действия другого процесса.
		late func(t *testing.T, srv *servertest.Server, p *proxy, other *device, id string)
	}{
		{
			name: "страница изменений",
			late: func(t *testing.T, srv *servertest.Server, p *proxy, other *device, _ string) {
				author := enter(t, srv, nil)
				gone := author.add(t, text("Лишняя", "текст"))
				author.sync(t)

				p.changes = func(ctx context.Context, since int64) (remote.Page, error) {
					p.changes = nil
					page, err := p.Server.Changes(ctx, since)

					other.sync(t)
					other.delete(t, gone.ID)
					other.sync(t)

					// Запись не вернулась бы и благодаря отметке об удалении, а здесь
					// проверяется курсор.
					if err := other.store.Update(func(tx *localstore.Tx) error {
						return tx.DeleteRecord(gone.ID)
					}); err != nil {
						t.Errorf("failed to erase record: %v", err)
					}

					return page, err
				}
			},
		},
		{
			name: "страница изменений, которую запросили до полной сверки",
			late: func(t *testing.T, srv *servertest.Server, p *proxy, other *device, _ string) {
				moveCursor := func(revision int64) {
					if err := other.store.Update(func(tx *localstore.Tx) error {
						return tx.SetCursor(revision)
					}); err != nil {
						t.Errorf("failed to move cursor: %v", err)
					}
				}

				extra := other.add(t, text("Лишняя", "текст"))
				other.sync(t)

				author := enter(t, srv, nil)
				author.sync(t)
				author.delete(t, extra.ID)
				author.sync(t)

				// После восстановления сервер выдаёт ревизии заново. Здесь удаление
				// получило третью, а её это устройство уже видело.
				moveCursor(3)

				p.changes = func(ctx context.Context, since int64) (remote.Page, error) {
					p.changes = nil
					page, err := p.Server.Changes(ctx, since)

					moveCursor(0)

					return page, err
				}
			},
		},
		{
			name: "подтверждение",
			late: func(t *testing.T, _ *servertest.Server, p *proxy, other *device, id string) {
				other.setText(t, id, "вторая")

				p.put = func(ctx context.Context, id string, base int64, payload []byte) (remote.Saved, error) {
					p.put = nil
					saved, err := p.Server.Put(ctx, id, base, payload)

					other.sync(t)
					other.setText(t, id, "третья")
					other.sync(t)

					return saved, err
				}
			},
		},
		{
			name: "версия записи, с которой возник конфликт",
			late: func(t *testing.T, srv *servertest.Server, p *proxy, other *device, id string) {
				second := enter(t, srv, nil)
				second.sync(t)
				second.delete(t, id)
				second.sync(t)
				other.setText(t, id, "вторая")

				p.record = func(ctx context.Context, id string) (remote.Record, error) {
					p.record = nil
					current, err := p.Server.Record(ctx, id)

					// Конфликт разрешает другой процесс, он же о нём и сообщает.
					if report := other.sync(t); len(report.Conflicts) != 1 {
						t.Errorf("Sync() = %+v, want 1 conflict", report)
					}

					return current, err
				}
			},
		},
		{
			name: "известие о восстановлении сервера",
			late: func(t *testing.T, _ *servertest.Server, p *proxy, other *device, id string) {
				p.changes = func(context.Context, int64) (remote.Page, error) {
					p.changes = nil

					other.setText(t, id, "вторая")
					other.sync(t)
					other.setText(t, id, "третья")

					return remote.Page{}, nil
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			srv := servertest.Start(t)
			p := &proxy{}
			d := register(t, srv, through(p))
			rec := d.add(t, text("Заметка", "первая"))
			d.sync(t)

			other := d.another(t)
			tt.late(t, srv, p, other, rec.ID)

			if report := d.sync(t); len(report.Conflicts) != 0 {
				t.Errorf("Sync() with a late response reported conflicts: %v", report.Conflicts)
			}

			other.setText(t, rec.ID, "последняя")

			if report := other.sync(t); len(report.Conflicts) != 0 {
				t.Errorf("Sync() after a late response reported conflicts: %v", report.Conflicts)
			}

			checkTexts(t, map[string]string{"Заметка": "последняя"}, d, other)
		})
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
// резервной копии данные клиента не теряются и снова оказываются на сервере, а
// записи, удаление которых сервер подтвердил, не возвращаются.
func TestSyncAfterServerRestore(t *testing.T) {
	srv := servertest.Start(t)
	d := register(t, srv, nil)
	d.add(t, text("Старая", "первая"))
	changed := d.add(t, text("Изменённая", "до копии"))
	gone := d.add(t, text("Удалённая", "до копии"))
	changedAndGone := d.add(t, text("Изменённая и удалённая", "до копии"))
	goneBefore := d.add(t, text("Удалённая до копии", "до копии"))
	needed := d.add(t, text("Удалённая, но нужная", "до копии"))
	d.sync(t)
	d.delete(t, goneBefore.ID)
	d.sync(t)

	second := enter(t, srv, nil)
	second.sync(t)

	restore := backup(t, srv)

	d.reopen(t)
	d.setText(t, changed.ID, "после копии")
	d.setText(t, changedAndGone.ID, "после копии")
	d.add(t, text("Новая", "вторая"))
	d.sync(t)

	for _, rec := range []vault.Record{gone, changedAndGone, needed} {
		d.delete(t, rec.ID)
	}

	d.sync(t)
	restore()

	// Второе устройство об этих удалениях не знает и меняет одну из записей.
	second.reopen(t)
	second.setText(t, needed.ID, "после восстановления")
	second.sync(t)

	d.reopen(t)

	if report := d.sync(t); len(report.Conflicts) != 1 {
		t.Errorf("Sync() = %+v, want 1 conflict", report)
	}

	second.sync(t)

	third := enter(t, srv, nil)
	third.sync(t)
	checkTexts(t, map[string]string{
		"Старая":     "первая",
		"Новая":      "вторая",
		"Изменённая": "до копии",
		"Изменённая (конфликт …)": "после копии",
		"Удалённая, но нужная":    "после восстановления",
	}, d, second, third)
}

// TestDeletionAfterServerRestore проверяет, что удаление повторит любое устройство,
// которое о нём знает, даже если самой записи на нём никогда не было.
func TestDeletionAfterServerRestore(t *testing.T) {
	srv := servertest.Start(t)
	d := register(t, srv, nil)
	rec := d.add(t, text("Заметка", "текст"))
	d.sync(t)

	restore := backup(t, srv)

	d.reopen(t)
	d.delete(t, rec.ID)
	d.sync(t)

	second := enter(t, srv, nil)
	second.sync(t)
	restore()

	second.reopen(t)

	if report := second.sync(t); report.Received != 0 || report.Sent != 1 || len(report.Conflicts) != 0 {
		t.Errorf("Sync() = %+v, want only 1 sent", report)
	}

	third := enter(t, srv, nil)
	third.sync(t)
	checkTexts(t, map[string]string{}, second, third)
}

// backup запоминает состояние базы сервера и возвращает функцию, которая
// восстанавливает её из этой копии.
func backup(t *testing.T, srv *servertest.Server) (restore func()) {
	t.Helper()

	srv.Stop()
	copyFile(t, srv.Database, srv.Database+".bak")
	srv.Restart(t)

	return func() {
		t.Helper()

		srv.Stop()

		for _, suffix := range []string{"-wal", "-shm"} {
			if err := os.Remove(srv.Database + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Fatal(err)
			}
		}

		copyFile(t, srv.Database+".bak", srv.Database)
		srv.Restart(t)
	}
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
