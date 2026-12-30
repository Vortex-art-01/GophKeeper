package cmdline_test

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/Vortex-art-01/GophKeeper/internal/buildinfo"
	"github.com/Vortex-art-01/GophKeeper/internal/cmdline"
)

// options — значения флагов пробной программы.
type options struct {
	dsn   string
	ttl   time.Duration
	login string
}

// execute запускает пробную программу и возвращает значения флагов, код
// завершения и всё, что она напечатала.
func execute(t *testing.T, env map[string]string, args ...string) (options, int, string) {
	t.Helper()

	var opts options

	root := &cobra.Command{Use: "app", Short: "Пробная программа", RunE: func(*cobra.Command, []string) error { return nil }}
	root.Flags().StringVar(&opts.dsn, "database-dsn", "sqlite:default.db", "`строка` подключения")
	root.Flags().DurationVar(&opts.ttl, "session-ttl", time.Hour, "`срок` сессии")
	root.Flags().StringVarP(&opts.login, "login", "l", "", "`имя` пользователя")
	root.Flags().Bool("internal", false, "")
	root.Flags().Lookup("internal").Hidden = true
	cmdline.BindEnv(root.Flags(), "database-dsn", "session-ttl")

	cmdline.Setup(root, buildinfo.Info{Version: "v1.2.3", Date: "2026-12-28", Commit: "abc"}, func(name string) (string, bool) {
		value, ok := env[name]
		return value, ok
	})

	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)

	code := cmdline.Run(t.Context(), root, args)

	return opts, code, out.String()
}

func TestEnv(t *testing.T) {
	env := map[string]string{"GOPHKEEPER_DATABASE_DSN": "sqlite:env.db", "GOPHKEEPER_LOGIN": "alice"}

	tests := []struct {
		name string
		env  map[string]string
		args []string
		want string
	}{
		{name: "значение по умолчанию", want: "sqlite:default.db"},
		{name: "переменная", env: env, want: "sqlite:env.db"},
		{name: "флаг важнее переменной", env: env, args: []string{"--database-dsn", "sqlite:flag.db"}, want: "sqlite:flag.db"},
		{name: "пустая переменная тоже задаёт значение", env: map[string]string{"GOPHKEEPER_DATABASE_DSN": ""}, want: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			opts, code, out := execute(t, tt.env, tt.args...)
			if code != 0 {
				t.Fatalf("exit code = %d, output: %s", code, out)
			}

			if opts.dsn != tt.want {
				t.Errorf("--database-dsn = %q, want %q", opts.dsn, tt.want)
			}

			if opts.login != "" {
				t.Errorf("--login = %q was read from the environment without BindEnv", opts.login)
			}
		})
	}
}

func TestInvalidEnv(t *testing.T) {
	_, code, out := execute(t, map[string]string{"GOPHKEEPER_SESSION_TTL": "месяц"})

	if code != 1 {
		t.Errorf("exit code = %d, want 1", code)
	}

	if !strings.Contains(out, "Ошибка:") || !strings.Contains(out, "GOPHKEEPER_SESSION_TTL") {
		t.Errorf("output %q does not explain which variable is wrong", out)
	}
}

func TestBindEnvPanicsOnUnknownFlag(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("BindEnv() accepted a flag that does not exist")
		}
	}()

	cmdline.BindEnv((&cobra.Command{}).Flags(), "typo")
}

func TestVersion(t *testing.T) {
	for _, args := range [][]string{{"version"}, {"--version"}} {
		_, code, out := execute(t, nil, args...)
		if code != 0 {
			t.Errorf("%v: exit code = %d", args, code)
		}

		if !strings.HasPrefix(out, "Версия: v1.2.3\nДата сборки: 2026-12-28\nКоммит: abc\n") {
			t.Errorf("%v printed %q", args, out)
		}
	}
}

func TestHelpIsTranslated(t *testing.T) {
	commands := [][]string{
		{"--help"}, {"help"}, {"help", "help"}, {"help", "version"}, {"version", "--help"},
		{"completion", "--help"}, {"completion", "bash", "--help"}, {"completion", "zsh", "--help"},
		{"completion", "fish", "--help"}, {"completion", "powershell", "--help"},
	}

	for _, args := range commands {
		_, code, out := execute(t, nil, args...)
		if code != 0 || !strings.Contains(out, "Использование:") || !strings.Contains(out, "показать справку") {
			t.Errorf("%q: exit code = %d, output:\n%s", args, code, out)
		}

		for _, english := range []string{"Usage", "Flags", "[flags]", "default", "Available", "help for", "version for", "enerate"} {
			if strings.Contains(strings.ReplaceAll(out, "sqlite:default.db", ""), english) {
				t.Errorf("%q: help contains untranslated %q:\n%s", args, english, out)
			}
		}
	}
}

