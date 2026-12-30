package tui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Vortex-art-01/GophKeeper/internal/client/localstore"
	"github.com/Vortex-art-01/GophKeeper/internal/client/remote"
	"github.com/Vortex-art-01/GophKeeper/internal/client/vault"
	"github.com/Vortex-art-01/GophKeeper/internal/secret"
	"github.com/Vortex-art-01/GophKeeper/internal/server/servertest"
)

var masterPassword = []byte("correct horse battery staple")

// openVault входит в учётную запись alice с нового устройства, а если её ещё нет,
// создаёт.
func openVault(t *testing.T, srv *servertest.Server) *vault.Vault {
	t.Helper()

	manager := vault.NewManager(localstore.New(t.TempDir()), nil)
	server := remote.Options{Address: srv.Address, Insecure: true}

	v, err := manager.Register(t.Context(), server, "alice", masterPassword)
	if errors.Is(err, remote.ErrLoginTaken) {
		v, err = manager.Login(t.Context(), server, "alice", masterPassword)
	}

	if err != nil {
		t.Fatalf("failed to open vault: %v", err)
	}

	t.Cleanup(func() { v.Close() })

	return v
}

// user работает с интерфейсом так же, как Bubble Tea: передаёт ему нажатия клавиш
// и выполняет команды, которые он возвращает.
type user struct {
	*testing.T

	m         *model
	clipboard string
	quit      bool
}

// newUser открывает интерфейс для хранилища v. Часы в нём сами не идут.
func newUser(t *testing.T, v *vault.Vault, offline bool) *user {
	t.Helper()

	m := newModel(t.Context(), v, offline)
	u := &user{T: t, m: m}
	m.tick = func() tea.Cmd { return nil }
	m.copy = func(text string) tea.Cmd {
		u.clipboard = text

		return nil
	}

	u.send(tea.WindowSizeMsg{Width: 100, Height: 30})
	u.run(m.Init())

	return u
}

func (u *user) send(msg tea.Msg) {
	_, cmd := u.m.Update(msg)
	u.run(cmd)
}

func (u *user) run(cmd tea.Cmd) {
	if cmd == nil {
		return
	}

	switch msg := cmd().(type) {
	case nil:
	case tea.BatchMsg:
		for _, c := range msg {
			u.run(c)
		}
	case tea.QuitMsg:
		u.quit = true
	default:
		u.send(msg)
	}
}

var specialKeys = map[string]tea.KeyPressMsg{
	"enter":     {Code: tea.KeyEnter},
	"esc":       {Code: tea.KeyEscape},
	"tab":       {Code: tea.KeyTab},
	"shift+tab": {Code: tea.KeyTab, Mod: tea.ModShift},
	"up":        {Code: tea.KeyUp},
	"down":      {Code: tea.KeyDown},
	"pgup":      {Code: tea.KeyPgUp},
	"pgdown":    {Code: tea.KeyPgDown},
	"home":      {Code: tea.KeyHome},
	"end":       {Code: tea.KeyEnd},
	"space":     {Code: tea.KeySpace, Text: " "},
	"ctrl+s":    {Code: 's', Mod: tea.ModCtrl},
	"ctrl+r":    {Code: 'r', Mod: tea.ModCtrl},
	"ctrl+u":    {Code: 'u', Mod: tea.ModCtrl},
	"ctrl+c":    {Code: 'c', Mod: tea.ModCtrl},
}

// press нажимает клавиши по очереди.
func (u *user) press(keys ...string) {
	u.Helper()

	for _, name := range keys {
		msg, ok := specialKeys[name]
		if !ok {
			msg = tea.KeyPressMsg{Code: []rune(name)[0], Text: name}
		}

		if msg.String() != name {
			u.Fatalf("key %q is reported as %q", name, msg.String())
		}

		u.send(msg)
	}
}

