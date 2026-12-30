package vault_test

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/Vortex-art-01/GophKeeper/internal/client/localstore"
	"github.com/Vortex-art-01/GophKeeper/internal/client/remote"
	"github.com/Vortex-art-01/GophKeeper/internal/client/vault"
	"github.com/Vortex-art-01/GophKeeper/internal/protocol"
	"github.com/Vortex-art-01/GophKeeper/internal/secret"
	"github.com/Vortex-art-01/GophKeeper/internal/server/servertest"
)

const (
	login    = "alice"
	password = "correct horse battery staple"
)

// device — устройство пользователя: своё локальное хранилище и свой вход.
type device struct {
	*vault.Vault

	manager *vault.Manager
	store   *localstore.Store
}

func options(srv *servertest.Server) remote.Options {
	return remote.Options{Address: srv.Address, Insecure: true}
}

// register создаёт учётную запись с нового устройства.
func register(t *testing.T, srv *servertest.Server, dial vault.Dialer) *device {
	t.Helper()

	d := newDevice(t, dial)

	v, err := d.manager.Register(t.Context(), options(srv), login, []byte(password))
	if err != nil {
		t.Fatalf("Register() returned error: %v", err)
	}

	return d.opened(t, v)
}

// enter входит в существующую учётную запись с нового устройства.
func enter(t *testing.T, srv *servertest.Server, dial vault.Dialer) *device {
	t.Helper()

	d := newDevice(t, dial)

	v, err := d.manager.Login(t.Context(), options(srv), login, []byte(password))
	if err != nil {
		t.Fatalf("Login() returned error: %v", err)
	}

	return d.opened(t, v)
}

func newDevice(t *testing.T, dial vault.Dialer) *device {
	t.Helper()

	store := localstore.New(t.TempDir())

	return &device{store: store, manager: vault.NewManager(store, dial)}
}

func (d *device) opened(t *testing.T, v *vault.Vault) *device {
	t.Helper()
	t.Cleanup(func() { v.Close() })

	d.Vault = v

	return d
}

// reopen открывает хранилище заново. Новый процесс клиента не ждёт паузы между
// попытками соединения с сервером.
func (d *device) reopen(t *testing.T) {
	t.Helper()

	v, err := d.manager.Unlock([]byte(password))
	if err != nil {
		t.Fatalf("Unlock() returned error: %v", err)
	}

	d.opened(t, v)
}

// another возвращает то же устройство, хранилище которого открыл другой процесс.
func (d *device) another(t *testing.T) *device {
	t.Helper()

	other := &device{store: d.store, manager: vault.NewManager(d.store, nil)}
	other.reopen(t)

	return other
}

func (d *device) sync(t *testing.T) vault.Report {
	t.Helper()

	report, err := d.Sync(t.Context())
	if err != nil {
		t.Fatalf("Sync() returned error: %v", err)
	}

	return report
}

func (d *device) add(t *testing.T, content secret.Secret) vault.Record {
	t.Helper()

	rec, err := d.Add(content)
	if err != nil {
		t.Fatalf("Add(%q) returned error: %v", content.Name, err)
	}

	return rec
}

func (d *device) get(t *testing.T, id string) vault.Record {
	t.Helper()

	rec, err := d.Get(id)
	if err != nil {
		t.Fatalf("Get(%q) returned error: %v", id, err)
	}

	return rec
}

// setText меняет текст записи.
func (d *device) setText(t *testing.T, id, content string) vault.Record {
	t.Helper()

	rec := d.get(t, id)
	rec.Secret = text(rec.Secret.Name, content)

	updated, err := d.Update(rec)
	if err != nil {
		t.Fatalf("Update() returned error: %v", err)
	}

	return updated
}

func (d *device) delete(t *testing.T, id string) {
	t.Helper()

	if err := d.Delete(id); err != nil {
		t.Fatalf("Delete(%q) returned error: %v", id, err)
	}
}

// texts возвращает содержимое всех текстовых записей по названиям.
func (d *device) texts(t *testing.T) map[string]string {
	t.Helper()

	items, err := d.List()
	if err != nil {
		t.Fatalf("List() returned error: %v", err)
	}

	texts := make(map[string]string, len(items))
	for _, item := range items {
		texts[item.Name] = d.get(t, item.ID).Secret.Payload.(*secret.Text).Content
	}

	return texts
}

func text(name, content string) secret.Secret {
	return secret.Secret{Name: name, Payload: &secret.Text{Content: content}}
}

