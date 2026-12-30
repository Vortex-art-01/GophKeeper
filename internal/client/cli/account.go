package cli

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/Vortex-art-01/GophKeeper/internal/client/remote"
	"github.com/Vortex-art-01/GophKeeper/internal/client/vault"
	"github.com/Vortex-art-01/GophKeeper/internal/cmdline"
)

// DefaultServer — адрес сервера, к которому клиент подключается, если пользователь
// не указал другой.
const DefaultServer = "localhost:3200"

// errPasswordMismatch возвращается, если мастер-пароль повторили с ошибкой.
var errPasswordMismatch = errors.New("пароли не совпадают")

// accountFlags — флаги команд register и login.
type accountFlags struct {
	server   string
	caCert   string
	insecure bool
	login    string
}

// bind добавляет флаги команде.
func (f *accountFlags) bind(cmd *cobra.Command) {
	flags := cmd.Flags()
	flags.StringVarP(&f.server, "server", "s", DefaultServer, "`адрес` сервера; порт по умолчанию 3200")
	flags.StringVarP(&f.login, "login", "l", "", "`логин`; если не указан, клиент его спросит")
	flags.StringVar(&f.caCert, "ca-cert", "", "`файл` с сертификатом сервера в формате PEM, если он самоподписанный")
	flags.BoolVar(&f.insecure, "insecure", false, "не шифровать соединение с сервером; только для отладки")
	cmdline.BindEnv(flags, "server", "login", "ca-cert", "insecure")
}

// options возвращает сведения о сервере.
func (f *accountFlags) options() (remote.Options, error) {
	opts := remote.Options{Address: f.server, Insecure: f.insecure}

	if f.caCert == "" {
		return opts, nil
	}

	if f.insecure {
		return opts, errors.New("--insecure нельзя указывать вместе с --ca-cert")
	}

	cert, err := os.ReadFile(f.caCert)
	if err != nil {
		return opts, fmt.Errorf("не удалось прочитать сертификат: %w", err)
	}

	opts.CACert = cert

	return opts, nil
}

// registerCommand возвращает команду register.
func (a *app) registerCommand() *cobra.Command {
	var flags accountFlags

	cmd := &cobra.Command{
		Use:   "register",
		Short: "Создать учётную запись",
		Long: "Создать учётную запись на сервере и войти в неё на этом устройстве.\n\n" +
			"Мастер-пароль не хранится нигде и не передаётся серверу. Если его забыть,\n" +
			"восстановить данные нельзя.",
		Example: "  gophkeeper register --server keeper.example.com --login alice",
		Args:    cmdline.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return a.enter(cmd, flags, a.newMasterPassword, (*vault.Manager).Register,
				"Учётная запись создана. Запомните мастер-пароль: без него данные не восстановить.")
		},
	}
	flags.bind(cmd)

	return cmd
}

// loginCommand возвращает команду login.
func (a *app) loginCommand() *cobra.Command {
	var flags accountFlags

	cmd := &cobra.Command{
		Use:   "login",
		Short: "Войти в учётную запись на этом устройстве",
		Long: "Войти в существующую учётную запись и получить с сервера все её данные.\n\n" +
			"Сведения о сервере сохраняются, указывать их в других командах не нужно.",
		Example: "  gophkeeper login --server keeper.example.com --login alice",
		Args:    cmdline.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return a.enter(cmd, flags, a.masterPassword, (*vault.Manager).Login, "Вход выполнен.")
		},
	}
	flags.bind(cmd)

	return cmd
}