// enter печатает текст посимвольно.
func (u *user) enter(text string) {
	for _, r := range text {
		u.send(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
}

// fill заполняет поля формы по порядку, переходя между ними клавишей Tab.
func (u *user) fill(values ...string) {
	for i, value := range values {
		if i > 0 {
			u.press("tab")
		}

		u.send(tea.PasteMsg{Content: value})
	}
}

// screen возвращает текст на экране без цветов.
func (u *user) screen() string {
	return ansi.Strip(u.m.View().Content)
}

func (u *user) sees(want ...string) {
	u.Helper()

	screen := u.screen()
	for _, text := range want {
		if !strings.Contains(screen, text) {
			u.Errorf("screen does not contain %q:\n%s", text, screen)
		}
	}
}

func (u *user) doesNotSee(unwanted ...string) {
	u.Helper()

	screen := u.screen()
	for _, text := range unwanted {
		if strings.Contains(screen, text) {
			u.Errorf("screen contains %q:\n%s", text, screen)
		}
	}
}

func add(t *testing.T, v *vault.Vault, name string, payload secret.Payload) vault.Record {
	t.Helper()

	rec, err := v.Add(secret.Secret{Name: name, Payload: payload})
	if err != nil {
		t.Fatalf("Add(%q) returned error: %v", name, err)
	}

	return rec
}

func find(t *testing.T, v *vault.Vault, name string) secret.Secret {
	t.Helper()

	item, err := v.Find(name)
	if err != nil {
		t.Fatalf("Find(%q) returned error: %v", name, err)
	}

	rec, err := v.Get(item.ID)
	if err != nil {
		t.Fatalf("Get(%q) returned error: %v", name, err)
	}

	return rec.Secret
}

func syncVault(t *testing.T, v *vault.Vault) {
	t.Helper()

	if _, err := v.Sync(t.Context()); err != nil {
		t.Fatalf("Sync() returned error: %v", err)
	}
}

func TestRecordLifecycle(t *testing.T) {
	srv := servertest.Start(t)
	v := openVault(t, srv)
	u := newUser(t, v, false)
	u.sees("GophKeeper", "alice", "Записей пока нет", "синхронизировано в")

	u.press("a")
	u.sees("Что добавить?", "Банковская карта")
	u.press("enter")
	u.enter("GitHub")
	u.press("tab")
	u.enter("octocat")
	u.press("tab")
	u.enter("s3cr3t")
	u.doesNotSee("s3cr3t")
	u.press("ctrl+r")
	u.sees("s3cr3t")
	u.press("ctrl+r")
	u.doesNotSee("s3cr3t")
	u.press("tab")
	u.enter("строка 1")
	u.press("enter")
	u.enter("строка 2")
	u.press("ctrl+s")
	u.sees("Запись «GitHub» добавлена", "› GitHub", "Логин и пароль, octocat")
	u.doesNotSee("не синхронизирована")

	u.press("enter")
	u.sees("GitHub", "Логин", "octocat", mask, "строка 1", "строка 2")
	u.doesNotSee("s3cr3t")
	u.press("space")
	u.sees("s3cr3t")
	u.press("space")
	u.doesNotSee("s3cr3t")

	u.press("2")
	u.sees("Скопировано: Пароль")

	if u.clipboard != "s3cr3t" {
		t.Errorf("clipboard = %q, want the password", u.clipboard)
	}

	u.press("e", "down", "ctrl+u")
	u.enter("bob")
	u.press("ctrl+s")
	u.sees("Запись «GitHub» изменена", "bob")

	want := secret.Secret{Name: "GitHub", Metadata: "строка 1\nстрока 2", Payload: &secret.Credentials{Login: "bob", Password: "s3cr3t"}}

	other := openVault(t, srv)
	syncVault(t, other)

	if got := find(t, other, "GitHub"); !got.Equal(want) {
		t.Errorf("another device has %+v %+v, want %+v", got, got.Payload, want)
	}

	u.press("d")
	u.sees("Удалить запись «GitHub» на всех устройствах?")
	u.press("esc")
	u.sees("bob")
	u.press("d", "enter")
	u.sees("Запись «GitHub» удалена", "Записей пока нет")

	syncVault(t, other)

	if items, err := other.List(); err != nil || len(items) != 0 {
		t.Errorf("another device still has %+v, %v", items, err)
	}
}

func TestAddEveryKind(t *testing.T) {
	path := filepath.Join(t.TempDir(), "id_ed25519")
	if err := os.WriteFile(path, []byte{0, 1, 255}, 0o600); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		kind  secret.Kind
		input []string
		want  secret.Payload
	}{
		{secret.KindPassword, []string{"", "p@ss"}, &secret.Credentials{Password: "p@ss"}},
		{secret.KindText, []string{"две\nстроки"}, &secret.Text{Content: "две\nстроки"}},
		{secret.KindBinary, []string{path}, &secret.Binary{FileName: "id_ed25519", Content: []byte{0, 1, 255}}},
		{secret.KindCard, []string{"4111 1111 1111 1111", "ALICE", "12/2030", "123"}, &secret.Card{Number: "4111111111111111", Holder: "ALICE", Expiry: "12/30", CVV: "123"}},
		{secret.KindOTP, []string{"otpauth://totp/GitHub:alice?secret=JBSWY3DPEHPK3PXP&issuer=GitHub&digits=8", "", "octocat"},
			&secret.OTP{Secret: "JBSWY3DPEHPK3PXP", Issuer: "GitHub", Account: "octocat", Algorithm: "SHA1", Digits: 8, Period: 30}},
	}

	v := openVault(t, servertest.Start(t))
	u := newUser(t, v, true)

	for i, tt := range tests {
		t.Run(string(tt.kind), func(t *testing.T) {
			u.press("a")

			for range i {
				u.press("down")
			}

			u.press("enter")
			u.sees("Новая запись: " + tt.kind.Title())
			u.fill(append([]string{string(tt.kind)}, tt.input...)...)
			u.press("ctrl+s")
			u.sees("добавлена", "(не синхронизирована)")

			got := find(t, v, string(tt.kind))
			if want := (secret.Secret{Name: string(tt.kind), Payload: tt.want}); !got.Equal(want) {
				t.Errorf("record = %+v, want %+v", got.Payload, want.Payload)
			}
		})
	}
}

func TestList(t *testing.T) {
	const count = 60

	v := openVault(t, servertest.Start(t))
	for i := range count {
		add(t, v, fmt.Sprintf("Запись %02d", i), &secret.Credentials{Login: fmt.Sprintf("login%02d", i), Password: "p"})
	}

	u := newUser(t, v, true)
	u.sees("без связи с сервером", "› Запись 00")
	u.press("down", "j", "о")
	u.sees("› Запись 03")
	u.press("up", "k", "л", "up")
	u.sees("› Запись 00")
	u.press("end", "down")
	u.sees("› Запись 59")
	u.press("pgup")
	u.sees(fmt.Sprintf("› Запись %02d", count-1-u.m.list.height))
	u.press("home", "pgdown")
	u.sees(fmt.Sprintf("› Запись %02d", u.m.list.height))

	u.press("/")
	u.enter("login4")
	u.sees("Поиск: login4", "Запись 41", "Запись 49")
	u.doesNotSee("Запись 39", "Запись 50")
	u.press("enter", "down", "enter")
	u.sees("login41")
	u.press("esc")
	u.sees("› Запись 41", "Поиск: login4")
	u.press("esc")
	u.sees("› Запись 41", "Запись 39")
	u.doesNotSee("Поиск")

	// Во время ввода стрелки ходят по найденным записям, а буквы попадают в поиск.
	u.press("/")
	u.enter("login5")
	u.press("down", "down", "up")
	u.sees("Поиск: login5", "› Запись 51")
	u.press("esc")

	u.press("/")
	u.enter("нет такой")
	u.sees("Ничего не найдено")
	u.press("enter", "enter", "d", "2")
	u.sees("Ничего не найдено")
	u.press("esc", "q")

	if !u.quit {
		t.Error("q did not close the program")
	}
}

func TestOneTimeCode(t *testing.T) {
	v := openVault(t, servertest.Start(t))
	add(t, v, "GitHub", &secret.OTP{Secret: "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ", Algorithm: "SHA1", Digits: 8, Period: 30})

	u := newUser(t, v, true)
	// Время и код взяты из примера в RFC 6238.
	u.m.now = func() time.Time { return time.Unix(1111111109, 0) }

	u.press("enter")
	u.sees("07081804  действует ещё 1 с")
	u.press("1")

	if u.clipboard != "07081804" {
		t.Errorf("clipboard = %q, want the code", u.clipboard)
	}

	u.m.now = func() time.Time { return time.Unix(1111111111, 0) }
	u.sees("14050471  действует ещё 29 с")
}

func TestLongText(t *testing.T) {
	var content strings.Builder
	for i := range 5000 {
		fmt.Fprintf(&content, "строка %d\n", i)
	}

	v := openVault(t, servertest.Start(t))
	add(t, v, "Книга", &secret.Text{Content: content.String()})

	u := newUser(t, v, true)
	u.press("enter", "space")
	u.sees("строка 0")
	u.press("down", "down", "up")
	u.doesNotSee("строка 0\n")
	u.sees("строка 1")
	u.press("pgdown")
	u.doesNotSee("строка 1 ")

	for range 500 {
		u.press("pgdown")
	}

	u.sees("показано только начало")
	u.press("pgup")
	u.doesNotSee("показано только начало")
	u.press("1")

	if u.clipboard != content.String() {
		t.Error("only a part of the text was copied")
	}

	// Такой длинный текст на экране не изменить, но остальное — можно.
	u.press("e", "tab")
	u.sees("слишком длинный")
	u.enter("лишнее")
	u.press("shift+tab", "ctrl+u")
	u.enter("Роман")
	u.press("ctrl+s")

	if got := find(t, v, "Роман"); got.Payload.(*secret.Text).Content != content.String() {
		t.Error("text changed together with the name")
	}
}

// TestTabsAreNotLost проверяет, что значение, которое поле ввода испортило бы,
// изменить на экране нельзя.
func TestTabsAreNotLost(t *testing.T) {
	const content = "all:\n\tgo build"

	v := openVault(t, servertest.Start(t))
	add(t, v, "Makefile", &secret.Text{Content: content})

	u := newUser(t, v, true)
	u.press("enter", "e", "tab")
	u.sees("gophkeeper edit")
	u.enter("x")
	u.press("enter")
	u.sees("Изменить: Makefile")
	u.enter("цель")
	u.press("ctrl+s")

	got := find(t, v, "Makefile")
	if got.Payload.(*secret.Text).Content != content || got.Metadata != "цель" {
		t.Errorf("record = %+v %+v", got, got.Payload)
	}
}

// TestControlCharacters проверяет, что содержимое записи не может управлять
// терминалом.
func TestControlCharacters(t *testing.T) {
	const attack = "\x1b]0;взломано\x07\x1b[2Jтекст\x08"

	v := openVault(t, servertest.Start(t))
	if _, err := v.Add(secret.Secret{Name: "Заметка", Metadata: attack, Payload: &secret.Text{Content: attack}}); err != nil {
		t.Fatalf("Add() returned error: %v", err)
	}

	u := newUser(t, v, true)
	u.press("enter", "space")
	u.sees("]0;взломано[2Jтекст")

	for _, keys := range [][]string{nil, {"e"}, {"tab"}, {"tab"}} {
		u.press(keys...)

		if content := u.m.View().Content; strings.ContainsAny(content, "\x07\x08") || strings.Contains(content, "\x1b]") || strings.Contains(content, "\x1b[2J") {
			t.Errorf("control characters reached the terminal: %q", content)
		}
	}
}

// TestQuit проверяет, что выйти можно с любого экрана.
func TestQuit(t *testing.T) {
	v := openVault(t, servertest.Start(t))
	add(t, v, "Заметка", &secret.Text{Content: "текст"})

	screens := map[string][]string{
		"список":     {"q"},
		"запись":     {"enter", "q"},
		"форма":      {"a", "enter", "ctrl+c"},
		"поиск":      {"/", "ctrl+c"},
		"удаление":   {"d", "ctrl+c"},
		"выбор типа": {"a", "ctrl+c"},
	}

	for name, keys := range screens {
		t.Run(name, func(t *testing.T) {
			u := newUser(t, v, true)
			u.press(keys[:len(keys)-1]...)

			if u.quit {
				t.Fatal("program closed too early")
			}

			u.press(keys[len(keys)-1])

			if !u.quit {
				t.Error("program is still open")
			}
		})
	}

	// В полях ввода буква q — обычная буква.
	u := newUser(t, v, true)
	u.press("a", "enter", "q")
	u.sees("Название  q")

	if u.quit {
		t.Error("letter in a form closed the program")
	}
}

func TestInvalidInputKeepsFormOpen(t *testing.T) {
	v := openVault(t, servertest.Start(t))
	add(t, v, "Карта", &secret.Card{Number: "4111111111111111"})

	u := newUser(t, v, true)
	u.press("enter", "e", "tab", "ctrl+u")
	u.enter("1234")
	u.press("ctrl+s")
	u.sees("Ошибка: номер карты", "Изменить: Карта")

	// После отмены запись показана без неудачных изменений.
	u.press("esc")
	u.sees("Карта")
	u.press("space")
	u.sees("4111111111111111")

	// Если вернуть прежний номер, форма сохраняется.
	u.press("e", "tab", "ctrl+u")
	u.enter("1234")
	u.press("ctrl+s", "ctrl+u")
	u.enter("4111111111111111")
	u.press("tab")
	u.enter("ALICE")
	u.press("ctrl+s")
	u.sees("Запись «Карта» изменена", "ALICE")

	// Без изменений сохранять нечего.
	u.press("e", "ctrl+s")
	u.sees("ALICE")
	u.doesNotSee("изменена\n", "Изменить:")

	u.press("esc", "a", "down", "down", "enter")
	u.fill("Файл", filepath.Join(t.TempDir(), "missing"))
	u.press("ctrl+s")
	u.sees("Ошибка: не удалось открыть файл", "Новая запись: Файл")
	u.press("esc", "a", "up", "down", "esc")
	u.sees("› Карта")
}

func TestSaveToFile(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)

	v := openVault(t, servertest.Start(t))
	add(t, v, "Ключ", &secret.Binary{FileName: "key.bin", Content: []byte{0, 255}})
	add(t, v, "Текст", &secret.Text{Content: "содержимое"})
	add(t, v, "Пароль", &secret.Credentials{Password: "p"})

	u := newUser(t, v, true)
	u.press("enter", "w")
	u.sees("Сохранить в файл: Ключ", "key.bin")
	u.press("enter")
	u.sees("Сохранено в key.bin", "Размер")
	u.press("w", "enter")
	u.sees("Ошибка: файл уже существует")
	u.press("esc", "esc", "end", "enter", "ц", "enter")
	u.sees("Сохранено в Текст.txt")

	for name, want := range map[string]string{"key.bin": "\x00\xff", "Текст.txt": "содержимое"} {
		if got, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(got) != want {
			t.Errorf("%s = %q, %v; want %q", name, got, err, want)
		}
	}

	u.press("esc", "up", "enter", "w")
	u.sees("Пароль")
	u.doesNotSee("Сохранить в файл", "сохранить в файл")
}

func TestReplaceFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new.bin")
	if err := os.WriteFile(path, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}

	v := openVault(t, servertest.Start(t))
	add(t, v, "Ключ", &secret.Binary{FileName: "old.bin", Content: []byte("old")})

	u := newUser(t, v, true)
	u.press("enter", "e", "tab")
	u.sees("Путь к новому файлу")
	u.send(tea.PasteMsg{Content: path})
	u.press("ctrl+s")
	u.sees("new.bin", "3 Б")

	if got := find(t, v, "Ключ").Payload.(*secret.Binary); got.FileName != "new.bin" || string(got.Content) != "new" {
		t.Errorf("file = %+v", got)
	}
}

func TestChangesFromAnotherDevice(t *testing.T) {
	srv := servertest.Start(t)
	v := openVault(t, srv)
	rec := add(t, v, "Заметка", &secret.Credentials{Login: "первый", Password: "p"})
	u := newUser(t, v, false)

	other := openVault(t, srv)
	syncVault(t, other)

	change := func(login string) {
		t.Helper()

		current, err := other.Get(rec.ID)
		if err != nil {
			t.Fatalf("Get() returned error: %v", err)
		}

		current.Secret.Payload = &secret.Credentials{Login: login, Password: "p"}
		if _, err := other.Update(current); err != nil {
			t.Fatalf("Update() returned error: %v", err)
		}

		syncVault(t, other)
	}

	// Открытая запись обновляется сама, когда подходит время синхронизации.
	u.press("enter")
	u.sees("первый")
	change("второй")
	u.send(tickMsg(time.Now()))
	u.sees("первый")
	u.send(tickMsg(time.Now().Add(syncInterval + time.Second)))
	u.sees("второй")

	// Запись изменилась, пока пользователь правил её старую версию.
	u.press("e", "tab", "ctrl+u")
	u.enter("мой")
	change("третий")
	u.run(u.m.sync())
	u.press("ctrl+s")
	u.sees("ваша версия сохранена", "мой")
	u.press("esc")
	u.sees("третий", "мой", "(конфликт")

	// Запись удалили, пока она открыта.
	u.press("home", "enter")
	u.sees("третий")
	syncVault(t, other)

	if err := other.Delete(rec.ID); err != nil {
		t.Fatalf("Delete() returned error: %v", err)
	}

	syncVault(t, other)
	u.press("e")
	u.run(u.m.sync())
	u.press("esc")
	u.sees("Запись удалена на другом устройстве", "мой")
	u.doesNotSee("третий")
}

