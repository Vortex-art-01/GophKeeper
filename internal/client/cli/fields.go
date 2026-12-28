package cli

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/spf13/pflag"

	"github.com/Vortex-art-01/GophKeeper/internal/secret"
)

// Имена флагов, которые не связаны с полями записи.
const (
	nameFlag = "name"
	metaFlag = "meta"
	fileFlag = "file"
)

// fieldValues — части записи, которые пользователь задал флагами. Флаги полей
// строятся по описанию типа данных, поэтому для нового типа менять здесь ничего
// не нужно.
type fieldValues struct {
	flags *pflag.FlagSet
	name  string
	meta  []string
	file  string
}

// bindNew добавляет флаги для новой записи типа kind.
func (v *fieldValues) bindNew(flags *pflag.FlagSet, kind secret.Kind) {
	v.flags = flags

	for _, field := range fieldsOf(kind) {
		if !field.ReadOnly && !field.Sensitive {
			flags.String(field.Name, field.Value, fieldUsage(field))
		}
	}

	if kind == secret.KindText || kind == secret.KindBinary {
		flags.StringVar(&v.file, fileFlag, "", "`файл` с содержимым; «-» — прочитать его из стандартного ввода")
	}

	flags.StringArrayVarP(&v.meta, metaFlag, "m", nil, "`строка` метаинформации; можно указать несколько раз")
}

// bindEdit добавляет флаги для изменения записи любого типа.
func (v *fieldValues) bindEdit(flags *pflag.FlagSet) {
	v.flags = flags

	for _, kind := range secret.Kinds() {
		for _, field := range fieldsOf(kind) {
			switch {
			case field.ReadOnly || flags.Lookup(field.Name) != nil:
			case field.Sensitive:
				flags.Bool(field.Name, false, "спросить новое значение: "+field.Label)
			default:
				flags.String(field.Name, "", fieldUsage(field))
			}
		}
	}

	flags.StringVar(&v.name, nameFlag, "", "новое `название`")
	flags.StringVar(&v.file, fileFlag, "", "`файл` с новым содержимым; «-» — прочитать его из стандартного ввода")
	flags.StringArrayVarP(&v.meta, metaFlag, "m", nil, "`строка` метаинформации вместо прежней; можно указать несколько раз")
}

// changed сообщает, задан ли хотя бы один флаг из добавленных.
func (v *fieldValues) changed() bool {
	if v.flags.Changed(nameFlag) || v.flags.Changed(metaFlag) || v.flags.Changed(fileFlag) {
		return true
	}

	for _, kind := range secret.Kinds() {
		for _, field := range fieldsOf(kind) {
			if v.flags.Changed(field.Name) {
				return true
			}
		}
	}

	return false
}

// create собирает новую запись. Чего нет во флагах, спрашивает.
func (v *fieldValues) create(ctx context.Context, con *console, kind secret.Kind, name string) (secret.Secret, error) {
	payload, err := secret.New(kind)
	if err != nil {
		return secret.Secret{}, err
	}

	content := secret.Secret{Name: name, Metadata: strings.Join(v.meta, "\n"), Payload: payload}

	switch {
	case v.file != "":
		if err := setFile(ctx, con, payload, v.file); err != nil {
			return content, err
		}

		// Пустой файл — ошибка, а не повод спросить содержимое.
		if err := payload.Validate(); err != nil {
			return content, err
		}
	case kind == secret.KindBinary:
		return content, errors.New("укажите файл во флаге --" + fileFlag)
	}

	if con.interactive() && !v.flags.Changed(metaFlag) {
		if content.Metadata, err = con.ask(ctx, "Метаинформация (необязательно)"); err != nil {
			return content, err
		}
	}

	return content, v.fill(ctx, con, payload)
}

