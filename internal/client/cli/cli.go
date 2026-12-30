// Package cli содержит команды клиента GophKeeper: разбирает флаги, задаёт
// вопросы пользователю и показывает ему результат. Всю работу с данными выполняет
// пакет vault.
//
// Результат команды печатается в стандартный вывод, а вопросы, пояснения и
// предупреждения — в поток ошибок, поэтому вывод можно передать другой программе.
//
// Секретные значения нельзя указать во флаге: они остались бы в истории оболочки
// и были бы видны в списке процессов. Их клиент спрашивает или читает из
// стандартного ввода.
package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/Vortex-art-01/GophKeeper/internal/buildinfo"
	"github.com/Vortex-art-01/GophKeeper/internal/client/localstore"
	"github.com/Vortex-art-01/GophKeeper/internal/client/remote"
	"github.com/Vortex-art-01/GophKeeper/internal/client/vault"
	"github.com/Vortex-art-01/GophKeeper/internal/cmdline"
)

// passwordVariable — переменная окружения с мастер-паролем. Нужна скриптам.
const passwordVariable = "GOPHKEEPER_MASTER_PASSWORD"

// app хранит то, что общее у всех команд.
type app struct {
	lookup  cmdline.LookupEnv
	dataDir string
	offline bool
}

// New возвращает корневую команду клиента. Переменные окружения она ищет функцией
// lookup.
func New(info buildinfo.Info, lookup cmdline.LookupEnv) *cobra.Command {
	a := &app{lookup: lookup}

	root := &cobra.Command{
		Use:   "gophkeeper",
		Short: "Менеджер паролей GophKeeper",
		Long: "GophKeeper хранит пароли, тексты, файлы, банковские карты и секреты одноразовых\n" +
			"кодов. Данные шифруются на этом устройстве мастер-паролем, а сервер хранит их и\n" +
			"передаёт на другие ваши устройства, но прочитать не может.\n\n" +
			"Мастер-пароль клиент спрашивает при запуске команды. Для скриптов его можно\n" +
			"передать в переменной " + passwordVariable + ".",
		Example: `  gophkeeper register --server keeper.example.com --login alice
  gophkeeper add password GitHub --login alice --meta https://github.com
  gophkeeper get GitHub --show
  gophkeeper tui`,
	}

	flags := root.PersistentFlags()
	flags.StringVar(&a.dataDir, "data-dir", "", "`каталог` с данными на этом устройстве (по умолчанию в профиле пользователя)")
	flags.BoolVar(&a.offline, "offline", false, "работать без связи с сервером")
	cmdline.BindEnv(flags, "data-dir", "offline")

	root.AddCommand(
		a.registerCommand(),
		a.loginCommand(),
		a.logoutCommand(),
		a.statusCommand(),
		a.syncCommand(),
		a.addCommand(),
		a.listCommand(),
		a.getCommand(),
		a.codeCommand(),
		a.editCommand(),
		a.deleteCommand(),
		a.tuiCommand(),
	)
	cmdline.Setup(root, info, lookup)

	return root
}

// manager возвращает объект, который управляет данными в выбранном каталоге.
func (a *app) manager() (*vault.Manager, error) {
	dir := a.dataDir
	if dir == "" {
		config, err := os.UserConfigDir()
		if err != nil {
			return nil, fmt.Errorf("не удалось найти каталог для данных, укажите его во флаге --data-dir: %w", err)
		}

		dir = filepath.Join(config, "gophkeeper")
	}

	return vault.NewManager(localstore.New(dir), nil), nil
}

// session — открытое хранилище и всё, что нужно команде для работы с ним.
type session struct {
	*console

	vault *vault.Vault
	// offline — обращаться к серверу не нужно или уже бесполезно.
	offline bool
}

// open спрашивает мастер-пароль и открывает хранилище.
func (a *app) open(cmd *cobra.Command) (*session, error) {
	manager, err := a.manager()
	if err != nil {
		return nil, err
	}

	// Пока вход не выполнен, спрашивать пароль незачем.
	if _, err := manager.Status(); err != nil {
		return nil, err
	}

	con := newConsole(cmd)

	password, err := a.masterPassword(cmd.Context(), con)
	if err != nil {
		return nil, err
	}
	defer clear(password)

	v, err := manager.Unlock(password)
	if err != nil {
		return nil, err
	}

	return &session{console: con, vault: v, offline: a.offline}, nil
}

// masterPassword берёт мастер-пароль из переменной окружения, а если её нет —
// спрашивает.
func (a *app) masterPassword(ctx context.Context, con *console) ([]byte, error) {
	if password, ok := a.lookup(passwordVariable); ok {
		return []byte(password), nil
	}

	return con.askHidden(ctx, "Мастер-пароль")
}

// withVault возвращает обработчик команды, которая работает с записями. К её
// началу хранилище уже открыто и синхронизировано.
func (a *app) withVault(run func(ctx context.Context, s *session, args []string) error) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		s, err := a.open(cmd)
		if err != nil {
			return err
		}
		defer s.vault.Close()

		if err := s.sync(cmd.Context()); err != nil {
			return err
		}

		return run(cmd.Context(), s, args)
	}
}

// sync обменивается данными с сервером. Если это не удалось, команда всё равно
// продолжает работу: данные есть и на этом устройстве.
func (s *session) sync(ctx context.Context) error {
	if s.offline {
		return nil
	}

	report, err := s.vault.Sync(ctx)
	s.warnAll(report.Conflicts)

	switch {
	case err == nil:
		return nil
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.Is(err, remote.ErrUnavailable):
		s.offline = true
	}

	s.warn(fmt.Sprintf("синхронизация не удалась, показаны данные этого устройства: %v", err))

	return nil
}

// saved отправляет изменение записи id на сервер и сообщает о нём. На этом
// устройстве оно уже сохранено, поэтому сказать о нём нужно, даже если отправку
// прервали.
//
// Если сервер не подтвердил изменение, он всё равно мог его получить: теряются и
// ответы. Поэтому клиент говорит только то, что знает, и советует sync: повторная
// команда add создала бы вторую такую же запись.
func (s *session) saved(ctx context.Context, id, format string, args ...any) error {
	err := s.sync(ctx)

	fmt.Fprintf(s.out, format+"\n", args...)

	pending, checkErr := s.vault.Pending(id)
	if pending {
		s.note("Изменение сохранено на этом устройстве, но сервер его не подтвердил.")
		s.note("Повторять команду не нужно: чтобы отправить изменение, выполните gophkeeper sync.")
	}

	return errors.Join(err, checkErr)
}