func TestConflictMessage(t *testing.T) {
	srv := servertest.Start(t)
	v := openVault(t, srv)
	rec := add(t, v, "Заметка", &secret.Text{Content: "исходная"})
	syncVault(t, v)

	other := openVault(t, srv)
	syncVault(t, other)

	for i, device := range []*vault.Vault{other, v} {
		current, err := device.Get(rec.ID)
		if err != nil {
			t.Fatalf("Get() returned error: %v", err)
		}

		current.Secret.Payload = &secret.Text{Content: fmt.Sprint("версия ", i)}
		if _, err := device.Update(current); err != nil {
			t.Fatalf("Update() returned error: %v", err)
		}
	}

	syncVault(t, other)

	u := newUser(t, v, false)
	u.send(tea.WindowSizeMsg{Width: 300, Height: 30})
	u.sees("изменена и здесь, и на другом устройстве", "сохранена как «Заметка (конфликт")
}

func TestSyncState(t *testing.T) {
	srv := servertest.Start(t)
	v := openVault(t, srv)
	u := newUser(t, v, false)
	srv.Stop()

	// Пока идёт одна синхронизация, вторая не начинается, но и не забывается.
	first := u.m.sync()
	u.sees("синхронизация…")

	if u.m.sync() != nil {
		t.Error("second synchronization started before the first one finished")
	}

	if !u.m.syncAgain {
		t.Error("second synchronization was forgotten")
	}

	u.run(first)
	u.sees("сервер недоступен")
	u.doesNotSee("Ошибка")

	if u.m.syncing || u.m.syncAgain {
		t.Error("second synchronization did not finish")
	}

	u.send(syncedMsg{err: remote.ErrRejected})
	u.sees("ошибка синхронизации", "Ошибка: сервер отклонил запрос")
	u.press("s")
	u.sees("сервер недоступен")
}

