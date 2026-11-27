# INET Palantir — alvos de build, teste, pacote, deploy no LXC e ambiente Docker.
# Referência de todos os alvos: docs/operacao/comandos.md.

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
GOSEC_VER    := v2.30.0
GOSEC        := $(TOOLS_DIR)/gosec

# Testes de banco (testcontainers): o ryuk, que remove os contêineres ao fim,
# precisa rodar privilegiado no Podman rootless. Inofensivo no Docker.
export TESTCONTAINERS_RYUK_CONTAINER_PRIVILEGED ?= true

.PHONY: help build test generate check fixtures fmt-check lint vuln gosec tools clean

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

check: fmt-check lint vuln gosec test ## gofmt, golangci-lint, govulncheck, gosec e testes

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

# gosec direto, como no CI: só lê #nosec (não //nolint). Severidade média
# para cima, sem o código gerado.
gosec: $(GOSEC)
	$(GOSEC) -quiet -exclude-generated -severity medium ./...

tools: $(GOLANGCI) $(SQLC) $(GOSEC) ## instala ferramentas fixadas em bin/tools

$(GOLANGCI):
	GOBIN=$(TOOLS_DIR) $(GO) install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_VER)

$(GOSEC):
	GOBIN=$(TOOLS_DIR) $(GO) install github.com/securego/gosec/v2/cmd/gosec@$(GOSEC_VER)

# sqlc usa cgo (pg_query); exige gcc na máquina de desenvolvimento.
$(SQLC):
	GOBIN=$(TOOLS_DIR) CGO_ENABLED=1 $(GO) install github.com/sqlc-dev/sqlc/cmd/sqlc@$(SQLC_VER)

# --- Ambiente Docker local (docs/operacao/ambiente-local.md) ---------------

COMPOSE := docker compose -f deploy/docker/docker-compose.yml
NBSHELL := $(COMPOSE) exec -T netbox /opt/netbox/venv/bin/python /opt/netbox/netbox/manage.py nbshell

SEED_DIR := deploy/docker/seed

.PHONY: docker-build docker-up docker-up-lab docker-base docker-seed docker-token docker-secret docker-palantir docker-test docker-down

docker-build: ## imagem local inet-palantir:dev
	docker build -t inet-palantir:dev --build-arg VERSION=$(VERSION) --build-arg COMMIT=$(COMMIT) .

docker-up: docker-build ## sobe o ambiente local, espera ficar pronto e cria o cadastro base e o token do NetBox
	./deploy/docker/init-local.sh
	$(COMPOSE) up -d
	./deploy/docker/wait-ready.sh 600
	$(MAKE) --no-print-directory docker-base

LAB_CONFIG := deploy/docker/.local/config.lab.yaml

docker-up-lab: docker-build ## como docker-up, lendo Netdisco e LibreNMS de .local/config.lab.yaml
	@test -f $(LAB_CONFIG) || { echo "crie $(LAB_CONFIG) a partir de deploy/docker/palantir/config.lab.example.yaml"; exit 1; }
	./deploy/docker/init-local.sh
	PALANTIR_CONFIG=./.local/config.lab.yaml $(COMPOSE) up -d
	./deploy/docker/wait-ready.sh 600
	$(MAKE) --no-print-directory docker-base

docker-base: ## usuário palantir e token no NetBox local, cadastro base pelo palantir netbox-init e webhook do Palantir
	$(NBSHELL) -c "$$(cat $(SEED_DIR)/base.py)"
	./deploy/docker/netbox-token.sh
	./deploy/docker/netbox-init.sh
	./deploy/docker/netbox-webhook.sh

docker-seed: ## site e devices de exemplo no NetBox local (fixtures dos fakes); depois do docker-up
	$(NBSHELL) -c "$$(cat $(SEED_DIR)/seed.py)"

docker-token: ## recria o token v2 do usuário palantir se o atual não autenticar
	./deploy/docker/netbox-token.sh

# O secrets.yaml local é trocado pelo palantir secret num contêiner de uso
# único, com .local/ montado com escrita; depois o Palantir é reiniciado
# para ler o valor novo. Com docker-up-lab, passe
# PALANTIR_CONFIG=./.local/config.lab.yaml para validar contra o config em uso.
docker-secret: ## troca um segredo local sem exibir o valor: make docker-secret KEY=netdisco_token
	@test -n "$(KEY)" || { echo "informe a chave: make docker-secret KEY=netdisco_token (lista: make docker-palantir ARGS='secret list')"; exit 2; }
	$(if $(PALANTIR_CONFIG),PALANTIR_CONFIG=$(PALANTIR_CONFIG)) $(COMPOSE) run --rm --no-deps \
		-v "$(CURDIR)/deploy/docker/.local:/work:z" palantir \
		secret set $(KEY) --config /etc/inet-palantir/config.yaml --secrets /work/secrets.yaml
	$(COMPOSE) restart palantir

docker-palantir: ## roda um subcomando no contêiner do Palantir: make docker-palantir ARGS="import --apply"
	@test -n "$(ARGS)" || { echo 'informe o comando: make docker-palantir ARGS="check"'; exit 2; }
	$(COMPOSE) exec palantir palantir $(ARGS)

docker-test: ## roteiro de ponta a ponta no ambiente local
	./deploy/docker/smoke.sh

docker-down: ## derruba o ambiente local e apaga os volumes
	$(COMPOSE) down -v

# --- Pacote e deploy no LXC (docs/operacao/deploy-lxc.md) -------------------
# make deploy e make rollback só com pedido explícito, nunca contra produção
# a partir do desenvolvimento.

PKG      := inet-palantir-$(VERSION)
DIST     := dist/$(PKG).tar.gz
SSH_USER ?= root
REMOTE   := /tmp/$(PKG)

.PHONY: package deploy rollback

package: build ## pacote para o LXC em dist/ (binário, unit, scripts e exemplos)
	rm -rf dist/$(PKG) && mkdir -p dist/$(PKG)/bin
	cp bin/palantir dist/$(PKG)/bin/
	cp deploy/lxc/inet-palantir.service deploy/lxc/*.sh deploy/lxc/Caddyfile.example deploy/secrets.example.yaml dist/$(PKG)/
	echo "$(VERSION) $(COMMIT)" > dist/$(PKG)/VERSION
	tar -C dist -czf $(DIST) $(PKG)
	rm -rf dist/$(PKG)
	@echo "pacote: $(DIST)"

deploy: package ## instala no LXC: make deploy HOST=<lxc> (volta sozinho se o /readyz falhar)
	@test -n "$(HOST)" || { echo "informe HOST=<lxc>"; exit 1; }
	scp $(DIST) $(SSH_USER)@$(HOST):/tmp/
	ssh $(SSH_USER)@$(HOST) 'rm -rf $(REMOTE) && tar -C /tmp -xzf /tmp/$(PKG).tar.gz && $(REMOTE)/update.sh'

rollback: ## volta o LXC para o binário anterior: make rollback HOST=<lxc>
	@test -n "$(HOST)" || { echo "informe HOST=<lxc>"; exit 1; }
	scp deploy/lxc/rollback.sh deploy/lxc/lib.sh $(SSH_USER)@$(HOST):/tmp/
	ssh $(SSH_USER)@$(HOST) '/tmp/rollback.sh'

clean: ## remove binários e pacotes gerados
	$(GO) clean
	rm -f bin/palantir
	rm -rf dist
