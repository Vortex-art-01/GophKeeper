package cli_test

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/Vortex-art-01/GophKeeper/internal/buildinfo"
	"github.com/Vortex-art-01/GophKeeper/internal/client/cli"
	"github.com/Vortex-art-01/GophKeeper/internal/cmdline"
	"github.com/Vortex-art-01/GophKeeper/internal/secret"
	"github.com/Vortex-art-01/GophKeeper/internal/server/servertest"
)

const password = "correct horse battery staple"

// client запускает команды клиента с одним и тем же каталогом данных, как будто
// это одно устройство.
type client struct {
	dir string // пусто — каталог по умолчанию
	env map[string]string
}

// result — то, что видит пользователь после команды.
type result struct {
	code   int
	stdout string
	stderr string
}

func newClient(t *testing.T) *client {
	t.Helper()

	return &client{dir: t.TempDir(), env: map[string]string{"GOPHKEEPER_MASTER_PASSWORD": password}}
}

// run выполняет команду, передавая ей input на стандартный ввод.
func (c *client) run(t *testing.T, input string, args ...string) result {
	t.Helper()

	root := cli.New(buildinfo.Info{Version: "v1.2.3", Date: "2026-12-28"}, func(name string) (string, bool) {
		value, ok := c.env[name]

		return value, ok
	})

	var stdout, stderr bytes.Buffer

	root.SetIn(strings.NewReader(input))
	root.SetOut(&stdout)
	root.SetErr(&stderr)

	if c.dir != "" {
		args = append([]string{"--data-dir", c.dir}, args...)
	}

	code := cmdline.Run(t.Context(), root, args)

	return result{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

// ok выполняет команду, которая должна завершиться успешно, и возвращает её вывод.
func (c *client) ok(t *testing.T, input string, args ...string) string {
	t.Helper()

	r := c.run(t, input, args...)
	if r.code != 0 {
		t.Fatalf("%q failed with code %d: %s", args, r.code, r.stderr)
	}

	return r.stdout
}

// register создаёт учётную запись alice с нового устройства.
func register(t *testing.T, srv *servertest.Server) *client {
	t.Helper()

	c := newClient(t)
	c.ok(t, "", "register", "--server", srv.Address, "--insecure", "--login", "alice")

	return c
}

// login входит в учётную запись alice с нового устройства.
func login(t *testing.T, srv *servertest.Server) *client {
	t.Helper()

	c := newClient(t)
	c.ok(t, "", "login", "--server", srv.Address, "--insecure", "--login", "alice")

	return c
}

func contains(t *testing.T, text string, want ...string) {
	t.Helper()

	for _, part := range want {
		if !strings.Contains(text, part) {
			t.Errorf("output does not contain %q:\n%s", part, text)
		}
	}
}

func lacks(t *testing.T, text string, unwanted ...string) {
	t.Helper()

	for _, part := range unwanted {
		if strings.Contains(text, part) {
			t.Errorf("output contains %q:\n%s", part, text)
		}
	}
}

func writeFile(t *testing.T, name string, content []byte) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}

	return path
}

