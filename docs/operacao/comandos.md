# Referência de comandos

> Fontes: `Makefile` e `cmd/palantir/`. Detalhes de cada subcomando em [cli.md](../tecnico/cli.md); ambiente Docker em [ambiente-local.md](ambiente-local.md).

Duas famílias de comando:

- **`make <alvo>`**: roda na máquina do desenvolvedor, na raiz do repositório. Compila, testa e controla o ambiente Docker local.
- **`palantir <comando>`**: o binário do sistema. Roda no LXC de produção, num terminal local (depois de `make build`) ou dentro do contêiner do ambiente Docker.

`make help` lista os alvos com descrição; `palantir --help`, os subcomandos.

## Make

Pré-requisito: Go 1.26 no `PATH` (o `go.mod` fixa `toolchain go1.26.11`; com `GOTOOLCHAIN=auto` o Go baixa essa versão sozinho). Os alvos de Docker exigem Docker ou Podman com `docker compose`.

### Build, testes e qualidade

| Alvo | O que faz | Quando usar |
| --- | --- | --- |
| `make help` | Lista os alvos com descrição | Para lembrar o nome de um alvo |
| `make build` | Binário estático linux/amd64 em `bin/palantir`, com `VERSION` e o commit embutidos (`palantir --version`) | Para rodar o `palantir` fora do Docker |
| `make test` | `go test -race -count=1 -p 1 ./...`. Os pacotes de banco sobem PostgreSQL 16 via testcontainers; `-p 1` roda um pacote por vez, porque em paralelo o Podman rootless trava | Depois de qualquer mudança de código |
| `make check` | `fmt-check`, `lint`, `vuln` e `test`, nessa ordem; para no primeiro que falhar | Antes de todo commit (obrigatório) |
| `make fmt-check` | Falha se algum `.go` do repositório estiver fora do `gofmt` | Parte do `check` |
| `make lint` | `golangci-lint run ./...` com a versão fixada no Makefile | Parte do `check` |
| `make vuln` | `govulncheck ./...` (ferramenta declarada no `go.mod`) | Parte do `check` |
| `make generate` | `sqlc generate` (queries em `queries/`) e `go generate ./...` (cliente NetBox via oapi-codegen) | Depois de mudar `queries/`, `migrations/` ou o filtro do cliente NetBox |
| `make tools` | Instala `golangci-lint` e `sqlc` nas versões fixadas em `bin/tools/` (o `sqlc` exige `gcc`) | Primeira vez numa máquina; os outros alvos instalam sob demanda |
| `make fixtures` | Gera `testdata/netdisco` e `testdata/librenms` a partir das respostas brutas em `deploy/docker/.local/`, anonimizando com `tools/anonymize`. Usa `.local/anonymize-deny.txt` se existir e grava o relatório de vazamentos em `.local/anonymize-leaks.txt` | Ao capturar respostas novas das ferramentas; revise o diff antes de commitar (ver `testdata/README.md`) |
| `make clean` | Remove `bin/palantir`, `dist/` e o cache de build do pacote | Para limpar artefatos |

### Ambiente Docker local

| Alvo | O que faz | Quando usar |
| --- | --- | --- |
| `make docker-build` | Gera a imagem `inet-palantir:dev` com a versão e o commit atuais | Raramente direto; `docker-up` já chama |
| `make docker-up` | `docker-build`, cria credenciais locais em `deploy/docker/.local/` (`init-local.sh`, só na primeira vez), sobe o Compose com os **fakes** do Netdisco e do LibreNMS e espera o `/readyz` e o NetBox responderem (até 600 s) | Para subir ou atualizar o ambiente depois de mudar código |
| `make docker-up-lab` | Igual ao `docker-up`, mas com `deploy/docker/.local/config.lab.yaml`: o Palantir **lê** o Netdisco e o LibreNMS reais (somente leitura). Falha se o arquivo não existir | Para testar contra dados reais |
| `make docker-seed` | Roda `seed/seed.py` no NetBox local (cadastro base, devices de exemplo, custom fields, permissão do usuário `palantir`) e depois `netbox-token.sh`. Idempotente | Depois do primeiro `docker-up` ou de um `docker-down` |
| `make docker-token` | Recria o token v2 do usuário `palantir` no NetBox local, grava em `.local/secrets.yaml` sem exibir e reinicia o Palantir. Não faz nada se o token atual autentica | Quando o `/readyz?strict=1` mostra o NetBox com 401 |
| `make docker-test` | Roteiro de ponta a ponta (`smoke.sh`): `/healthz`, `/readyz` autenticado, `migrate` idempotente, `version`, seed, `collect` duas vezes com saída igual e sem falhas, leitura do NetBox | Para validar uma fase que toca integração |
| `make docker-down` | Derruba o ambiente e **apaga os volumes** (bancos do NetBox e do Palantir). Mantém `deploy/docker/.local/` | Para recomeçar do zero |

