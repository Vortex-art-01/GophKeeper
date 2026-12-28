// Сервер менеджера паролей GophKeeper: регистрирует пользователей, хранит их
// зашифрованные данные и передаёт изменения между клиентами одного владельца.
//
// Данные шифрует клиент, поэтому сервер не может прочитать ни их, ни
// мастер-пароль.
//
// # Запуск
//
//	gophkeeper-server gen-cert --host localhost
//	gophkeeper-server --tls-cert certs/server.crt --tls-key certs/server.key
//
// Каждый флаг можно задать и переменной окружения. Флаг важнее переменной,
// переменная важнее значения по умолчанию:
//
//	-a, --address       GOPHKEEPER_ADDRESS       адрес gRPC; по умолчанию localhost:3200
//	    --http-address  GOPHKEEPER_HTTP_ADDRESS  адрес REST/JSON и Swagger; пустой
//	                                             выключает REST, так и по умолчанию
//	-d, --database-dsn  GOPHKEEPER_DATABASE_DSN  база данных: sqlite:файл или
//	                                             postgres://...; по умолчанию
//	                                             sqlite:gophkeeper.db
//	    --tls-cert      GOPHKEEPER_TLS_CERT      сертификат сервера в формате PEM
//	    --tls-key       GOPHKEEPER_TLS_KEY       закрытый ключ сертификата
//	    --insecure      GOPHKEEPER_INSECURE      не шифровать соединения
//	    --session-ttl   GOPHKEEPER_SESSION_TTL   срок действия сессии; по умолчанию
//	                                             720h, то есть 30 дней
//	    --log-level     GOPHKEEPER_LOG_LEVEL     уровень журнала; по умолчанию INFO
//
// Без сертификата сервер не запустится, пока не указан --insecure.
//
// По сигналам SIGINT и SIGTERM сервер перестаёт принимать запросы, дожидается
// завершения начатых и закрывает базу.
package main

import (
	"os"

	"github.com/Vortex-art-01/GophKeeper/internal/buildinfo"
	"github.com/Vortex-art-01/GophKeeper/internal/cmdline"
	"github.com/Vortex-art-01/GophKeeper/internal/server/cli"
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
