package cli

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/spf13/pflag"

	"github.com/Vortex-art-01/GophKeeper/internal/secret"
)

// terminal возвращает консоль, за которой сидит человек: typed — то, что он
// печатает в обычном режиме, hidden — то, что вводит вслепую.
func terminal(typed string, hidden ...string) (*console, *bytes.Buffer) {
	var screen bytes.Buffer

	return &console{
		in:  bufio.NewReader(strings.NewReader(typed)),
		out: &screen,
		err: &screen,
		readHidden: func(context.Context) ([]byte, error) {
			if len(hidden) == 0 {
				return nil, io.EOF
			}

			answer := hidden[0]
			hidden = hidden[1:]

			return []byte(answer), nil
		},
	}, &screen
}

func noEnv(string) (string, bool) { return "", false }

func TestInteractiveCreate(t *testing.T) {
	tests := []struct {
		name   string
		kind   secret.Kind
		args   []string
		typed  string
		hidden []string
		want   secret.Secret
		screen string
	}{
		{
			name: "логин и пароль", kind: secret.KindPassword,
			typed: "сайт\r\nalice\r\n", hidden: []string{"s3cr3t"},
			want:   secret.Secret{Name: "X", Metadata: "сайт", Payload: &secret.Credentials{Login: "alice", Password: "s3cr3t"}},
			screen: "Метаинформация (необязательно): Логин (необязательно): Пароль: \n",
		},
		{
			name: "часть значений во флагах", kind: secret.KindPassword,
			args: []string{"--login", "alice", "--meta", "сайт"}, hidden: []string{"s3cr3t"},
			want:   secret.Secret{Name: "X", Metadata: "сайт", Payload: &secret.Credentials{Login: "alice", Password: "s3cr3t"}},
			screen: "Пароль: \n",
		},
		{
			name: "необязательное можно пропустить", kind: secret.KindCard,
			typed: "\n\n\n", hidden: []string{"4111111111111111", ""},
			want:   secret.Secret{Name: "X", Payload: &secret.Card{Number: "4111111111111111"}},
			screen: "Метаинформация (необязательно): Номер карты: \nВладелец (необязательно): Срок действия (ММ/ГГ) (необязательно): CVV (необязательно): \n",
		},
		{
			name: "ссылка заполняет остальные поля", kind: secret.KindOTP,
			typed: "\n", hidden: []string{"otpauth://totp/GitHub:alice?secret=JBSWY3DPEHPK3PXP&issuer=GitHub&digits=8"},
			want: secret.Secret{Name: "X", Payload: &secret.OTP{
				Secret: "JBSWY3DPEHPK3PXP", Issuer: "GitHub", Account: "alice", Algorithm: "SHA1", Digits: 8, Period: 30,
			}},
			screen: "Метаинформация (необязательно): Секрет (base32 или ссылка otpauth://): \n",
		},
		{
			name: "текст до конца ввода", kind: secret.KindText,
			typed:  "\nстрока 1\r\nстрока 2\r\n",
			want:   secret.Secret{Name: "X", Payload: &secret.Text{Content: "строка 1\nстрока 2"}},
			screen: "Метаинформация (необязательно): Текст, в конце нажмите " + endOfInputKeys + "\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var values fieldValues

			flags := pflag.NewFlagSet("add", pflag.ContinueOnError)
			values.bindNew(flags, tt.kind)

			if err := flags.Parse(tt.args); err != nil {
				t.Fatalf("Parse() returned error: %v", err)
			}

			con, screen := terminal(tt.typed, tt.hidden...)

			got, err := values.create(t.Context(), con, tt.kind, "X")
			if err != nil {
				t.Fatalf("create() returned error: %v", err)
			}

			if !got.Equal(tt.want) {
				t.Errorf("create() = %+v %+v, want %+v %+v", got, got.Payload, tt.want, tt.want.Payload)
			}

			if screen.String() != tt.screen {
				t.Errorf("screen = %q, want %q", screen, tt.screen)
			}
		})
	}
}

func TestInteractiveCreateStopsAtEndOfInput(t *testing.T) {
	for _, typed := range []string{"", "сайт\n", "сайт\nalice\n"} {
		var values fieldValues

		values.bindNew(pflag.NewFlagSet("add", pflag.ContinueOnError), secret.KindPassword)

		con, _ := terminal(typed)
		if _, err := values.create(t.Context(), con, secret.KindPassword, "X"); err == nil {
			t.Errorf("create() after input %q succeeded", typed)
		}
	}
}

func TestNewMasterPassword(t *testing.T) {
	a := &app{lookup: noEnv}

	con, screen := terminal("", "long password", "long password")
	if got, err := a.newMasterPassword(t.Context(), con); err != nil || string(got) != "long password" {
		t.Errorf("newMasterPassword() = %q, %v", got, err)
	}

	if want := "Мастер-пароль: \nПовторите мастер-пароль: \n"; screen.String() != want {
		t.Errorf("screen = %q, want %q", screen, want)
	}

	con, _ = terminal("", "long password", "long pasword")
	if _, err := a.newMasterPassword(t.Context(), con); !errors.Is(err, errPasswordMismatch) {
		t.Errorf("newMasterPassword() with a typo = %v, want errPasswordMismatch", err)
	}

	for _, answers := range [][]string{nil, {"long password"}} {
		con, _ = terminal("", answers...)
		if _, err := a.newMasterPassword(t.Context(), con); err == nil {
			t.Errorf("newMasterPassword() succeeded after %d answers", len(answers))
		}
	}
}

func TestConfirm(t *testing.T) {
	for answer, want := range map[string]error{
		"y\n": nil, "YES\n": nil, " да \n": nil, "Д\r\n": nil,
		"\n": errNotConfirmed, "n\n": errNotConfirmed, "нет\n": errNotConfirmed,
	} {
		con, _ := terminal(answer)
		if err := con.confirm(t.Context(), "Удалить?"); !errors.Is(err, want) {
			t.Errorf("confirm() after %q = %v, want %v", answer, err, want)
		}
	}

	con, _ := terminal("")
	if err := con.confirm(t.Context(), "Удалить?"); err == nil {
		t.Error("confirm() without an answer succeeded")
	}
}

// TestInterrupt проверяет, что Ctrl+C действует, пока программа ждёт ответа.
func TestInterrupt(t *testing.T) {
	silent, _ := io.Pipe() // пользователь ничего не вводит

	con, _ := terminal("")
	con.in = bufio.NewReader(silent)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	if _, err := con.ask(ctx, "Логин"); !errors.Is(err, context.Canceled) {
		t.Errorf("ask() = %v, want context.Canceled", err)
	}

	if _, err := con.askText(ctx, "Текст"); !errors.Is(err, context.Canceled) {
		t.Errorf("askText() = %v, want context.Canceled", err)
	}
}