// samples возвращает по записи каждого типа.
func samples(t *testing.T) []secret.Secret {
	t.Helper()

	otp, err := secret.New(secret.KindOTP)
	if err != nil {
		t.Fatal(err)
	}

	if err := otp.SetField("secret", "JBSWY3DPEHPK3PXP"); err != nil {
		t.Fatal(err)
	}

	return []secret.Secret{
		{Name: "Почта", Metadata: "https://mail.example\nвторой адрес — alice2", Payload: &secret.Credentials{Login: "alice", Password: "p@ss"}},
		{Name: "Заметка", Payload: &secret.Text{Content: "две\nстроки"}},
		{Name: "Ключ", Payload: &secret.Binary{FileName: "id_ed25519", Content: []byte{0, 1, 2, 255}}},
		{Name: "Карта", Metadata: "банк", Payload: &secret.Card{Number: "4111111111111111", Holder: "ALICE", Expiry: "12/30", CVV: "123"}},
		{Name: "GitHub", Payload: otp},
	}
}

func TestRecordsOfAllKindsReachAnotherDevice(t *testing.T) {
	srv := servertest.Start(t)
	first := register(t, srv, nil)
	want := make(map[string]secret.Secret)

	for _, content := range samples(t) {
		want[first.add(t, content).ID] = content
	}

	if report := first.sync(t); report.Sent != len(want) || report.Received != 0 {
		t.Errorf("first sync = %+v, want %d sent", report, len(want))
	}

	second := enter(t, srv, nil)

	if report := second.sync(t); report.Received != len(want) || report.Sent != 0 {
		t.Errorf("second sync = %+v, want %d received", report, len(want))
	}

	for id, content := range want {
		rec := second.get(t, id)
		if !rec.Secret.Equal(content) {
			t.Errorf("record %q = %+v, want %+v", content.Name, rec.Secret, content)
		}

		if rec.Pending {
			t.Errorf("record %q is still pending", content.Name)
		}
	}

	// Повторная синхронизация ничего не передаёт, в том числе собственные записи.
	for _, d := range []*device{first, second} {
		if report := d.sync(t); report.Sent != 0 || report.Received != 0 {
			t.Errorf("repeated sync = %+v, want nothing", report)
		}
	}
}

// TestNothingReadableOutsideMemory проверяет главное обещание: ни на диске
// клиента, ни на сервере нет ни содержимого, ни названий, ни мастер-пароля.
func TestNothingReadableOutsideMemory(t *testing.T) {
	srv := servertest.Start(t)
	d := register(t, srv, nil)
	d.add(t, secret.Secret{
		Name:     "secret-name",
		Metadata: "secret-metadata",
		Payload:  &secret.Credentials{Login: "secret-login", Password: "secret-password"},
	})
	d.sync(t)

	client := readFiles(t, d.store.Path())
	// Последние изменения SQLite держит в журнале рядом с базой.
	server := readFiles(t, srv.Database, srv.Database+"-wal")

	for name, raw := range map[string][]byte{"client": client, "server": server} {
		if !bytes.Contains(raw, []byte(login)) {
			t.Errorf("%s files do not contain even the account login, the check is meaningless", name)
		}

		for _, private := range []string{"secret-name", "secret-metadata", "secret-login", "secret-password", password} {
			if bytes.Contains(raw, []byte(private)) {
				t.Errorf("%s files contain %q in plain text", name, private)
			}
		}
	}
}

// readFiles возвращает содержимое файлов подряд.
func readFiles(t *testing.T, paths ...string) []byte {
	t.Helper()

	var all []byte

	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("failed to read %s: %v", path, err)
		}

		all = append(all, raw...)
	}

	return all
}

func TestList(t *testing.T) {
	d := register(t, servertest.Start(t), nil)

	for _, content := range samples(t) {
		d.add(t, content)
	}

	items, err := d.List()
	if err != nil {
		t.Fatalf("List() returned error: %v", err)
	}

	names := make([]string, 0, len(items))

	for _, item := range items {
		names = append(names, item.Name)

		if item.Err != nil || !item.Pending || item.Kind == "" || !strings.HasPrefix(item.ID, item.ShortID()) {
			t.Errorf("item = %+v", item)
		}
	}

	if got, want := strings.Join(names, ","), "GitHub,Заметка,Карта,Ключ,Почта"; got != want {
		t.Errorf("order = %s, want %s", got, want)
	}

	last := items[len(items)-1]
	if last.Kind != secret.KindPassword || last.Hint != "alice" || !strings.Contains(last.Metadata, "alice2") {
		t.Errorf("item = %+v", last)
	}
}