func TestIdleTimeout(t *testing.T) {
	u := newUser(t, openVault(t, servertest.Start(t)), true)

	u.send(tickMsg(time.Now().Add(idleTimeout - time.Minute)))

	if u.quit || u.m.idle {
		t.Fatal("program closed too early")
	}

	start := time.Now()
	u.m.now = func() time.Time { return start.Add(5 * time.Minute) }
	u.press("down")
	u.send(tickMsg(start.Add(idleTimeout + time.Minute)))

	if u.quit {
		t.Fatal("program closed although a key was pressed")
	}

	u.send(tickMsg(start.Add(idleTimeout + 6*time.Minute)))

	if !u.quit || !u.m.idle {
		t.Error("idle program is still open")
	}
}

func TestUnreadableRecordAndClosedVault(t *testing.T) {
	v := openVault(t, servertest.Start(t))
	add(t, v, "Заметка", &secret.Text{Content: "текст"})

	u := newUser(t, v, true)
	u.m.list.setItems([]vault.Item{{ID: "missing", Err: errors.New("неизвестный тип данных")}})
	u.sees("Не удалось прочитать", "неизвестный тип данных")
	u.press("enter")
	u.sees("Ошибка: запись не найдена")
	u.press("d", "enter")
	u.sees("Ошибка: запись не найдена")

	u.m.reload()
	u.press("enter")

	if err := v.Close(); err != nil {
		t.Fatalf("Close() returned error: %v", err)
	}

	u.press("e", "esc")
	u.sees("Ошибка: хранилище закрыто")
	u.m.reload()
	u.sees("Ошибка: хранилище закрыто")
}

