// Package cli разбирает командную строку сервера GophKeeper и запускает его.
package cli

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"time"

	"github.com/spf13/cobra"

	"github.com/Vortex-art-01/GophKeeper/internal/buildinfo"
	"github.com/Vortex-art-01/GophKeeper/internal/cmdline"
	"github.com/Vortex-art-01/GophKeeper/internal/server"
	"github.com/Vortex-art-01/GophKeeper/internal/server/certgen"
)

// Ошибки настройки шифрования.
var (
	errNoTLS = errors.New("не задан сертификат: укажите --tls-cert и --tls-key (создать их может команда gen-cert) " +
		"или --insecure, если соединения шифровать не нужно")
	errTLSAndInsecure = errors.New("--insecure нельзя указывать вместе с --tls-cert и --tls-key")
)

// options — значения флагов сервера.
type options struct {
	address     string
	httpAddress string
	databaseDSN string
	tlsCert     string
	tlsKey      string
	insecure    bool
	sessionTTL  time.Duration
	logLevel    slog.Level
}

// New возвращает корневую команду сервера.
func New(info buildinfo.Info, lookup cmdline.LookupEnv) *cobra.Command {
	var opts options

	root := &cobra.Command{
		Use:   "gophkeeper-server",
		Short: "Сервер менеджера паролей GophKeeper",
		Long: "Сервер менеджера паролей GophKeeper: хранит зашифрованные данные пользователей и\n" +
			"передаёт их между клиентами. Прочитать данные сервер не может.",
		Example: `  gophkeeper-server gen-cert --host localhost
  gophkeeper-server --tls-cert certs/server.crt --tls-key certs/server.key
  gophkeeper-server --insecure --http-address localhost:8080
  gophkeeper-server --address :3200 --database-dsn postgres://user:password@localhost:5432/gophkeeper ...`,
		Args: cmdline.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return run(cmd.Context(), opts, cmd.ErrOrStderr())
		},
	}

	flags := root.Flags()
	flags.StringVarP(&opts.address, "address", "a", "localhost:3200", "`адрес` gRPC-сервера")
	flags.StringVar(&opts.httpAddress, "http-address", "",
		"`адрес` REST/JSON и описания Swagger, например localhost:8080; если не указан, REST выключен")
	flags.StringVarP(&opts.databaseDSN, "database-dsn", "d", "sqlite:gophkeeper.db",
		"`база` данных: sqlite:файл или postgres://пользователь:пароль@адрес/база")
	flags.StringVar(&opts.tlsCert, "tls-cert", "", "`файл` с сертификатом сервера в формате PEM")
	flags.StringVar(&opts.tlsKey, "tls-key", "", "`файл` с закрытым ключом сертификата в формате PEM")
	flags.BoolVar(&opts.insecure, "insecure", false, "не шифровать соединения; только для отладки")
	flags.DurationVar(&opts.sessionTTL, "session-ttl", 30*24*time.Hour, "`срок` действия сессии, например 24h")
	flags.TextVar(&opts.logLevel, "log-level", slog.LevelInfo, "`уровень` журнала: DEBUG, INFO, WARN или ERROR")

	cmdline.BindEnv(flags, "address", "http-address", "database-dsn", "tls-cert", "tls-key",
		"insecure", "session-ttl", "log-level")

	root.AddCommand(newGenCertCommand())
	cmdline.Setup(root, info, lookup)

	return root
}

// run запускает сервер и ждёт, пока его не остановят.
func run(ctx context.Context, opts options, stderr io.Writer) error {
	tlsConfig, err := opts.tls()
	if err != nil {
		return err
	}

	if opts.sessionTTL <= 0 {
		return errors.New("срок действия сессии должен быть больше нуля")
	}

	log := slog.New(slog.NewTextHandler(stderr, &slog.HandlerOptions{Level: opts.logLevel}))
	if tlsConfig == nil {
		log.Warn("connections are not encrypted, do not use this mode in production")
	}

	srv, err := server.New(ctx, server.Config{
		Address:     opts.address,
		HTTPAddress: opts.httpAddress,
		DatabaseDSN: opts.databaseDSN,
		TLS:         tlsConfig,
		SessionTTL:  opts.sessionTTL,
	}, log)
	if err != nil {
		return err
	}

	return srv.Run(ctx)
}

// tls загружает сертификат. Если пользователь явно отказался от шифрования,
// возвращает nil.
func (o options) tls() (*tls.Config, error) {
	switch {
	case o.insecure && (o.tlsCert != "" || o.tlsKey != ""):
		return nil, errTLSAndInsecure
	case o.insecure:
		return nil, nil
	case o.tlsCert == "" || o.tlsKey == "":
		return nil, errNoTLS
	}

	cert, err := tls.LoadX509KeyPair(o.tlsCert, o.tlsKey)
	if err != nil {
		return nil, fmt.Errorf("не удалось загрузить сертификат: %w", err)
	}

	return &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS13}, nil
}

// newGenCertCommand возвращает команду, которая выпускает самоподписанный
// сертификат.
func newGenCertCommand() *cobra.Command {
	var (
		dir   string
		hosts []string
		days  int
	)

	cmd := &cobra.Command{
		Use:   "gen-cert",
		Short: "Выпустить самоподписанный сертификат",
		Long: "Выпустить самоподписанный сертификат для разработки или домашнего сервера.\n" +
			"Файл сертификата нужно передать клиентам: они укажут его во флаге --ca-cert.",
		Example: "  gophkeeper-server gen-cert --host keeper.example.com --host 192.168.1.10",
		Args:    cmdline.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if days < 1 {
				return errors.New("срок действия сертификата должен быть не меньше одного дня")
			}

			certPEM, keyPEM, err := certgen.Generate(hosts, time.Now(), time.Duration(days)*24*time.Hour)
			if err != nil {
				return err
			}

			certPath, keyPath, err := certgen.Write(dir, certPEM, keyPEM)
			if err != nil {
				return fmt.Errorf("не удалось сохранить сертификат: %w", err)
			}

			fmt.Fprintf(cmd.OutOrStdout(), "Сертификат: %s\nЗакрытый ключ: %s\n", certPath, keyPath)

			return nil
		},
	}

	flags := cmd.Flags()
	flags.StringVar(&dir, "dir", "certs", "`каталог` для сертификата и ключа")
	flags.StringSliceVar(&hosts, "host", []string{"localhost", "127.0.0.1", "::1"},
		"`имя` или IP-адрес, по которому клиенты обращаются к серверу; можно указать несколько")
	flags.IntVar(&days, "days", 365, "`число` дней, в течение которых сертификат действует")

	return cmd
}
