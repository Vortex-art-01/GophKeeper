package cli

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Vortex-art-01/GophKeeper/internal/client/remote"
	"github.com/Vortex-art-01/GophKeeper/internal/client/tui"
	"github.com/Vortex-art-01/GophKeeper/internal/client/vault"
	"github.com/Vortex-art-01/GophKeeper/internal/secret"
	"github.com/Vortex-art-01/GophKeeper/internal/server/servertest"
)

// TestShowTUI проверяет, что происходит после закрытия интерфейса. Вместо него
// запускается функция, которая добавляет запись и сразу выходит.
func TestShowTUI(t *testing.T) {
	errBroken := errors.New("терминал сломался")

	tests := []struct {
		name    string
		offline bool
		stopped bool  // сервер не работает
		result  error // с чем закрылся интерфейс
		want    error
		note    string
		pending int
	}{
		{name: "изменение отправлено"},
		{name: "интерфейс закрылся сам", result: tui.ErrIdle, note: "10 минут не было действий"},
		{name: "сервер недоступен", stopped: true, note: "Внимание: сервер подтвердил не все изменения", pending: 1},
		{name: "работа без связи", offline: true, pending: 1},
		{name: "ошибка интерфейса", result: errBroken, want: errBroken, pending: 1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := servertest.Start(t)
			a := &app{dataDir: t.TempDir()}

			manager, err := a.manager()
			if err != nil {
				t.Fatalf("manager() returned error: %v", err)
			}

			v, err := manager.Register(t.Context(), remote.Options{Address: srv.Address, Insecure: true}, "alice", []byte("correct horse"))
			if err != nil {
				t.Fatalf("Register() returned error: %v", err)
			}
			defer v.Close()

			if tt.stopped {
				srv.Stop()
			}

			var notes bytes.Buffer

			s := &session{console: &console{err: &notes}, vault: v, offline: tt.offline}
			err = a.showTUI(t.Context(), s, func(_ context.Context, v *vault.Vault, opts tui.Options) error {
				if opts.Offline != tt.offline {
					t.Errorf("interface was started with Offline = %t", opts.Offline)
				}

				if _, err := v.Add(secret.Secret{Name: "Заметка", Payload: &secret.Text{Content: "текст"}}); err != nil {
					t.Errorf("Add() returned error: %v", err)
				}

				return tt.result
			})

			if !errors.Is(err, tt.want) {
				t.Errorf("showTUI() = %v, want %v", err, tt.want)
			}

			if !strings.Contains(notes.String(), tt.note) || (tt.note == "") != (notes.String() == "") {
				t.Errorf("notes = %q, want %q", &notes, tt.note)
			}

			if status, err := manager.Status(); err != nil || status.Pending != tt.pending {
				t.Errorf("Status() = %+v, %v; want %d pending changes", status, err, tt.pending)
			}
		})
	}
}