// TestNewAndExistingUser проходит оба сценария из технического задания: новый
// пользователь сохраняет данные всех типов, а потом получает их на другом
// устройстве.
func TestNewAndExistingUser(t *testing.T) {
	srv := servertest.Start(t)
	keyFile := writeFile(t, "id_ed25519", []byte{0, 1, 2, 255})

	first := register(t, srv)
	first.ok(t, "s3cr3t\n", "add", "password", "GitHub", "--login", "octocat", "--meta", "https://github.com", "-m", "личный")
	first.ok(t, "строка 1\nстрока 2\n", "add", "text", "Заметка")
	first.ok(t, "", "add", "binary", "SSH-ключ", "--file", keyFile)
	first.ok(t, "4111 1111 1111 1111\n", "add", "card", "Карта", "--holder", "ALICE", "--expiry", "12/2030")
	first.ok(t, "otpauth://totp/GitHub:alice?secret=JBSWY3DPEHPK3PXP&issuer=GitHub\n", "add", "otp", "Коды", "--account", "octocat")

	second := login(t, srv)

	list := second.ok(t, "", "list")
	contains(t, list, "GitHub", "octocat", "Заметка", "SSH-ключ", "id_ed25519, 4 Б", "Карта", "•••• 1111, до 12/30", "Коды")
	lacks(t, list, "s3cr3t", "строка 1", "4111", "JBSWY3DPEHPK3PXP", "не синхронизирована")

	hidden := second.run(t, "", "get", "github")
	contains(t, hidden.stdout, "Логин и пароль", "octocat", "••••••••", "https://github.com", "личный")
	lacks(t, hidden.stdout+hidden.stderr, "s3cr3t")
	contains(t, hidden.stderr, "--show")

	shown := second.run(t, "", "get", "GitHub", "--show")
	contains(t, shown.stdout, "s3cr3t")
	lacks(t, shown.stderr, "--show")

	contains(t, second.ok(t, "", "get", "Заметка", "--show"), "Текст:", "строка 1\n", "строка 2\n")
	contains(t, second.ok(t, "", "get", "Карта", "--show"), "4111111111111111", "ALICE", "12/30")

	for field, want := range map[string]string{"password": "s3cr3t\n", "login": "octocat\n", "name": "GitHub\n", "meta": "https://github.com\nличный\n"} {
		if got := second.ok(t, "", "get", "GitHub", "--field", field); got != want {
			t.Errorf("field %s = %q, want %q", field, got, want)
		}
	}

	if got := second.ok(t, "", "get", "Коды", "-f", "account"); got != "octocat\n" {
		t.Errorf("flag did not override the value from the link: %q", got)
	}

	if code := second.ok(t, "", "code", "Коды"); !regexp.MustCompile(`^\d{6}\n$`).MatchString(code) {
		t.Errorf("one-time code = %q", code)
	}

	copied := filepath.Join(t.TempDir(), "copy")
	second.ok(t, "", "get", "SSH-ключ", "--output", copied)

	if got, err := os.ReadFile(copied); err != nil || !bytes.Equal(got, []byte{0, 1, 2, 255}) {
		t.Errorf("saved file = %v, %v", got, err)
	}

	if got := second.ok(t, "", "get", "Заметка", "-o", "-"); got != "строка 1\nстрока 2" {
		t.Errorf("text = %q", got)
	}
}

func TestEditAndDelete(t *testing.T) {
	srv := servertest.Start(t)
	first := register(t, srv)
	first.ok(t, "old\n", "add", "password", "GitHub", "--login", "alice", "--meta", "старая")
	first.ok(t, "", "add", "binary", "Файл", "--file", writeFile(t, "old.bin", []byte("old")))
	first.ok(t, "текст\n", "add", "text", "Заметка")

	second := login(t, srv)
	contains(t, second.ok(t, "new\n", "edit", "GitHub", "--name", "GitLab", "--login", "bob", "--password", "--meta", "новая"), "GitLab")
	second.ok(t, "", "edit", "Файл", "--file", writeFile(t, "new.bin", []byte("new!")), "--meta", "")
	second.ok(t, "другой\nтекст\n", "edit", "Заметка", "--content")

	contains(t, first.ok(t, "", "get", "GitLab", "--show"), "bob", "new", "новая")
	contains(t, first.ok(t, "", "get", "Файл"), "new.bin", "4 Б")
	contains(t, first.ok(t, "", "get", "Заметка", "-f", "content"), "другой\nтекст\n")

	if r := first.run(t, "да\n", "delete", "GitLab"); r.code != 1 || !strings.Contains(r.stderr, "--yes") {
		t.Errorf("delete without confirmation = %+v, want an error that mentions --yes", r)
	}

	first.ok(t, "", "delete", "GitLab", "--yes")
	lacks(t, second.ok(t, "", "list"), "GitLab")
}

