package cli

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/Vortex-art-01/GophKeeper/internal/client/localstore"
	"github.com/Vortex-art-01/GophKeeper/internal/client/remote"
	"github.com/Vortex-art-01/GophKeeper/internal/client/vault"
	"github.com/Vortex-art-01/GophKeeper/internal/secret"
	"github.com/Vortex-art-01/GophKeeper/internal/server/servertest"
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

// questions — все способы получить ответ пользователя.
var questions = map[string]func(ctx context.Context, con *console) (string, error){
	"ask":     func(ctx context.Context, con *console) (string, error) { return con.ask(ctx, "Логин") },
	"askText": func(ctx context.Context, con *console) (string, error) { return con.askText(ctx, "Текст") },
	"askHidden": func(ctx context.Context, con *console) (string, error) {
		answer, err := con.askHidden(ctx, "Пароль")

		return string(answer), err
	},
	"readFile": func(ctx context.Context, con *console) (string, error) {
		content, err := con.readFile(ctx, "-")

		return string(content), err
	},
}

// readerFunc — ввод, который читает функция.
type readerFunc func(p []byte) (int, error)

func (read readerFunc) Read(p []byte) (int, error) { return read(p) }

// TestInterrupt проверяет, что Ctrl+C действует, пока программа ждёт ответа. Само
// чтение прервать нельзя, поэтому начинать после него другое программа не должна:
// оба читали бы один и тот же ввод.
func TestInterrupt(t *testing.T) {
	for name, question := range questions {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var reads atomic.Int32

				// Пользователь ничего не вводит, а через секунду нажимает Ctrl+C.
				testEnd := make(chan struct{})
				defer close(testEnd)

				ctx, cancel := context.WithCancel(t.Context())
				time.AfterFunc(time.Second, cancel)

				con := newScript(ctx, readerFunc(func([]byte) (int, error) {
					reads.Add(1)
					<-testEnd

					return 0, io.EOF
				}))

				if _, err := question(ctx, con); !errors.Is(err, context.Canceled) {
					t.Errorf("%s() = %v, want context.Canceled", name, err)
				}

				for next, question := range questions {
					if _, err := question(ctx, con); !errors.Is(err, context.Canceled) {
						t.Errorf("%s() after the interrupt = %v, want context.Canceled", next, err)
					}
				}

				synctest.Wait()

				if n := reads.Load(); n != 1 {
					t.Errorf("the input is read by %d goroutines at once, want 1", n)
				}
			})
		})
	}
}

// TestInterruptedAnswer проверяет, что недописанный ответ не считается готовым. По
// Ctrl+C ввод заканчивается чуть раньше, чем приходит сигнал.
func TestInterruptedAnswer(t *testing.T) {
	const unfinished = "недопис"

	tests := []struct {
		name   string
		signal time.Duration // через сколько после конца ввода приходит сигнал; 0 — его нет
		want   error
	}{
		{name: "сигнал опоздал", signal: 10 * time.Millisecond, want: context.Canceled},
		{name: "ввод закончился сам"},
	}

	for _, tt := range tests {
		for name, question := range questions {
			t.Run(tt.name+"/"+name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()

					end := func() {
						if tt.signal > 0 {
							time.AfterFunc(tt.signal, cancel)
						}
					}

					con := newScript(ctx, io.MultiReader(strings.NewReader(unfinished), readerFunc(func([]byte) (int, error) {
						end()

						return 0, io.EOF
					})))

					if name == "askHidden" {
						con.readHidden = func(context.Context) ([]byte, error) {
							end()

							return []byte(unfinished), nil
						}
					}

					got, err := question(ctx, con)
					if !errors.Is(err, tt.want) {
						t.Fatalf("%s() = %q, %v; want error %v", name, got, err, tt.want)
					}

					if tt.want == nil && got != unfinished {
						t.Errorf("%s() = %q, want %q", name, got, unfinished)
					}
				})
			})
		}
	}
}

// newScript возвращает консоль команды, которой ответы передаёт скрипт.
func newScript(ctx context.Context, in io.Reader) *console {
	cmd := &cobra.Command{}
	cmd.SetContext(ctx)
	cmd.SetIn(in)
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)

	return newConsole(cmd)
}

// flaky — соединение с настоящим сервером, в котором тест подменяет ответы на
// сохранение записей.
type flaky struct {
	vault.Server

	respond func(id string, saved remote.Saved) (remote.Saved, error)
}

func (f *flaky) Put(ctx context.Context, id string, base int64, payload []byte) (remote.Saved, error) {
	saved, err := f.Server.Put(ctx, id, base, payload)
	if err != nil || f.respond == nil {
		return saved, err
	}

	return f.respond(id, saved)
}

// TestSaved проверяет, что о сохранённом изменении клиент сообщает только то, что
// знает, и что после его совета выполнить sync всё оказывается на месте.
func TestSaved(t *testing.T) {
	tests := []struct {
		name        string
		interrupted bool // отправку прервали
		// own и other — ошибки вместо ответов на сохранение этой записи и другой,
		// которую не отправили раньше.
		own, other error
		want       error
		confirmed  bool
	}{
		{name: "сервер подтвердил", confirmed: true},
		{name: "ответ потерян", own: remote.ErrUnavailable, other: remote.ErrUnavailable},
		{name: "отправку прервали", interrupted: true, want: context.Canceled},
		{name: "сервер отклонил запись", own: remote.ErrRejected},
		{name: "сервер отклонил другую запись", other: remote.ErrRejected, confirmed: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			server := &flaky{}
			manager := vault.NewManager(localstore.New(t.TempDir()), func(opts remote.Options) (vault.Server, error) {
				client, err := remote.Dial(opts)
				server.Server = client

				return server, err
			})
			options := remote.Options{Address: servertest.Start(t).Address, Insecure: true}

			v, err := manager.Register(t.Context(), options, "alice", []byte("correct horse"))
			if err != nil {
				t.Fatalf("Register() returned error: %v", err)
			}
			defer v.Close()

			var rec vault.Record

			for _, name := range []string{"Другая", "GitHub"} {
				if rec, err = v.Add(secret.Secret{Name: name, Payload: &secret.Text{Content: "текст"}}); err != nil {
					t.Fatalf("Add() returned error: %v", err)
				}
			}

			server.respond = func(id string, saved remote.Saved) (remote.Saved, error) {
				if id == rec.ID {
					return saved, tt.own
				}

				return saved, tt.other
			}

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			if tt.interrupted {
				cancel()
			}

			con, screen := terminal("")
			s := &session{console: con, vault: v}

			if err := s.saved(ctx, rec.ID, "Запись «%s» добавлена", rec.Secret.Name); !errors.Is(err, tt.want) {
				t.Errorf("saved() = %v, want %v", err, tt.want)
			}

			if !strings.Contains(screen.String(), "Запись «GitHub» добавлена\n") {
				t.Errorf("screen = %q, want a message about the record", screen)
			}

			for _, text := range []string{"сохранено на этом устройстве", "сервер его не подтвердил", "выполните gophkeeper sync"} {
				if strings.Contains(screen.String(), text) == tt.confirmed {
					t.Errorf("screen = %q, contains %q = %t", screen, text, !tt.confirmed)
				}
			}

			server.respond = nil

			if report, err := v.Sync(t.Context()); err != nil || len(report.Conflicts) != 0 {
				t.Errorf("Sync() = %+v, %v; want no conflicts", report, err)
			}

			if status, err := manager.Status(); err != nil || status.Records != 2 || status.Pending != 0 {
				t.Errorf("Status() = %+v, %v; want 2 records and nothing pending", status, err)
			}
		})
	}
}
