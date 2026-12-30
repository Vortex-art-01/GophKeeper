package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/Vortex-art-01/GophKeeper/internal/client/tui"
	"github.com/Vortex-art-01/GophKeeper/internal/client/vault"
	"github.com/Vortex-art-01/GophKeeper/internal/cmdline"
)

// errNoTerminal возвращается, если вместо терминала к вводу подключён файл или
// другая программа.
var errNoTerminal = errors.New("терминальный интерфейс работает только в терминале")

// tuiCommand возвращает команду tui.
func (a *app) tuiCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "tui",
		Short: "Открыть терминальный интерфейс",
		Long: "Открыть хранилище в терминальном интерфейсе: мастер-пароль нужно ввести один раз, а\n" +
			"данные синхронизируются в фоне. Без действий интерфейс закрывается сам.",
		Args: cmdline.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !newConsole(cmd).interactive() {
				return errNoTerminal
			}

			s, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer s.vault.Close()

			return a.showTUI(cmd.Context(), s, tui.Run)
		},
	}
}

// showTUI открывает интерфейс функцией run и ждёт, пока его закроют. Последнее
// изменение к этому времени могло не успеть уйти на сервер, поэтому в конце
// оставшиеся изменения отправляются ещё раз.
func (a *app) showTUI(
	ctx context.Context, s *session, run func(context.Context, *vault.Vault, tui.Options) error,
) error {
	switch err := run(ctx, s.vault, tui.Options{Offline: s.offline}); {
	case errors.Is(err, tui.ErrIdle):
		s.note(err.Error())
	case err != nil:
		return err
	}

	manager, err := a.manager()
	if err != nil {
		return err
	}

	status, err := manager.Status()
	if err != nil || status.Pending == 0 || s.offline {
		return err
	}

	report, err := s.vault.Sync(ctx)
	s.warnAll(report.Conflicts)

	if err != nil && ctx.Err() == nil {
		s.warn(fmt.Sprintf("сервер подтвердил не все изменения: %v. Чтобы отправить остальные, выполните gophkeeper sync", err))
	}

	return ctx.Err()
}