Sequência típica do zero: `make docker-up && make docker-seed && make docker-test`. Para credenciais novas: `make docker-down`, apague `deploy/docker/.local/` (os tokens do perfil de laboratório estão lá; guarde-os antes) e suba de novo.

### Previstos

Citados no `CLAUDE.md` e ainda sem alvo no Makefile:

| Alvo | O que fará | Versão |
| --- | --- | --- |
| `make package` | Pacote para o LXC em `dist/` | 0.3 |
| `make deploy HOST=...` | Instala no LXC, roda `palantir migrate` e reinicia o serviço; volta sozinho se o `/readyz` falhar. Só com pedido explícito | 0.3 |
| `make rollback HOST=...` | Restaura a versão anterior no LXC. Só com pedido explícito | 0.3 |
| `make test-integration` | Testes contra o laboratório (exige configuração de laboratório) | 0.3 |

## palantir

```
palantir <comando> [opções]
palantir --help | help | -h         lista os comandos
palantir --version | version | -v   versão e commit
palantir <comando> --help           opções do comando
```

Os comandos que leem configuração aceitam `--config` (padrão `/etc/inet-palantir/config.yaml`) e `--secrets` (padrão `/etc/inet-palantir/secrets.yaml`, permissão 0600). Nenhum subcomando aceita argumento posicional.

| Comando | O que faz | Grava fora do Palantir? | Versão |
| --- | --- | --- | --- |
| `serve` | API HTTP (`/healthz`, `/readyz`), portal e workers River. Desligamento gracioso em SIGINT/SIGTERM (até 45 s) | Não, na 0.2 | 0.1 |
| `migrate` | Migrações do River e do Palantir; idempotente. Lê só `database_url` do `config.yaml` | Não | 0.1 |
| `collect` | Lê as fontes e imprime a visão normalizada | Não (só leitura) | 0.2 |
| `fakeserver` | Fakes do Netdisco (`--netdisco :9000`) e do LibreNMS (`--librenms :9001`) a partir de `--fixtures` (padrão `testdata`). Só ambiente local | Não | 0.1 |
| `import` | Importação para o NetBox | Sim (NetBox) | 0.3 |
| `provision` | Provisiona um device no LibreNMS e no Netdisco | Sim | 0.4 |
| `reconcile` | Um ciclo de reconciliação sob demanda | Sim (NetBox) | 0.5 |

Comandos previstos respondem `não implementado: previsto para a versão X` e saem com código 1. Códigos de saída: 0 sucesso, 1 falha, 2 uso incorreto.

### collect

```
palantir collect [--source all|netdisco|librenms|netbox] [--device NOME|IP]... [--format text|json] [--timeout 10m]
```

| Opção | Padrão | Efeito |
| --- | --- | --- |
| `--source` | `all` | `all`: Netdisco e LibreNMS mesclados, com a origem de cada campo e as divergências (R9). `netdisco` ou `librenms`: uma fonte só. `netbox`: o estado pretendido |
| `--device` | todos | Nome (sem caixa e sem domínio) ou IP de gerência; repetível ou separado por vírgula |
| `--format` | `text` | `text`: um bloco por device, divergências e falhas, sem horários (duas coletas iguais dão a mesma saída). `json`: a estrutura completa |
| `--timeout` | `10m` | Prazo da coleta inteira; os prazos por ferramenta vêm da configuração |

Exemplos:

```bash
palantir collect                                    # visão mesclada de tudo
palantir collect --source librenms --device 192.0.2.10
palantir collect --format json > visao.json
palantir collect --source netbox --device SW-CENTRO-01
```

Sai com código 1 se uma fonte não responder; o que foi lido das outras é impresso mesmo assim.

### Dentro do ambiente Docker

No ambiente local, o binário está no contêiner `palantir` e já usa a configuração e os segredos do Compose (fakes ou laboratório, conforme o `make docker-up*` usado):

```bash
COMPOSE="docker compose -f deploy/docker/docker-compose.yml"

$COMPOSE exec -T palantir palantir version
$COMPOSE exec -T palantir palantir collect
$COMPOSE exec -T palantir palantir collect --source netbox
$COMPOSE exec -T palantir palantir collect --format json > visao.json
$COMPOSE exec -T palantir palantir migrate
$COMPOSE logs -f palantir                           # logs JSON do serve
curl -s http://127.0.0.1:8080/readyz?strict=1      # estado de todas as dependências
```

### Em produção (LXC)

O `serve` vai rodar como unit systemd, com logs no journald; a unit e os comandos de operação entram com o deploy da 0.3 (ver [deploy-lxc.md](deploy-lxc.md)). Os outros comandos rodam no LXC com os caminhos padrão de configuração:

```bash
palantir version
palantir collect --device SW-CENTRO-01
```