func TestListFilters(t *testing.T) {
	c := register(t, servertest.Start(t))

	if r := c.run(t, "", "list"); r.code != 0 || r.stdout != "" || !strings.Contains(r.stderr, "Записей нет") {
		t.Errorf("empty list = %+v", r)
	}

	c.ok(t, "p\n", "add", "password", "GitHub", "--login", "octocat", "--meta", "Работа")
	c.ok(t, "p\n", "add", "password", "Почта")
	c.ok(t, "t\n", "add", "text", "Заметка")

	tests := []struct {
		name string
		args []string
		want []string
	}{
		{"без условий", nil, []string{"GitHub", "Заметка", "Почта"}},
		{"по типу", []string{"--type", "text"}, []string{"Заметка"}},
		{"по названию", []string{"--search", "поЧТа"}, []string{"Почта"}},
		{"по логину", []string{"--search", "octo"}, []string{"GitHub"}},
		{"по метаинформации", []string{"--search", "работа"}, []string{"GitHub"}},
		{"по типу и строке", []string{"-t", "password", "--search", "замет"}, nil},
	}

	names := regexp.MustCompile(`GitHub|Почта|Заметка`)

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := names.FindAllString(c.ok(t, "", append([]string{"list"}, tt.args...)...), -1)
			if strings.Join(got, ",") != strings.Join(tt.want, ",") {
				t.Errorf("records = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestWorkWithoutConnection(t *testing.T) {
	srv := servertest.Start(t)
	c := register(t, srv)
	srv.Stop()

	r := c.run(t, "p\n", "add", "password", "GitHub")
	if r.code != 0 {
		t.Fatalf("add without connection failed: %s", r.stderr)
	}

	contains(t, r.stderr, "сервер недоступен", "сохранено на этом устройстве", "сервер его не подтвердил", "gophkeeper sync")
	contains(t, c.ok(t, "", "list"), "GitHub", "не синхронизирована")

	r = c.run(t, "", "--offline", "list")
	if r.code != 0 || r.stderr != "" {
		t.Errorf("--offline list = %+v, want no warnings", r)
	}

	contains(t, c.ok(t, "", "status"), "alice", srv.Address, "не шифруется", "Не синхронизировано изменений:  1")

	if r := c.run(t, "", "sync"); r.code != 1 || !strings.Contains(r.stderr, "сервер недоступен") {
		t.Errorf("sync without connection = %+v, want an error", r)
	}

	if r := c.run(t, "", "logout"); r.code != 1 || !strings.Contains(r.stderr, "--force") {
		t.Errorf("logout with unsynced changes = %+v, want an error that mentions --force", r)
	}

	srv.Restart(t)
	contains(t, c.ok(t, "", "sync"), "отправлено изменений: 1")
	lacks(t, c.ok(t, "", "list"), "не синхронизирована")
	c.ok(t, "", "logout")

	if r := c.run(t, "", "status"); r.code != 1 || !strings.Contains(r.stderr, "вход не выполнен") {
		t.Errorf("status after logout = %+v", r)
	}
}

func TestConflictIsReported(t *testing.T) {
	srv := servertest.Start(t)
	first := register(t, srv)
	first.ok(t, "1\n", "add", "password", "GitHub")

	second := login(t, srv)
	second.ok(t, "", "--offline", "edit", "GitHub", "--login", "второе")
	first.ok(t, "", "edit", "GitHub", "--login", "первое")

	r := second.run(t, "", "list")
	contains(t, r.stderr, "Внимание: запись «GitHub» изменена и здесь, и на другом устройстве")
	contains(t, r.stdout, "первое", "второе", "GitHub (конфликт ")
}

func TestTLS(t *testing.T) {
	srv := servertest.StartTLS(t)
	c := newClient(t)

	if r := c.run(t, "", "register", "--server", srv.Address, "--login", "alice"); r.code != 1 || !strings.Contains(r.stderr, "certificate") {
		t.Errorf("register with unknown certificate = %+v, want an error about the certificate", r)
	}

	c.ok(t, "", "register", "--server", srv.Address, "--login", "alice", "--ca-cert", writeFile(t, "ca.pem", srv.CACert))
	// Сертификат сохраняется, поэтому в других командах указывать его не нужно.
	c.ok(t, "p\n", "add", "password", "GitHub")
	lacks(t, c.ok(t, "", "list"), "не синхронизирована")
	lacks(t, c.ok(t, "", "status"), "не шифруется")
}

func TestErrors(t *testing.T) {
	srv := servertest.Start(t)
	c := register(t, srv)
	c.ok(t, "p\n", "add", "password", "GitHub")
	c.ok(t, "p\n", "add", "password", "Двойник")
	c.ok(t, "p\n", "add", "password", "Двойник")
	c.ok(t, "t\n", "add", "text", "Заметка")

	existing := writeFile(t, "existing", []byte("x"))
	huge := writeFile(t, "huge", make([]byte, secret.MaxContentSize+1))
	stranger := newClient(t)

	tests := []struct {
		name   string
		client *client
		input  string
		args   []string
		want   string
	}{
		{name: "вход не выполнен", client: stranger, args: []string{"list"}, want: "gophkeeper login"},
		{name: "неизвестная команда", args: []string{"lst"}, want: "lst"},
		{name: "нет названия", args: []string{"get"}, want: "нужен один аргумент"},
		{name: "название без кавычек", args: []string{"get", "два", "слова"}, want: "в кавычки"},
		{name: "нет такой записи", args: []string{"get", "GitLab"}, want: "запись не найдена"},
		{name: "записей несколько", args: []string{"get", "Двойник"}, want: "подходит несколько записей"},
		{name: "нет такого поля", args: []string{"get", "GitHub", "--field", "cvv"}, want: "есть name, meta, login, password"},
		{name: "несовместимые флаги", args: []string{"get", "GitHub", "--field", "login", "--show"}, want: "show"},
		{name: "код для пароля", args: []string{"code", "GitHub"}, want: "только у записей типа otp"},
		{name: "пароль в файл", args: []string{"get", "GitHub", "-o", "file"}, want: "только записи типов"},
		{name: "файл уже есть", args: []string{"get", "Заметка", "-o", existing}, want: "файл уже существует"},
		{name: "нет каталога для файла", args: []string{"get", "Заметка", "-o", filepath.Join(existing, "file")}, want: "не удалось создать файл"},
		{name: "неизвестный тип в списке", args: []string{"list", "--type", "note"}, want: "неизвестный тип данных"},
		{name: "ввод закончился", args: []string{"add", "password", "X"}, want: "«Пароль» не указано"},
		{name: "пустой пароль", input: "\n", args: []string{"add", "password", "X"}, want: "пароль не может быть пустым"},
		{name: "файл не указан", args: []string{"add", "binary", "X"}, want: "--file"},
		{name: "файла нет", args: []string{"add", "binary", "X", "--file", "missing"}, want: "не удалось открыть файл"},
		{name: "файл пуст", args: []string{"add", "text", "X", "--file", writeFile(t, "empty", nil)}, want: "текст не может быть пустым"},
		{name: "файл слишком велик", args: []string{"add", "binary", "X", "--file", huge}, want: "не должно превышать 10 МиБ"},
		{name: "некорректный период", input: "JBSWY3DPEHPK3PXP\n", args: []string{"add", "otp", "X", "--period", "минута"}, want: "минута"},
		{name: "нечего менять", args: []string{"edit", "GitHub"}, want: "не указано, что изменить"},
		{name: "чужое поле", args: []string{"edit", "GitHub", "--holder", "ALICE"}, want: "нет такого поля"},
		{name: "файл вместо пароля", args: []string{"edit", "GitHub", "--file", existing}, want: "только для типов"},
		{name: "файла для изменения нет", args: []string{"edit", "Заметка", "--file", "missing"}, want: "не удалось открыть файл"},
		{name: "новый пароль не введён", args: []string{"edit", "GitHub", "--password"}, want: "«Пароль» не указано"},
		{name: "пустое название", args: []string{"edit", "GitHub", "--name", " "}, want: "должно быть название"},
		{name: "удаление неизвестной записи", args: []string{"delete", "GitLab", "--yes"}, want: "запись не найдена"},
		{name: "синхронизация без связи", args: []string{"sync", "--offline"}, want: "--offline"},
		{name: "вход без связи", args: []string{"login", "--offline"}, want: "--offline"},
		{name: "интерфейс без терминала", args: []string{"tui"}, want: "только в терминале"},
		{name: "второй вход", args: []string{"register", "--login", "bob"}, want: "gophkeeper logout"},
		{name: "логин не введён", client: stranger, args: []string{"login"}, want: "«Логин» не указано"},
		{name: "сертификата нет", client: stranger, args: []string{"login", "--login", "bob", "--ca-cert", "missing"}, want: "не удалось прочитать сертификат"},
		{name: "сертификат без шифрования", client: stranger, args: []string{"login", "--login", "bob", "--ca-cert", existing, "--insecure"}, want: "--insecure нельзя"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			target := tt.client
			if target == nil {
				target = c
			}

			r := target.run(t, tt.input, tt.args...)
			if r.code != 1 || !strings.HasPrefix(r.stderr, "Ошибка: ") || !strings.Contains(r.stderr, tt.want) {
				t.Errorf("%q = %+v, want an error that mentions %q", tt.args, r, tt.want)
			}
		})
	}
}

// TestPasswordSources проверяет, откуда берётся мастер-пароль, если его не
// спросить с терминала.
func TestPasswordSources(t *testing.T) {
	srv := servertest.Start(t)
	c := register(t, srv)
	c.env = nil

	contains(t, c.ok(t, password+"\ns3cr3t\n", "add", "password", "GitHub"), "GitHub")

	if got := c.ok(t, password+"\n", "get", "GitHub", "-f", "password"); got != "s3cr3t\n" {
		t.Errorf("password = %q", got)
	}

	if r := c.run(t, "wrong password\n", "list"); r.code != 1 || !strings.Contains(r.stderr, "неверный мастер-пароль") {
		t.Errorf("wrong password = %+v", r)
	}

	if r := c.run(t, "", "list"); r.code != 1 || !strings.Contains(r.stderr, "«Мастер-пароль» не указано") {
		t.Errorf("missing password = %+v", r)
	}

	bob := &client{dir: t.TempDir(), env: map[string]string{"GOPHKEEPER_SERVER": srv.Address, "GOPHKEEPER_INSECURE": "true"}}
	contains(t, bob.ok(t, "bob\n"+password+"\n", "register"), "Учётная запись создана")
	contains(t, bob.ok(t, "", "status"), "bob")
}

// TestEnvLoginDoesNotLeak проверяет, что логин учётной записи из переменной
// окружения не попадает в логин сохраняемого пароля.
func TestEnvLoginDoesNotLeak(t *testing.T) {
	c := register(t, servertest.Start(t))
	c.env["GOPHKEEPER_LOGIN"] = "alice"
	c.ok(t, "p\n", "add", "password", "Wi-Fi")

	if got := c.ok(t, "", "get", "Wi-Fi", "-f", "login"); got != "\n" {
		t.Errorf("record login = %q, want it empty", got)
	}
}

// TestControlCharacters проверяет, что содержимое записи не может управлять
// терминалом, но сохраняется без изменений.
func TestControlCharacters(t *testing.T) {
	const content = "до\x1b[2Jпосле\tтабуляция"

	c := register(t, servertest.Start(t))
	c.ok(t, content, "add", "text", "Заметка")

	shown := c.ok(t, "", "get", "Заметка", "--show")
	contains(t, shown, "до[2Jпосле    табуляция")
	lacks(t, shown, "\x1b", "\t")

	if got := c.ok(t, "", "get", "Заметка", "-o", "-"); got != content {
		t.Errorf("content = %q, want %q", got, content)
	}
}

// TestDefaultDataDir проверяет, где лежат данные, если каталог не указан.
func TestDefaultDataDir(t *testing.T) {
	home := t.TempDir()
	// Откуда берётся каталог настроек, зависит от системы.
	for _, name := range []string{"AppData", "XDG_CONFIG_HOME", "HOME"} {
		t.Setenv(name, home)
	}

	config, err := os.UserConfigDir()
	if err != nil || !strings.HasPrefix(config, home) {
		t.Fatalf("UserConfigDir() = %q, %v; want a directory inside %q", config, err, home)
	}

	srv := servertest.Start(t)
	c := newClient(t)
	c.dir = ""
	c.ok(t, "", "register", "--server", srv.Address, "--insecure", "--login", "alice")

	if _, err := os.Stat(filepath.Join(config, "gophkeeper", "vault.db")); err != nil {
		t.Errorf("vault is not in the default directory: %v", err)
	}
}

func TestVersionAndHelp(t *testing.T) {
	c := newClient(t)
	contains(t, c.ok(t, "", "version"), "Версия: v1.2.3", "Дата сборки: 2026-12-28")
	contains(t, c.ok(t, "", "--help"), "register", "add", "GOPHKEEPER_DATA_DIR", "GOPHKEEPER_MASTER_PASSWORD")
	contains(t, c.ok(t, "", "add", "--help"), "password", "text", "binary", "card", "otp")
	contains(t, c.ok(t, "", "add", "otp", "--help"), "--issuer", "SHA1, SHA256 или SHA512")

	// Секретные значения нельзя передать во флаге, поэтому его и не должно быть.
	lacks(t, c.ok(t, "", "add", "password", "--help"), "--password")
	lacks(t, c.ok(t, "", "add", "card", "--help"), "--cvv", "--number")
}