func TestFlagTable(t *testing.T) {
	_, _, out := execute(t, nil, "--help")

	const want = `
Флаги:
      --database-dsn строка  строка подключения [GOPHKEEPER_DATABASE_DSN] (по умолчанию sqlite:default.db)
  -h, --help                 показать справку
  -l, --login имя            имя пользователя
      --session-ttl срок     срок сессии [GOPHKEEPER_SESSION_TTL] (по умолчанию 1h0m0s)
  -v, --version              показать версию и дату сборки
`
	if !strings.Contains(out, want) {
		t.Errorf("help does not contain the table:\n%s\ngot:\n%s", want, out)
	}
}

func TestGroupCommands(t *testing.T) {
	run := func(args ...string) (int, string) {
		root := &cobra.Command{Use: "app"}
		group := &cobra.Command{Use: "add", Short: "Добавить"}
		group.AddCommand(&cobra.Command{Use: "password", Short: "Пароль", Run: func(*cobra.Command, []string) {}})
		root.AddCommand(group)
		cmdline.Setup(root, buildinfo.Info{}, func(string) (string, bool) { return "", false })

		var out bytes.Buffer
		root.SetOut(&out)
		root.SetErr(&out)

		return cmdline.Run(t.Context(), root, args), out.String()
	}

	tests := []struct {
		name string
		args []string
		code int
		want string
	}{
		{"программа без аргументов", nil, 0, "Использование:\n  app [команда]\n\nКоманды:"},
		{"группа без аргументов", []string{"add"}, 0, "Использование:\n  app add [команда]\n\nКоманды:"},
		{"опечатка в команде", []string{"ad"}, 1, "Ошибка: неизвестная команда «app ad», возможно, имелась в виду add; список команд: app --help\n"},
		{"опечатка в подкоманде", []string{"add", "pasword"}, 1, "Ошибка: неизвестная команда «app add pasword», возможно, имелась в виду password; список команд: app add --help\n"},
		{"справка о группе", []string{"help", "add"}, 0, "Использование:\n  app add [команда]\n\nКоманды:"},
		{"справка с опечаткой", []string{"help", "add", "pasword"}, 1, "Ошибка: неизвестная команда «app add pasword», возможно, имелась в виду password; список команд: app add --help\n"},
		{"ничего похожего", []string{"add", "note"}, 1, "Ошибка: неизвестная команда «app add note»; список команд: app add --help\n"},
		{"существующая команда", []string{"add", "password"}, 0, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if code, out := run(tt.args...); code != tt.code || !strings.Contains(out, tt.want) {
				t.Errorf("exit code = %d, output = %q; want %d, %q", code, out, tt.code, tt.want)
			}
		})
	}
}

func TestRunReportsInterruption(t *testing.T) {
	root := &cobra.Command{Use: "app", RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Context().Err() }}
	cmdline.Setup(root, buildinfo.Info{}, func(string) (string, bool) { return "", false })

	var out bytes.Buffer
	root.SetErr(&out)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	if code := cmdline.Run(ctx, root, nil); code != 130 || out.String() != "Прервано\n" {
		t.Errorf("exit code = %d, output = %q, want 130 and a note", code, out.String())
	}
}

func TestArgumentErrors(t *testing.T) {
	tests := []struct {
		args []string
		want string
	}{
		{[]string{"--no-such-flag"}, "неизвестный флаг --no-such-flag; справка: app --help"},
		{[]string{"version", "-xz"}, "неизвестный флаг -xz; справка: app version --help"},
		{[]string{"--login"}, "у флага --login должно быть значение; справка: app --help"},
		{[]string{"--session-ttl", "месяц"}, "флаг --session-ttl не принимает значение «месяц»; справка: app --help"},
		{[]string{"version", "подробно"}, "лишний аргумент «подробно»; справка: app version --help"},
		{[]string{"help", "version", "подробно"}, "лишний аргумент «подробно»; справка: app version --help"},
		{[]string{"completion", "bash", "x"}, "лишний аргумент «x»; справка: app completion bash --help"},
	}

	for _, tt := range tests {
		if _, code, out := execute(t, nil, tt.args...); code != 1 || out != "Ошибка: "+tt.want+"\n" {
			t.Errorf("%q: exit code = %d, output = %q, want 1 and %q", tt.args, code, out, tt.want)
		}
	}
}
