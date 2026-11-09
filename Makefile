# INET Palantir — alvos de build, teste e qualidade.
# Alvos de banco, Docker e deploy entram nas fases que os implementam (docs/roadmap.md).

SHELL        := /bin/bash
GO           ?= go
VERSION      := $(shell cat VERSION)
COMMIT       := $(shell git rev-parse --short HEAD 2>/dev/null || echo desconhecido)
LDFLAGS      := -s -w -X main.version=$(VERSION) -X main.commit=$(COMMIT)
TOOLS_DIR    := $(CURDIR)/bin/tools
GOLANGCI_VER := v2.15.0
GOLANGCI     := $(TOOLS_DIR)/golangci-lint
SQLC_VER     := v1.31.1
SQLC         := $(TOOLS_DIR)/sqlc

# Testes de banco (testcontainers): o ryuk, que remove os contêineres ao fim,
# precisa rodar privilegiado no Podman rootless. Inofensivo no Docker.
export TESTCONTAINERS_RYUK_CONTAINER_PRIVILEGED ?= true

.PHONY: help build test generate check fmt-check lint vuln tools clean

help: ## lista os alvos
	@grep -E '^[a-z-]+:.*## ' $(MAKEFILE_LIST) | awk -F':.*## ' '{printf "  %-12s %s\n", $$1, $$2}'

build: ## binário estático linux/amd64 em bin/palantir
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 $(GO) build -trimpath -ldflags '$(LDFLAGS)' -o bin/palantir ./cmd/palantir

test: ## testes unitários
	$(GO) test -race -count=1 ./...

generate: $(SQLC) ## gera código (sqlc e clientes de API)
	$(SQLC) generate
	$(GO) generate ./...

check: fmt-check lint vuln test ## gofmt, golangci-lint, govulncheck e testes

fmt-check:
	@out=$$(gofmt -l $$(git ls-files --cached --others --exclude-standard '*.go')); \
	if [ -n "$$out" ]; then echo "arquivos fora do gofmt:"; echo "$$out"; exit 1; fi

lint: $(GOLANGCI)
	$(GOLANGCI) run ./...

vuln:
	$(GO) tool govulncheck ./...

tools: $(GOLANGCI) $(SQLC) ## instala ferramentas fixadas em bin/tools

$(GOLANGCI):
	GOBIN=$(TOOLS_DIR) $(GO) install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_VER)

# sqlc usa cgo (pg_query); exige gcc na máquina de desenvolvimento.
$(SQLC):
	GOBIN=$(TOOLS_DIR) CGO_ENABLED=1 $(GO) install github.com/sqlc-dev/sqlc/cmd/sqlc@$(SQLC_VER)

clean: ## remove binários e pacotes gerados
	$(GO) clean
	rm -f bin/palantir
	rm -rf dist
