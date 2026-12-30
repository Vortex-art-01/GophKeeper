package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Vortex-art-01/GophKeeper/internal/client/fileio"
	"github.com/Vortex-art-01/GophKeeper/internal/client/vault"
	"github.com/Vortex-art-01/GophKeeper/internal/cmdline"
	"github.com/Vortex-art-01/GophKeeper/internal/secret"
)

// oneArg проверяет, что команде передан ровно один аргумент name.
func oneArg(name string) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if len(args) != 1 {
			return fmt.Errorf("нужен один аргумент — %s; название с пробелами возьмите в кавычки. Справка: %s --help",
				name, cmd.CommandPath())
		}

		return nil
	}
}

// refHelp объясняет, как указать запись.
const refHelp = "Запись можно указать названием, идентификатором или его началом не короче четырёх\nсимволов."

// addCommand возвращает команду add с подкомандой для каждого типа данных.
func (a *app) addCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "add",
		Short: "Добавить запись",
		Long: "Добавить запись одного из типов. Значения, которых нет во флагах, клиент спросит.\n\n" +
			"Пароли, тексты и другие секретные значения во флагах передать нельзя: их увидели\n" +
			"бы другие программы, и они остались бы в истории команд. Скрипт может передать их\n" +
			"через стандартный ввод, по одному в строке.",
		Example: `  gophkeeper add password GitHub --login alice --meta https://github.com
  gophkeeper add text "Коды восстановления" --file codes.txt
  gophkeeper add binary "SSH-ключ" --file ~/.ssh/id_ed25519
  gophkeeper add card "Основная карта" --holder "ALICE SMITH" --expiry 12/30
  gophkeeper add otp GitHub`,
	}

	for _, kind := range secret.Kinds() {
		cmd.AddCommand(a.addKindCommand(kind))
	}

	return cmd
}

// addKindCommand возвращает команду, которая добавляет запись типа kind.
func (a *app) addKindCommand(kind secret.Kind) *cobra.Command {
	var values fieldValues

	cmd := &cobra.Command{
		Use:   string(kind) + " НАЗВАНИЕ",
		Short: kind.Title(),
		Args:  oneArg("название новой записи"),
	}
	values.bindNew(cmd.Flags(), kind)

	cmd.RunE = a.withVault(func(ctx context.Context, s *session, args []string) error {
		content, err := values.create(ctx, s.console, kind, args[0])
		if err != nil {
			return err
		}

		rec, err := s.vault.Add(content)
		if err != nil {
			return err
		}

		return s.saved(ctx, rec.ID, "Запись «%s» добавлена, её идентификатор %s", rec.Secret.Name, rec.ShortID())
	})

	return cmd
}

// editCommand возвращает команду edit.
func (a *app) editCommand() *cobra.Command {
	var values fieldValues

	cmd := &cobra.Command{
		Use:   "edit ЗАПИСЬ",
		Short: "Изменить запись",
		Long: "Изменить указанные во флагах части записи, остальное оставить как есть.\n\n" +
			"Флаги секретных полей значений не принимают: клиент спросит их сам.\n\n" + refHelp,
		Example: `  gophkeeper edit GitHub --login bob --password
  gophkeeper edit "SSH-ключ" --file new_key --meta "сервер сборки"`,
		Args: oneArg("название или идентификатор записи"),
	}
	values.bindEdit(cmd.Flags())

	run := a.withVault(func(ctx context.Context, s *session, args []string) error {
		rec, err := s.find(args[0])
		if err != nil {
			return err
		}

		if err := values.update(ctx, s.console, &rec.Secret); err != nil {
			return err
		}

		updated, err := s.vault.Update(rec)
		if err != nil {
			return err
		}

		if updated.ID != rec.ID {
			s.warn(fmt.Sprintf("запись тем временем изменилась, ваша версия сохранена отдельно как «%s»", updated.Secret.Name))
		}

		return s.saved(ctx, updated.ID, "Запись «%s» изменена", updated.Secret.Name)
	})

	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if !values.changed() {
			return errors.New("не указано, что изменить; список флагов: " + cmd.CommandPath() + " --help")
		}

		return run(cmd, args)
	}

	return cmd
}

// deleteCommand возвращает команду delete.
func (a *app) deleteCommand() *cobra.Command {
	var yes bool

	cmd := &cobra.Command{
		Use:   "delete ЗАПИСЬ",
		Short: "Удалить запись",
		Long:  "Удалить запись на всех устройствах. Восстановить её нельзя.\n\n" + refHelp,
		Args:  oneArg("название или идентификатор записи"),
		RunE: a.withVault(func(ctx context.Context, s *session, args []string) error {
			item, err := s.vault.Find(args[0])
			if err != nil {
				return err
			}

			if !yes {
				if err := s.confirm(ctx, fmt.Sprintf("Удалить запись «%s» (%s)?", itemName(item), item.ShortID())); err != nil {
					return err
				}
			}

			if err := s.vault.Delete(item.ID); err != nil {
				return err
			}

			return s.saved(ctx, item.ID, "Запись «%s» удалена", itemName(item))
		}),
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "не спрашивать подтверждения")

	return cmd
}

