package cmdline

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/pflag"
)

const (
	// envPrefix отличает переменные GophKeeper от чужих.
	envPrefix = "GOPHKEEPER_"

	// envAnnotation отмечает флаги, которые можно задать переменной окружения.
	envAnnotation = "gophkeeper_env"
)

// BindEnv разрешает задавать флаги names переменными окружения. Имя переменной
// получается из имени флага: --database-dsn становится GOPHKEEPER_DATABASE_DSN.
// Явно указанный флаг важнее переменной, переменная важнее значения по
// умолчанию. Имя переменной добавляется к пояснению флага, чтобы его было видно
// в справке.
//
// Остальные флаги переменные не меняют: иначе GOPHKEEPER_LOGIN с логином учётной
// записи подставлялась бы и в логин сохраняемого пароля.
func BindEnv(flags *pflag.FlagSet, names ...string) {
	for _, name := range names {
		flag := flags.Lookup(name)
		if flag == nil {
			panic(fmt.Sprintf("cmdline: flag %q is not defined", name))
		}

		variable := envPrefix + strings.ToUpper(strings.ReplaceAll(name, "-", "_"))
		flag.Usage += " [" + variable + "]"

		if flag.Annotations == nil {
			flag.Annotations = make(map[string][]string)
		}

		flag.Annotations[envAnnotation] = []string{variable}
	}
}

// applyEnv задаёт из переменных окружения отмеченные флаги, которые
// пользователь не указал.
func applyEnv(flags *pflag.FlagSet, lookup LookupEnv) error {
	var errs []error

	flags.VisitAll(func(flag *pflag.Flag) {
		variable := flag.Annotations[envAnnotation]
		if flag.Changed || len(variable) == 0 {
			return
		}

		value, ok := lookup(variable[0])
		if !ok {
			return
		}

		if err := flags.Set(flag.Name, value); err != nil {
			errs = append(errs, fmt.Errorf("флаг --%s не принимает значение «%s» из переменной %s", flag.Name, value, variable[0]))
		}
	})

	return errors.Join(errs...)
}