// enter спрашивает логин и пароль, выполняет вход или регистрацию и загружает
// данные.
func (a *app) enter(
	cmd *cobra.Command,
	flags accountFlags,
	askPassword func(context.Context, *console) ([]byte, error),
	enter func(*vault.Manager, context.Context, remote.Options, string, []byte) (*vault.Vault, error),
	message string,
) error {
	if a.offline {
		return errors.New("без связи с сервером войти нельзя, уберите --offline")
	}

	ctx := cmd.Context()

	manager, err := a.manager()
	if err != nil {
		return err
	}

	opts, err := flags.options()
	if err != nil {
		return err
	}

	con := newConsole(cmd)

	login := flags.login
	if login == "" {
		if login, err = con.ask(ctx, "Логин"); err != nil {
			return err
		}
	}

	password, err := askPassword(ctx, con)
	if err != nil {
		return err
	}
	defer clear(password)

	v, err := enter(manager, ctx, opts, login, password)
	if err != nil {
		return err
	}
	defer v.Close()

	fmt.Fprintln(con.out, message)

	return printSync(ctx, con, v)
}

// newMasterPassword спрашивает пароль, который придумал пользователь. Человек
// вводит его вслепую, поэтому второй раз — для проверки.
func (a *app) newMasterPassword(ctx context.Context, con *console) ([]byte, error) {
	password, err := a.masterPassword(ctx, con)
	if err != nil {
		return nil, err
	}

	if _, fromEnv := a.lookup(passwordVariable); fromEnv || !con.interactive() {
		return password, nil
	}

	repeated, err := con.askHidden(ctx, "Повторите мастер-пароль")
	if err != nil {
		return nil, err
	}
	defer clear(repeated)

	if string(password) != string(repeated) {
		return nil, errPasswordMismatch
	}

	return password, nil
}

// logoutCommand возвращает команду logout.
func (a *app) logoutCommand() *cobra.Command {
	var force bool

	cmd := &cobra.Command{
		Use:   "logout",
		Short: "Выйти и удалить данные с этого устройства",
		Long: "Закрыть сессию и удалить данные с этого устройства. На сервере и на других\n" +
			"устройствах они останутся.",
		Args: cmdline.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			manager, err := a.manager()
			if err != nil {
				return err
			}

			if err := manager.Logout(cmd.Context(), force); err != nil {
				return err
			}

			fmt.Fprintln(cmd.OutOrStdout(), "Выход выполнен, данные с этого устройства удалены.")

			return nil
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "выйти, даже если сервер подтвердил не все изменения")

	return cmd
}

// statusCommand возвращает команду status.
func (a *app) statusCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Показать, в какую учётную запись выполнен вход",
		Long:  "Показать учётную запись, сервер и число записей. Мастер-пароль для этого не нужен.",
		Args:  cmdline.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			manager, err := a.manager()
			if err != nil {
				return err
			}

			status, err := manager.Status()
			if err != nil {
				return err
			}

			server := status.Server
			if status.Insecure {
				server += " (соединение не шифруется)"
			}

			t := newTable(cmd.OutOrStdout())
			t.row("Логин:", status.Login)
			t.row("Сервер:", server)
			t.row("Записей:", status.Records)
			t.row("Не синхронизировано изменений:", status.Pending)

			return t.Flush()
		},
	}
}

// syncCommand возвращает команду sync.
func (a *app) syncCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "sync",
		Short: "Обменяться изменениями с сервером",
		Long: "Получить изменения с сервера и отправить свои. Другие команды делают это сами, а\n" +
			"эта нужна, чтобы отправить изменения, накопленные без связи.",
		Args: cmdline.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if a.offline {
				return errors.New("синхронизация без связи с сервером невозможна, уберите --offline")
			}

			s, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer s.vault.Close()

			return printSync(cmd.Context(), s.console, s.vault)
		},
	}
}

// printSync синхронизирует данные и показывает итог.
func printSync(ctx context.Context, con *console, v *vault.Vault) error {
	report, err := v.Sync(ctx)
	con.warnAll(report.Conflicts)

	if err != nil {
		return fmt.Errorf("синхронизация не удалась: %w", err)
	}

	fmt.Fprintf(con.out, "Получено записей: %d, отправлено изменений: %d.\n", report.Received, report.Sent)

	return nil
}