// fill заполняет поля новой записи.
func (v *fieldValues) fill(ctx context.Context, con *console, payload secret.Payload) error {
	for i := range payload.Fields() {
		// Список полей каждый раз запрашивается заново: ссылка otpauth:// задаёт
		// сразу несколько значений.
		field := payload.Fields()[i]
		if field.ReadOnly {
			continue
		}

		value := ""

		if flag := v.flags.Lookup(field.Name); flag != nil && flag.Changed {
			value = flag.Value.String()
		} else {
			// Скрипт не ждёт вопросов о том, что можно не заполнять.
			if field.Value != "" || field.Optional && !con.interactive() {
				continue
			}

			var err error
			if value, err = askField(ctx, con, field); err != nil {
				return err
			}
		}

		if err := payload.SetField(field.Name, value); err != nil {
			return err
		}
	}

	return nil
}

// update меняет части записи, которые заданы флагами.
func (v *fieldValues) update(ctx context.Context, con *console, content *secret.Secret) error {
	if v.flags.Changed(nameFlag) {
		content.Name = v.name
	}

	if v.flags.Changed(metaFlag) {
		content.Metadata = strings.Join(v.meta, "\n")
	}

	if v.file != "" {
		if err := setFile(ctx, con, content.Payload, v.file); err != nil {
			return err
		}
	}

	for _, kind := range secret.Kinds() {
		for _, field := range fieldsOf(kind) {
			if !v.flags.Changed(field.Name) {
				continue
			}

			value := v.flags.Lookup(field.Name).Value.String()

			if field.Sensitive {
				var err error
				if value, err = askField(ctx, con, field); err != nil {
					return err
				}
			}

			if err := content.Payload.SetField(field.Name, value); err != nil {
				return err
			}
		}
	}

	return nil
}

// askField спрашивает значение поля.
func askField(ctx context.Context, con *console, field secret.Field) (string, error) {
	question := field.Label
	if field.Format != "" {
		question += " (" + field.Format + ")"
	}

	if field.Optional {
		question += " (необязательно)"
	}

	switch {
	case field.Multiline:
		return con.askText(ctx, question)
	case field.Sensitive:
		value, err := con.askHidden(ctx, question)

		return string(value), err
	default:
		return con.ask(ctx, question)
	}
}

// setFile заполняет запись содержимым файла.
func setFile(ctx context.Context, con *console, payload secret.Payload, path string) error {
	content, err := con.readFile(ctx, path)
	if err != nil {
		return err
	}

	switch p := payload.(type) {
	case *secret.Binary:
		p.Content = content

		if path != "-" {
			p.FileName = filepath.Base(path)
		}
	case *secret.Text:
		p.Content = string(content)
	default:
		return fmt.Errorf("флаг --%s подходит только для типов %s и %s", fileFlag, secret.KindText, secret.KindBinary)
	}

	return nil
}

// fieldValue возвращает значение поля по имени. Название и метаинформация здесь
// тоже считаются полями.
func fieldValue(content secret.Secret, name string) (string, error) {
	switch name {
	case nameFlag:
		return content.Name, nil
	case metaFlag:
		return content.Metadata, nil
	}

	known := []string{nameFlag, metaFlag}

	for _, field := range content.Payload.Fields() {
		if field.Name == name {
			return field.Value, nil
		}

		known = append(known, field.Name)
	}

	return "", fmt.Errorf("%w: %s; есть %s", secret.ErrUnknownField, name, strings.Join(known, ", "))
}

// fieldsOf возвращает поля типа kind со значениями по умолчанию.
func fieldsOf(kind secret.Kind) []secret.Field {
	payload, err := secret.New(kind)
	if err != nil {
		panic(err) // типы берутся из secret.Kinds, неизвестных среди них нет
	}

	return payload.Fields()
}

// fieldUsage возвращает пояснение к флагу поля.
func fieldUsage(field secret.Field) string {
	if field.Format == "" {
		return "`значение` поля «" + field.Label + "»"
	}

	return "`значение` поля «" + field.Label + "»: " + field.Format
}
