// Package swagger встраивает в сервер описание протокола в формате Swagger
// (OpenAPI 2.0). Документ генерируется из proto-файлов вместе с кодом, поэтому не
// расходится с тем, что сервер делает на самом деле.
package swagger

import _ "embed"

// JSON — описание протокола.
//
//go:embed gophkeeper.swagger.json
var JSON []byte