func TestItemMatches(t *testing.T) {
	item := vault.Item{Name: "Домашний роутер", Hint: "admin", Metadata: "сайт: 192.168.1.1\nйод"}

	for query, want := range map[string]bool{
		"":          true,
		"РОУТЕР":    true,
		"Admin":     true,
		"192.168":   true,
		"  роутер ": true,
		"и\u0306од": true, // «й» из двух символов, как её вводит macOS
		"пароль":    false,
	} {
		if got := item.Matches(query); got != want {
			t.Errorf("Matches(%q) = %t, want %t", query, got, want)
		}
	}
}

func TestFind(t *testing.T) {
	d := register(t, servertest.Start(t), nil)
	mail := d.add(t, text("Почта", "1"))
	upper := d.add(t, text("GitHub", "2"))
	lower := d.add(t, text("github", "3"))
	twins := []vault.Record{d.add(t, text("двойник", "4")), d.add(t, text("двойник", "5"))}
	composed := d.add(t, text("Чай", "6"))

	tests := []struct {
		name, ref, want string
		err             error
	}{
		{name: "точное название", ref: "Почта", want: mail.ID},
		{name: "другой регистр", ref: "ПОЧТА", want: mail.ID},
		{name: "пробелы по краям", ref: "  Почта ", want: mail.ID},
		{name: "буква й двумя символами", ref: "Чай", want: composed.ID},
		{name: "точное совпадение важнее", ref: "GitHub", want: upper.ID},
		{name: "точное совпадение важнее, другая запись", ref: "github", want: lower.ID},
		{name: "полный идентификатор", ref: mail.ID, want: mail.ID},
		{name: "идентификатор в верхнем регистре", ref: strings.ToUpper(mail.ID), want: mail.ID},
		{name: "начало идентификатора", ref: mail.ShortID(), want: mail.ID},
		{name: "слишком короткое начало", ref: mail.ID[:3], err: vault.ErrNotFound},
		{name: "два одинаковых названия", ref: "двойник", err: vault.ErrAmbiguous},
		{name: "два похожих названия", ref: "GITHUB", err: vault.ErrAmbiguous},
		{name: "нет такой записи", ref: "нет", err: vault.ErrNotFound},
		{name: "пустая строка", ref: "", err: vault.ErrNotFound},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			item, err := d.Find(tt.ref)
			if !errors.Is(err, tt.err) || item.ID != tt.want {
				t.Errorf("Find(%q) = %q, %v; want %q, %v", tt.ref, item.ID, err, tt.want, tt.err)
			}
		})
	}

	// Выбрать можно, только если в сообщении есть все подходящие записи и нет других.
	_, err := d.Find("двойник")
	message := fmt.Sprint(err)

	for _, rec := range twins {
		if !strings.Contains(message, rec.ShortID()) {
			t.Errorf("message %q does not mention %s", message, rec.ShortID())
		}
	}

	if strings.Contains(message, mail.ShortID()) {
		t.Errorf("message %q mentions an unrelated record", message)
	}
}

func TestAddAndUpdateValidate(t *testing.T) {
	d := register(t, servertest.Start(t), nil)
	rec := d.add(t, text("  Заметка  ", "текст"))

	if rec.Secret.Name != "Заметка" {
		t.Errorf("name = %q, want it trimmed", rec.Secret.Name)
	}

	if _, err := d.Add(text(" ", "текст")); !errors.Is(err, secret.ErrEmptyName) {
		t.Errorf("Add() without name = %v, want ErrEmptyName", err)
	}

	rec.Secret = text("Заметка", "")
	if _, err := d.Update(rec); !errors.Is(err, secret.ErrEmptyText) {
		t.Errorf("Update() without text = %v, want ErrEmptyText", err)
	}

	// Текст допустимого размера, который не помещается в запись после кодирования:
	// каждый такой символ занимает в JSON шесть байт.
	if _, err := d.Add(text("Большая", strings.Repeat("\x01", secret.MaxContentSize/2))); !errors.Is(err, secret.ErrTooLarge) {
		t.Errorf("Add() of a huge text = %v, want ErrTooLarge", err)
	}

	if got := d.texts(t); len(got) != 1 || got["Заметка"] != "текст" {
		t.Errorf("records after failed changes = %v", got)
	}
}

