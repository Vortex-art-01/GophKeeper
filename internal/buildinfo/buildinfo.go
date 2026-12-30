// Package buildinfo формирует сведения о сборке, которые показывают клиент и
// сервер: версию, дату сборки и коммит.
//
// Значения задаёт линкер через переменные пакета main каждого приложения:
//
//	go build -ldflags "-X main.buildVersion=v1.0.0 -X main.buildDate=2026-12-28T12:00:00Z -X main.buildCommit=1bbcb0c" ./cmd/gophkeeper
//
// Готовые команды сборки лежат в Makefile и scripts/build.ps1. Если собрать
// приложение обычным go build, версию и коммит пакет возьмёт из сведений, которые
// Go сам встраивает в бинарник. Дату сборки Go не сохраняет, поэтому без флага
// вместо неё выводится N/A.
package buildinfo

import (
	"cmp"
	"fmt"
	"runtime"
	"runtime/debug"
)

// notAvailable выводится вместо значения, которое узнать не удалось.
const notAvailable = "N/A"

// Info — сведения о сборке. Пустое поле значит, что значение неизвестно.
type Info struct {
	// Version — версия приложения, например v1.0.0.
	Version string
	// Date — дата и время сборки в формате RFC 3339.
	Date string
	// Commit — хеш коммита, из которого собрано приложение.
	Commit string
}

// New собирает сведения о сборке. Значения, которые не задал линкер, он по
// возможности берёт из данных, встроенных в бинарник самим Go.
func New(version, date, commit string) Info {
	info := Info{Version: version, Date: date, Commit: commit}

	if embedded, ok := debug.ReadBuildInfo(); ok {
		info = info.withEmbedded(embedded)
	}

	return info
}

// withEmbedded дополняет пустые поля сведениями, которые встроил Go.
func (i Info) withEmbedded(embedded *debug.BuildInfo) Info {
	i.Version = cmp.Or(i.Version, embedded.Main.Version)

	for _, setting := range embedded.Settings {
		if setting.Key == "vcs.revision" {
			i.Commit = cmp.Or(i.Commit, setting.Value)
		}
	}

	return i
}

// String возвращает сведения о сборке в том виде, в каком их выводит команда
// version, — по строке на значение, без перевода строки в конце. Неизвестное
// значение выводится как N/A.
func (i Info) String() string {
	return fmt.Sprintf("Версия: %s\nДата сборки: %s\nКоммит: %s\nПлатформа: %s/%s, %s",
		cmp.Or(i.Version, notAvailable),
		cmp.Or(i.Date, notAvailable),
		cmp.Or(i.Commit, notAvailable),
		runtime.GOOS, runtime.GOARCH, runtime.Version())
}
