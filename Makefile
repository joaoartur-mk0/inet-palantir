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

.PHONY: help build test generate check fixtures fmt-check lint vuln tools clean

help: ## lista os alvos
	@grep -E '^[a-z-]+:.*## ' $(MAKEFILE_LIST) | awk -F':.*## ' '{printf "  %-12s %s\n", $$1, $$2}'

build: ## binário estático linux/amd64 em bin/palantir
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 $(GO) build -trimpath -ldflags '$(LDFLAGS)' -o bin/palantir ./cmd/palantir

# -p 1: um pacote por vez. Os pacotes com banco sobem cada um um PostgreSQL
# (testcontainers); em paralelo, o socket do Podman rootless trava e dá
# timeout, e em série o total é até mais rápido.
test: ## testes unitários
	$(GO) test -race -count=1 -p 1 ./...

generate: $(SQLC) ## gera código (sqlc e clientes de API)
	$(SQLC) generate
	$(GO) generate ./...

check: fmt-check lint vuln test ## gofmt, golangci-lint, govulncheck e testes

# Respostas brutas e lista de termos proibidos ficam fora do Git (testdata/README.md).
RAW_DIR := deploy/docker/.local
fixtures: ## regenera testdata/netdisco e testdata/librenms a partir das respostas brutas
	$(GO) run ./tools/anonymize -raw $(RAW_DIR) -out testdata -leaks $(RAW_DIR)/anonymize-leaks.txt \
		$$(test -f $(RAW_DIR)/anonymize-deny.txt && echo -deny $(RAW_DIR)/anonymize-deny.txt)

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

# --- Ambiente Docker local (docs/operacao/ambiente-local.md) ---------------

COMPOSE := docker compose -f deploy/docker/docker-compose.yml
NBSHELL := $(COMPOSE) exec -T netbox /opt/netbox/venv/bin/python /opt/netbox/netbox/manage.py nbshell

.PHONY: docker-build docker-up docker-up-lab docker-seed docker-token docker-test docker-down

docker-build: ## imagem local inet-palantir:dev
	docker build -t inet-palantir:dev --build-arg VERSION=$(VERSION) --build-arg COMMIT=$(COMMIT) .

docker-up: docker-build ## sobe o ambiente local completo e espera ficar pronto
	./deploy/docker/init-local.sh
	$(COMPOSE) up -d
	./deploy/docker/wait-ready.sh 600

LAB_CONFIG := deploy/docker/.local/config.lab.yaml

docker-up-lab: docker-build ## como docker-up, lendo Netdisco e LibreNMS de .local/config.lab.yaml
	@test -f $(LAB_CONFIG) || { echo "crie $(LAB_CONFIG) a partir de deploy/docker/palantir/config.lab.example.yaml"; exit 1; }
	./deploy/docker/init-local.sh
	PALANTIR_CONFIG=./.local/config.lab.yaml $(COMPOSE) up -d
	./deploy/docker/wait-ready.sh 600

docker-seed: ## cadastro base, devices de exemplo e token do usuário palantir no NetBox local
	$(NBSHELL) -c "$$(cat deploy/docker/seed/seed.py)"
	./deploy/docker/netbox-token.sh

docker-token: ## recria o token v2 do usuário palantir se o atual não autenticar
	./deploy/docker/netbox-token.sh

docker-test: ## roteiro de ponta a ponta no ambiente local
	./deploy/docker/smoke.sh

docker-down: ## derruba o ambiente local e apaga os volumes
	$(COMPOSE) down -v

clean: ## remove binários e pacotes gerados
	$(GO) clean
	rm -f bin/palantir
	rm -rf dist