func TestUpdateOfStaleRecord(t *testing.T) {
	d := register(t, servertest.Start(t), nil)
	stale := d.add(t, text("Заметка", "первая"))
	d.setText(t, stale.ID, "вторая")

	stale.Secret = text("Заметка", "третья")

	saved, err := d.Update(stale)
	if err != nil {
		t.Fatalf("Update() returned error: %v", err)
	}

	if saved.ID == stale.ID || !strings.HasPrefix(saved.Secret.Name, "Заметка (конфликт ") {
		t.Errorf("Update() = %s %q, want a separate record", saved.ID, saved.Secret.Name)
	}

	if got := d.texts(t); len(got) != 2 || got["Заметка"] != "вторая" || got[saved.Secret.Name] != "третья" {
		t.Errorf("records = %v, want both versions", got)
	}
}

func TestUpdateOfDeletedRecordRestoresIt(t *testing.T) {
	srv := servertest.Start(t)
	d := register(t, srv, nil)
	rec := d.add(t, text("Заметка", "первая"))

	d.delete(t, rec.ID)

	rec.Secret = text("Заметка", "вторая")
	if saved, err := d.Update(rec); err != nil || saved.ID != rec.ID {
		t.Fatalf("Update() = %s, %v; want the same record", saved.ID, err)
	}

	d.sync(t)

	// Если запись удалили на другом устройстве, сохранить изменённую тоже можно, но
	// пользователь узнает об этом.
	rec = d.get(t, rec.ID)

	second := enter(t, srv, nil)
	second.sync(t)
	second.delete(t, rec.ID)
	second.sync(t)
	d.sync(t)

	rec.Secret = text("Заметка", "третья")
	if saved, err := d.Update(rec); err != nil || saved.ID != rec.ID {
		t.Fatalf("Update() after sync = %s, %v; want the same record", saved.ID, err)
	}

	if report := d.sync(t); len(report.Conflicts) != 1 || !strings.Contains(report.Conflicts[0], "удалена на другом устройстве") {
		t.Errorf("Sync() = %+v, want 1 conflict", report)
	}

	second.sync(t)
	checkTexts(t, map[string]string{"Заметка": "третья"}, d, second)
}

func TestDelete(t *testing.T) {
	d := register(t, servertest.Start(t), nil)
	rec := d.add(t, text("Заметка", "текст"))

	d.delete(t, rec.ID)

	if err := d.Delete(rec.ID); !errors.Is(err, vault.ErrNotFound) {
		t.Errorf("repeated Delete() = %v, want ErrNotFound", err)
	}

	if err := d.Delete("missing"); !errors.Is(err, vault.ErrNotFound) {
		t.Errorf("Delete() of missing record = %v, want ErrNotFound", err)
	}

	if _, err := d.Get(rec.ID); !errors.Is(err, vault.ErrNotFound) {
		t.Errorf("Get() of deleted record = %v, want ErrNotFound", err)
	}

	if got := d.texts(t); len(got) != 0 {
		t.Errorf("records = %v, want none", got)
	}
}

func TestPending(t *testing.T) {
	d := register(t, servertest.Start(t), nil)
	rec := d.add(t, text("Заметка", "текст"))

	check := func(when string, want bool) {
		t.Helper()

		if got, err := d.Pending(rec.ID); err != nil || got != want {
			t.Errorf("Pending() %s = %t, %v; want %t", when, got, err, want)
		}
	}

	check("after Add()", true)
	d.sync(t)
	check("after sync", false)
	d.delete(t, rec.ID)
	check("after Delete()", true)
	d.sync(t)
	check("after sync of the deletion", false)

	if got, err := d.Pending("missing"); err != nil || got {
		t.Errorf("Pending() of missing record = %t, %v; want false", got, err)
	}
}

func TestUnreadableRecord(t *testing.T) {
	d := register(t, servertest.Start(t), nil)
	broken := d.add(t, text("Испорченная", "текст"))
	d.add(t, text("Целая", "текст"))

	err := d.store.Update(func(tx *localstore.Tx) error {
		rec, err := tx.Record(broken.ID)
		if err != nil {
			return err
		}

		rec.Payload[len(rec.Payload)-1] ^= 1

		return tx.PutRecord(rec)
	})
	if err != nil {
		t.Fatalf("failed to damage record: %v", err)
	}

	items, err := d.List()
	if err != nil {
		t.Fatalf("List() returned error: %v", err)
	}

	if len(items) != 2 || items[0].Err == nil || items[1].Name != "Целая" {
		t.Errorf("List() = %+v, want a broken and a normal record", items)
	}

	if _, err := d.Get(broken.ID); err == nil {
		t.Error("Get() of a broken record succeeded")
	}

	if item, err := d.Find(broken.ShortID()); err != nil || item.ID != broken.ID {
		t.Errorf("Find() = %+v, %v; want the broken record", item, err)
	}

	d.delete(t, broken.ID)
}