// TestLayout проверяет, что изображение всегда точно помещается в окно терминала.
func TestLayout(t *testing.T) {
	v := openVault(t, servertest.Start(t))
	for i := range 40 {
		add(t, v, fmt.Sprintf("Запись с довольно длинным названием номер %02d", i), &secret.Credentials{Login: strings.Repeat("логин", 20), Password: "p"})
	}

	content := secret.Secret{Name: "А", Metadata: strings.Repeat("слово ", 200), Payload: &secret.Card{Number: "4111111111111111", Holder: "ALICE"}}
	if _, err := v.Add(content); err != nil {
		t.Fatalf("Add() returned error: %v", err)
	}

	screens := map[string][]string{
		"список":             nil,
		"поиск":              {"/", "з"},
		"запись":             {"enter", "space"},
		"форма":              {"enter", "e"},
		"последнее поле":     {"enter", "e", "shift+tab"},
		"выбор типа":         {"a"},
		"вопрос об удалении": {"end", "d"},
		"длинное сообщение":  {"enter", "e", "ctrl+u", "ctrl+s"},
	}

	for name, keys := range screens {
		t.Run(name, func(t *testing.T) {
			u := newUser(t, v, true)
			u.press(keys...)

			if name == "длинное сообщение" {
				u.m.say(strings.Repeat("длинное сообщение ", 100))
			}

			for _, size := range [][2]int{{200, 60}, {80, 24}, {40, 12}, {20, 8}, {10, 6}} {
				u.send(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
				lines := strings.Split(u.m.View().Content, "\n")

				if len(lines) > max(size[1], 8) {
					t.Errorf("%dx%d: %d lines", size[0], size[1], len(lines))
				}

				for i, line := range lines {
					if width := lipgloss.Width(line); width > size[0] {
						t.Errorf("%dx%d: line %d is %d columns wide: %q", size[0], size[1], i, width, ansi.Strip(line))
					}
				}
			}
		})
	}
}

// TestRun запускает настоящую программу Bubble Tea.
func TestRun(t *testing.T) {
	v := openVault(t, servertest.Start(t))
	add(t, v, "Заметка", &secret.Text{Content: "текст"})

	t.Run("выход по клавише", func(t *testing.T) {
		var out bytes.Buffer
		if err := Run(t.Context(), v, Options{Input: strings.NewReader("q"), Output: &out}); err != nil {
			t.Errorf("Run() returned error: %v", err)
		}
	})

	t.Run("отмена снаружи", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		silent, _ := io.Pipe()

		time.AfterFunc(100*time.Millisecond, cancel)

		if err := Run(ctx, v, Options{Offline: true, Input: silent, Output: io.Discard}); !errors.Is(err, context.Canceled) {
			t.Errorf("Run() = %v, want context.Canceled", err)
		}
	})
}
