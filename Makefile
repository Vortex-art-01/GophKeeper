# Сборка и проверка GophKeeper. Список целей: make help.
# В Windows без make программы собирает scripts/build.ps1.

VERSION ?= $(shell git describe --tags --always --dirty)
COMMIT  ?= $(shell git rev-parse --short HEAD)
DATE    ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)

LDFLAGS   := -s -w -X main.buildVersion=$(VERSION) -X main.buildDate=$(DATE) -X main.buildCommit=$(COMMIT)
PLATFORMS := windows-amd64 windows-arm64 linux-amd64 linux-arm64 darwin-amd64 darwin-arm64

# Наименьшее покрытие тестами в процентах, с которым проходит make cover.
MIN_COVERAGE := 70

# Каталог, куда make tools ставит buf и его плагины.
TOOLS := $(CURDIR)/bin/tools

.DEFAULT_GOAL := build

.PHONY: help
help: ## показать этот список
	@awk -F ':.*## ' '/^[a-z-]+:.*## / { printf "  %-10s %s\n", $$1, $$2 }' $(firstword $(MAKEFILE_LIST))

.PHONY: build
build: ## собрать клиент и сервер для этой системы в bin/
	go build -trimpath -ldflags "$(LDFLAGS)" -o bin/ ./cmd/...

.PHONY: release
release: $(addprefix release-,$(PLATFORMS)) ## собрать их для Windows, Linux и macOS в dist/

.PHONY: $(addprefix release-,$(PLATFORMS))
$(addprefix release-,$(PLATFORMS)): release-%:
	CGO_ENABLED=0 GOOS=$(word 1,$(subst -, ,$*)) GOARCH=$(word 2,$(subst -, ,$*)) \
		go build -trimpath -ldflags "$(LDFLAGS)" -o dist/$*/ ./cmd/...

.PHONY: test
test: ## выполнить все тесты
	go test $(TESTFLAGS) ./...

.PHONY: cover
cover: ## выполнить тесты и измерить покрытие всей системы
	go test $(TESTFLAGS) -coverpkg=./... -coverprofile=cover.all.out ./...
	@grep -v /internal/proto/ cover.all.out > cover.out
	@go tool cover -func=cover.all.out | awk '/^total:/ { print "Покрытие всей системы: " $$3 }'
	@go tool cover -func=cover.out | awk '/^total:/ { print "Без сгенерированного кода: " $$3; exit ($$3 + 0 < $(MIN_COVERAGE)) }'

.PHONY: lint
lint: ## проверить код анализаторами
	go vet ./...
	go run honnef.co/go/tools/cmd/staticcheck@v0.8.2 ./...
	go run github.com/mgechev/revive@v1.18.0 -config revive.toml -set_exit_status -exclude ./internal/proto/... ./...

.PHONY: tools
tools: ## установить buf и плагины для make generate
	GOBIN="$(TOOLS)" go install github.com/bufbuild/buf/cmd/buf@v1.76.0
	GOBIN="$(TOOLS)" go install google.golang.org/protobuf/cmd/protoc-gen-go@v1.36.12
	GOBIN="$(TOOLS)" go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@v1.6.2
	GOBIN="$(TOOLS)" go install github.com/grpc-ecosystem/grpc-gateway/v2/protoc-gen-grpc-gateway@v2.35.0
	GOBIN="$(TOOLS)" go install github.com/grpc-ecosystem/grpc-gateway/v2/protoc-gen-openapiv2@v2.35.0

.PHONY: generate
generate: ## заново создать код и описание Swagger по api/proto
	PATH="$(TOOLS):$$PATH" buf lint
	PATH="$(TOOLS):$$PATH" buf generate

.PHONY: clean
clean: ## удалить всё, что создают другие цели
	rm -rf bin dist cover.out cover.all.out
