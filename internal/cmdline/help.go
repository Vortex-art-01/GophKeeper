package cmdline

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// groupAnnotation отмечает команды, у которых есть только подкоманды. То же имя
// стоит в usageTemplate.
const groupAnnotation = "gophkeeper_group"

// usageTemplate — шаблон справки cobra на русском.
const usageTemplate = `Использование:{{if and .Runnable (not (index .Annotations "gophkeeper_group"))}}
  {{.UseLine}}{{if .HasAvailableFlags}} [флаги]{{end}}{{end}}{{if .HasAvailableSubCommands}}
  {{.CommandPath}} [команда]{{end}}{{if gt (len .Aliases) 0}}

Другие имена:
  {{.NameAndAliases}}{{end}}{{if .HasExample}}

Примеры:
{{.Example}}{{end}}{{if .HasAvailableSubCommands}}

Команды:{{range .Commands}}{{if (or .IsAvailableCommand (eq .Name "help"))}}
  {{rpad .Name .NamePadding }} {{.Short}}{{end}}{{end}}{{end}}{{if .HasAvailableLocalFlags}}

Флаги:
{{flagTable .LocalFlags}}{{end}}{{if .HasAvailableInheritedFlags}}

Общие флаги:
{{flagTable .InheritedFlags}}{{end}}{{if .HasAvailableSubCommands}}

Подробнее о команде: {{.CommandPath}} [команда] --help{{end}}
`

// completionHints подсказывает, как включить автодополнение в текущем сеансе
// каждой из оболочек, которые поддерживает cobra.
var completionHints = map[string]string{
	"bash":       "source <(%s completion bash)",
	"zsh":        "source <(%s completion zsh)",
	"fish":       "%s completion fish | source",
	"powershell": "%s completion powershell | Out-String | Invoke-Expression",
}

// translate переводит то, что cobra выводит сама: справку, ошибки во флагах и
// встроенные команды.
func translate(root *cobra.Command) {
	cobra.AddTemplateFunc("flagTable", flagTable)
	root.SetUsageTemplate(usageTemplate)
	root.SetFlagErrorFunc(flagError)

	root.InitDefaultVersionFlag()
	root.Flags().Lookup("version").Usage = "показать версию и дату сборки"

	root.InitDefaultHelpCmd()
	root.InitDefaultCompletionCmd()

	for _, cmd := range root.Commands() {
		switch cmd.Name() {
		case "help":
			cmd.Use = "help [команда]"
			cmd.Short = "Показать справку о команде"
			cmd.Long = ""
			cmd.Run = nil
			cmd.RunE = showHelp
		case "completion":
			cmd.Short = "Создать скрипт автодополнения для оболочки"
			cmd.Long = "Создать скрипт, с которым оболочка дополняет команды и флаги по клавише Tab."

			for _, shell := range cmd.Commands() {
				translateCompletion(shell, root.Name())
			}
		}
	}
}

// translateCompletion переводит команду, которая создаёт скрипт автодополнения для
// одной из оболочек.
func translateCompletion(cmd *cobra.Command, program string) {
	cmd.Short = "Скрипт для " + cmd.Name()
	cmd.Long = fmt.Sprintf("Создать скрипт автодополнения для %s. Включить его в текущем сеансе:\n\n  "+completionHints[cmd.Name()]+
		"\n\nЧтобы автодополнение работало всегда, добавьте эту строку в файл настроек оболочки.", cmd.Name(), program)
	cmd.Args = NoArgs

	if flag := cmd.Flags().Lookup("no-descriptions"); flag != nil {
		flag.Usage = "не показывать описания команд"
	}
}

// showHelp выводит справку о команде, имя которой передано в аргументах.
func showHelp(cmd *cobra.Command, args []string) error {
	target, rest, err := cmd.Root().Find(args)
	if err != nil {
		return err
	}

	if len(rest) > 0 {
		if err := target.ValidateArgs(rest); err != nil {
			return err
		}
	}

	return target.Help()
}

// flagTable возвращает описание флагов в два столбца. Вариант из pflag не подходит:
// он считает ширину в байтах, и столбцы с русскими словами съезжают.
func flagTable(flags *pflag.FlagSet) string {
	var rows [][2]string

	width := 0

	flags.VisitAll(func(flag *pflag.Flag) {
		if flag.Hidden {
			return
		}

		value, usage := pflag.UnquoteUsage(flag)

		name := "      --" + flag.Name
		if flag.Shorthand != "" {
			name = "  -" + flag.Shorthand + ", --" + flag.Name
		}

		if value != "" {
			name += " " + value
		}

		if !slices.Contains([]string{"", "false", "[]"}, flag.DefValue) {
			usage += " (по умолчанию " + flag.DefValue + ")"
		}

		rows = append(rows, [2]string{name, usage})
		width = max(width, utf8.RuneCountInString(name))
	})

	lines := make([]string, 0, len(rows))
	for _, row := range rows {
		lines = append(lines, fmt.Sprintf("%-*s  %s", width, row[0], row[1]))
	}

	return strings.Join(lines, "\n")
}

// flagError переводит ошибки разбора флагов.
func flagError(cmd *cobra.Command, err error) error {
	var (
		message  string
		unknown  *pflag.NotExistError
		noValue  *pflag.ValueRequiredError
		badValue *pflag.InvalidValueError
	)

	switch {
	case errors.As(err, &unknown) && unknown.GetSpecifiedShortnames() != "":
		message = "неизвестный флаг -" + unknown.GetSpecifiedShortnames()
	case errors.As(err, &unknown):
		message = "неизвестный флаг --" + unknown.GetSpecifiedName()
	case errors.As(err, &noValue):
		message = "у флага --" + noValue.GetFlag().Name + " должно быть значение"
	case errors.As(err, &badValue):
		message = fmt.Sprintf("флаг --%s не принимает значение «%s»", badValue.GetFlag().Name, badValue.GetValue())
	default:
		return err
	}

	return fmt.Errorf("%s; справка: %s --help", message, cmd.CommandPath())
}