func TestClosedVault(t *testing.T) {
	d := register(t, servertest.Start(t), nil)

	for range 2 {
		if err := d.Close(); err != nil {
			t.Fatalf("Close() returned error: %v", err)
		}
	}

	if _, err := d.List(); !errors.Is(err, vault.ErrClosed) {
		t.Errorf("List() = %v, want ErrClosed", err)
	}

	if _, err := d.Add(text("Заметка", "текст")); !errors.Is(err, vault.ErrClosed) {
		t.Errorf("Add() = %v, want ErrClosed", err)
	}

	if _, err := d.Sync(t.Context()); !errors.Is(err, vault.ErrClosed) {
		t.Errorf("Sync() = %v, want ErrClosed", err)
	}
}

// TestLogoutElsewhere проверяет хранилище, которое осталось открытым, когда из
// учётной записи вышли в другом окне терминала.
func TestLogoutElsewhere(t *testing.T) {
	srv := servertest.Start(t)
	d := register(t, srv, nil)

	if err := d.manager.Logout(t.Context(), false); err != nil {
		t.Fatalf("Logout() returned error: %v", err)
	}

	if _, err := d.Add(text("Заметка", "текст")); !errors.Is(err, localstore.ErrNoAccount) {
		t.Errorf("Add() after logout = %v, want ErrNoAccount", err)
	}

	other, err := d.manager.Register(t.Context(), options(srv), "bob", []byte(password))
	if err != nil {
		t.Fatalf("Register() returned error: %v", err)
	}
	defer other.Close()

	if _, err := d.List(); !errors.Is(err, vault.ErrAlreadyLoggedIn) {
		t.Errorf("List() with another account on the device = %v, want ErrAlreadyLoggedIn", err)
	}
}

// TestConcurrentUse проверяет, что два процесса с одной учётной записью не мешают
// друг другу.
func TestConcurrentUse(t *testing.T) {
	const perWorker = 8

	srv := servertest.Start(t)
	first := register(t, srv, nil)

	v, err := first.manager.Unlock([]byte(password))
	if err != nil {
		t.Fatalf("Unlock() returned error: %v", err)
	}
	defer v.Close()

	var wg sync.WaitGroup

	for _, worker := range []*vault.Vault{first.Vault, v} {
		wg.Go(func() {
			for range perWorker {
				rec, err := worker.Add(text("Заметка", "текст"))
				if err != nil {
					t.Errorf("Add() returned error: %v", err)

					return
				}

				rec.Secret = text("Заметка", "новый текст")
				if _, err := worker.Update(rec); err != nil {
					t.Errorf("Update() returned error: %v", err)
				}

				if report, err := worker.Sync(t.Context()); err != nil || len(report.Conflicts) > 0 {
					t.Errorf("Sync() = %+v, %v", report, err)
				}
			}
		})
	}

	wg.Wait()
	first.sync(t)

	second := enter(t, srv, nil)
	second.sync(t)

	for name, d := range map[string]*device{"first": first, "second": second} {
		items, err := d.List()
		if err != nil {
			t.Fatalf("List() returned error: %v", err)
		}

		if len(items) != 2*perWorker {
			t.Errorf("%s device has %d records, want %d", name, len(items), 2*perWorker)
		}

		for _, item := range items {
			if item.Pending || d.get(t, item.ID).Secret.Payload.(*secret.Text).Content != "новый текст" {
				t.Errorf("%s device has unexpected record %+v", name, item)
			}
		}
	}
}

func TestLoginName(t *testing.T) {
	srv := servertest.Start(t)
	d := newDevice(t, nil)

	v, err := d.manager.Register(t.Context(), options(srv), " Alice ", []byte(password))
	if err != nil {
		t.Fatalf("Register() returned error: %v", err)
	}

	if d.opened(t, v); v.Login() != login {
		t.Errorf("Login() = %q, want %q", v.Login(), login)
	}

	if _, err := newDevice(t, nil).manager.Register(t.Context(), options(srv), "a b", []byte(password)); !errors.Is(err, protocol.ErrInvalidLogin) {
		t.Errorf("Register() with invalid login = %v, want ErrInvalidLogin", err)
	}
}
