// Клиент менеджера паролей GophKeeper для Windows, Linux и macOS.
//
// Хранит пары логин и пароль, тексты, файлы, данные банковских карт и секреты
// одноразовых кодов. Данные шифруются на устройстве пользователя, а сервер
// передаёт их на другие его устройства, не имея возможности прочитать.
//
// # Начало работы
//
// Новый пользователь создаёт учётную запись и добавляет данные:
//
//	gophkeeper register --server keeper.example.com --login alice
//	gophkeeper add password GitHub --login alice --meta https://github.com
//
// Существующий пользователь входит на другом устройстве и запрашивает их:
//
//	gophkeeper login --server keeper.example.com --login alice
//	gophkeeper get GitHub --show
//
// # Команды
//
//	register  создать учётную запись
//	login     войти в учётную запись на этом устройстве
//	logout    выйти и удалить данные с этого устройства
//	status    показать, в какую учётную запись выполнен вход
//	sync      обменяться изменениями с сервером
//	add       добавить запись: password, text, binary, card или otp
//	list      показать список записей
//	get       показать запись
//	code      показать одноразовый код
//	edit      изменить запись
//	delete    удалить запись
//	tui       открыть терминальный интерфейс
//	version   показать версию и дату сборки
//
// Подробнее о каждой: gophkeeper [команда] --help.
//
// # Переменные окружения
//
//	GOPHKEEPER_MASTER_PASSWORD  мастер-пароль; если не задана, клиент его спросит
//	GOPHKEEPER_DATA_DIR         каталог с данными на этом устройстве, как --data-dir
//	GOPHKEEPER_OFFLINE          работать без связи с сервером, как --offline
//	GOPHKEEPER_SERVER           адрес сервера для register и login, как --server
//	GOPHKEEPER_LOGIN            логин для register и login, как --login
//	GOPHKEEPER_CA_CERT          сертификат сервера, как --ca-cert
//	GOPHKEEPER_INSECURE         не шифровать соединение, как --insecure
//
// Флаг важнее переменной.
package main

import (
	"os"

	"github.com/Vortex-art-01/GophKeeper/internal/buildinfo"
	"github.com/Vortex-art-01/GophKeeper/internal/client/cli"
	"github.com/Vortex-art-01/GophKeeper/internal/cmdline"
)

// Сведения о сборке. Их задаёт линкер флагом -X, см. пакет buildinfo.
var (
	buildVersion string
	buildDate    string
	buildCommit  string
)

func main() {
	cmdline.Main(cli.New(buildinfo.New(buildVersion, buildDate, buildCommit), os.LookupEnv))
}