// listCommand возвращает команду list.
func (a *app) listCommand() *cobra.Command {
	var kindName, query string

	cmd := &cobra.Command{
		Use:   "list",
		Short: "Показать список записей",
		Long:  "Показать список записей. Секретных значений в нём нет.",
		Args:  cmdline.NoArgs,
		RunE: a.withVault(func(_ context.Context, s *session, _ []string) error {
			var kind secret.Kind

			if kindName != "" {
				var err error
				if kind, err = secret.ParseKind(kindName); err != nil {
					return err
				}
			}

			items, err := s.vault.List()
			if err != nil {
				return err
			}

			return s.printItems(items, func(item vault.Item) bool {
				return (kind == "" || item.Kind == kind) && item.Matches(query)
			})
		}),
	}

	flags := cmd.Flags()
	flags.StringVarP(&kindName, "type", "t", "", "`тип` записей, которые показать: "+kindNames())
	flags.StringVar(&query, "search", "", "показать только записи, где в названии, описании или метаинформации есть `строка`")

	return cmd
}

// getCommand возвращает команду get.
func (a *app) getCommand() *cobra.Command {
	var (
		show   bool
		field  string
		output string
	)

	cmd := &cobra.Command{
		Use:   "get ЗАПИСЬ",
		Short: "Показать запись",
		Long: "Показать запись. Секретные значения скрыты, пока не указан флаг --show.\n\n" +
			"С флагом --field выводится одно значение и ничего больше — так его удобно передать\n" +
			"другой программе. Кроме полей записи, доступны name и meta.\n\n" + refHelp,
		Example: `  gophkeeper get GitHub --show
  gophkeeper get GitHub --field password
  gophkeeper get "SSH-ключ" --output id_ed25519`,
		Args: oneArg("название или идентификатор записи"),
		RunE: a.withVault(func(_ context.Context, s *session, args []string) error {
			rec, err := s.find(args[0])
			if err != nil {
				return err
			}

			switch {
			case output != "":
				return s.saveContent(rec.Secret.Payload, output)
			case field != "":
				value, err := fieldValue(rec.Secret, field)
				if err != nil {
					return err
				}

				fmt.Fprintln(s.out, value)

				return nil
			default:
				return s.printRecord(rec, show)
			}
		}),
	}

	flags := cmd.Flags()
	flags.BoolVar(&show, "show", false, "показать секретные значения")
	flags.StringVarP(&field, "field", "f", "", "`поле`, значение которого вывести")
	flags.StringVarP(&output, "output", "o", "", "новый `файл`, в который сохранить содержимое; «-» — вывести его на экран")
	cmd.MarkFlagsMutuallyExclusive("show", "field", "output")

	return cmd
}

// codeCommand возвращает команду code.
func (a *app) codeCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "code ЗАПИСЬ",
		Short: "Показать одноразовый код",
		Long:  "Вычислить одноразовый код для записи типа otp.\n\n" + refHelp,
		Args:  oneArg("название или идентификатор записи"),
		RunE: a.withVault(func(_ context.Context, s *session, args []string) error {
			rec, err := s.find(args[0])
			if err != nil {
				return err
			}

			otp, ok := rec.Secret.Payload.(*secret.OTP)
			if !ok {
				return fmt.Errorf("одноразовые коды есть только у записей типа %s", secret.KindOTP)
			}

			now := time.Now()

			code, err := otp.Code(now)
			if err != nil {
				return err
			}

			fmt.Fprintln(s.out, code.Value)
			s.note(fmt.Sprintf("Действует ещё %d с", int(code.ExpiresAt.Sub(now).Seconds())+1))

			return nil
		}),
	}
}

// find возвращает запись по названию или идентификатору.
func (s *session) find(ref string) (vault.Record, error) {
	item, err := s.vault.Find(ref)
	if err != nil {
		return vault.Record{}, err
	}

	return s.vault.Get(item.ID)
}

// saveContent сохраняет содержимое записи в новый файл.
func (s *session) saveContent(payload secret.Payload, path string) error {
	var content []byte

	switch p := payload.(type) {
	case *secret.Binary:
		content = p.Content
	case *secret.Text:
		content = []byte(p.Content)
	default:
		return fmt.Errorf("сохранить в файл можно только записи типов %s и %s", secret.KindBinary, secret.KindText)
	}

	if path == "-" {
		_, err := s.out.Write(content)

		return err
	}

	if err := fileio.Create(path, content); err != nil {
		return err
	}

	s.note("Сохранено в " + path)

	return nil
}

// kindNames перечисляет типы данных через запятую.
func kindNames() string {
	names := make([]string, 0, len(secret.Kinds()))
	for _, kind := range secret.Kinds() {
		names = append(names, string(kind))
	}

	return strings.Join(names, ", ")
}
