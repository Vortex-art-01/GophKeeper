// Package cmdline собирает то общее, что есть у командных строк клиента и
// сервера: справку на русском, команду version, чтение флагов из переменных
// окружения и вывод ошибок.
package cmdline

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/Vortex-art-01/GophKeeper/internal/buildinfo"
)

// LookupEnv ищет переменную окружения по имени. Обычно это [os.LookupEnv].
type LookupEnv func(name string) (string, bool)

// Setup завершает настройку корневой команды, к которой уже добавлены все
// подкоманды: переводит справку, добавляет команду и флаг version и включает
// чтение флагов, отмеченных в [BindEnv], из переменных окружения.
func Setup(root *cobra.Command, info buildinfo.Info, lookup LookupEnv) {
	// Этот текст Windows показывает, если программу запустили двойным щелчком.
	cobra.MousetrapHelpText = "Это программа для командной строки.\n\nОткройте PowerShell или cmd.exe и запустите её оттуда.\n"

	root.SilenceErrors = true
	root.SilenceUsage = true
	root.Version = info.String()
	root.SetVersionTemplate("{{.Version}}\n")
	root.AddCommand(&cobra.Command{
		Use:   "version",
		Short: "Показать версию и дату сборки",
		Args:  NoArgs,
		Run: func(cmd *cobra.Command, _ []string) {
			fmt.Fprintln(cmd.OutOrStdout(), info)
		},
	})

	translate(root)
	setupTree(root)

	root.PersistentPreRunE = func(cmd *cobra.Command, _ []string) error {
		return applyEnv(cmd.Flags(), lookup)
	}
}

// Main выполняет команду с аргументами командной строки и завершает процесс. По
// сигналам SIGINT и SIGTERM контекст команды отменяется, чтобы она успела
// закончить работу.
func Main(root *cobra.Command) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := Run(ctx, root, os.Args[1:])

	stop()
	os.Exit(code)
}

// Коды завершения процесса.
const (
	exitError = 1

	// exitInterrupted — принятый в оболочках код для программы, которую прервали
	// нажатием Ctrl+C.
	exitInterrupted = 130
)

// Run выполняет команду с аргументами args и возвращает код завершения
// процесса. Ошибку печатает в поток ошибок команды.
func Run(ctx context.Context, root *cobra.Command, args []string) int {
	root.SetArgs(args)

	err := root.ExecuteContext(ctx)

	switch {
	case err == nil:
		return 0
	case errors.Is(err, context.Canceled):
		fmt.Fprintln(root.ErrOrStderr(), "Прервано")

		return exitInterrupted
	default:
		fmt.Fprintln(root.ErrOrStderr(), "Ошибка:", err)

		return exitError
	}
}

// setupTree настраивает справку команды и всех её подкоманд и проверку аргументов
// у тех, которые нужны только как родители других.
func setupTree(cmd *cobra.Command) {
	cmd.DisableFlagsInUseLine = true // «[флаги]» добавляет usageTemplate
	cmd.InitDefaultHelpFlag()
	cmd.Flags().Lookup("help").Usage = "показать справку"

	if cmd.HasSubCommands() && !cmd.Runnable() {
		setupGroup(cmd)
	}

	for _, child := range cmd.Commands() {
		setupTree(child)
	}
}

// setupGroup настраивает команду, которая сама ничего не делает: без аргументов
// она показывает справку, а на незнакомую подкоманду отвечает ошибкой. По
// умолчанию cobra и во втором случае показала бы справку и завершилась успешно.
func setupGroup(cmd *cobra.Command) {
	if cmd.Annotations == nil {
		cmd.Annotations = make(map[string]string)
	}

	cmd.Annotations[groupAnnotation] = "true"
	cmd.SuggestionsMinimumDistance = 2

	cmd.Args = func(cmd *cobra.Command, args []string) error {
		if len(args) == 0 {
			return nil
		}

		message := fmt.Sprintf("неизвестная команда «%s %s»", cmd.CommandPath(), args[0])
		if similar := cmd.SuggestionsFor(args[0]); len(similar) > 0 {
			message += ", возможно, имелась в виду " + strings.Join(similar, " или ")
		}

		return errors.New(message + "; список команд: " + cmd.CommandPath() + " --help")
	}
	cmd.RunE = func(cmd *cobra.Command, _ []string) error { return cmd.Help() }
}

// NoArgs проверяет, что команду вызвали без аргументов. От [cobra.NoArgs]
// отличается только языком сообщения.
func NoArgs(cmd *cobra.Command, args []string) error {
	if len(args) == 0 {
		return nil
	}

	return fmt.Errorf("лишний аргумент «%s»; справка: %s --help", args[0], cmd.CommandPath())
}
