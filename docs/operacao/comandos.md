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
| `make test` | `go test -race -count=1 -p 1 ./...`. Os pacotes de banco sobem PostgreSQL 16 via testcontainers; `-p 1` roda um pacote por vez, porque em paralelo o Podman rootless trava. Sem Docker, os testes de banco são pulados, a menos que `PALANTIR_REQUIRE_DOCKER` esteja definida (o CI define), quando falham | Depois de qualquer mudança de código |
| `make check` | `fmt-check`, `lint`, `vuln`, `gosec` e `test`, nessa ordem; para no primeiro que falhar | Antes de todo commit (obrigatório) |
| `make fmt-check` | Falha se algum `.go` do repositório estiver fora do `gofmt` | Parte do `check` |
| `make lint` | `golangci-lint run ./...` com a versão fixada no Makefile | Parte do `check` |
| `make vuln` | `govulncheck ./...` (ferramenta declarada no `go.mod`) | Parte do `check` |
| `make gosec` | `gosec` na versão fixada no Makefile, severidade média para cima, sem o código gerado; como no CI, só aceita `#nosec` (não `//nolint`) | Parte do `check` |
| `make generate` | `sqlc generate` (queries em `queries/`) e `go generate ./...` (cliente NetBox via oapi-codegen) | Depois de mudar `queries/`, `migrations/` ou o filtro do cliente NetBox |
| `make tools` | Instala `golangci-lint`, `sqlc` e `gosec` nas versões fixadas em `bin/tools/` (o `sqlc` exige `gcc`) | Primeira vez numa máquina; os outros alvos instalam sob demanda |
| `make fixtures` | Gera `testdata/netdisco` e `testdata/librenms` a partir das respostas brutas em `deploy/docker/.local/`, anonimizando com `tools/anonymize`. Usa `.local/anonymize-deny.txt` se existir e grava o relatório de vazamentos em `.local/anonymize-leaks.txt` | Ao capturar respostas novas das ferramentas; revise o diff antes de commitar (ver `testdata/README.md`) |
| `make clean` | Remove `bin/palantir`, `dist/` e o cache de build do pacote | Para limpar artefatos |

### Pacote e deploy no LXC

Detalhes em [deploy-lxc.md](deploy-lxc.md). `make deploy` e `make rollback` só com pedido explícito.

| Alvo | O que faz | Quando usar |
| --- | --- | --- |
| `make package` | `make build` e `dist/inet-palantir-<versão>.tar.gz` com o binário, a unit systemd, `install.sh`, `update.sh`, `rollback.sh`, `lib.sh`, o exemplo do Caddy e `secrets.example.yaml` | Para levar a versão ao LXC |
| `make deploy HOST=<lxc>` | `package`, copia para o LXC por SSH (`SSH_USER`, padrão `root`) e roda `update.sh`: guarda o binário atual, instala o novo, migra, reinicia e confere o `/readyz`; se falhar, volta sozinho à versão anterior | Atualizar uma instalação existente |
| `make rollback HOST=<lxc>` | Troca o binário atual pelo anterior e reinicia; rodar de novo desfaz | Voltar uma versão com problema |

### Ambiente Docker local

| Alvo | O que faz | Quando usar |
| --- | --- | --- |
| `make docker-build` | Gera a imagem `inet-palantir:dev` com a versão e o commit atuais | Raramente direto; `docker-up` já chama |
| `make docker-up` | `docker-build`, cria credenciais locais em `deploy/docker/.local/` (`init-local.sh`, só na primeira vez), sobe o Compose com os **fakes** do Netdisco e do LibreNMS, espera o `/readyz` e o NetBox responderem (até 600 s) e roda `docker-base`: o NetBox já sai com o usuário `palantir` e o token dele no `secrets.yaml` local | Para subir ou atualizar o ambiente depois de mudar código. Não apaga dados |
| `make docker-up-lab` | Igual ao `docker-up`, mas com `deploy/docker/.local/config.lab.yaml`: o Palantir **lê** o Netdisco e o LibreNMS reais (somente leitura). Falha se o arquivo não existir | Para testar contra dados reais |
| `make docker-base` | Roda `seed/base.py` no NetBox local (usuário `palantir` e permissões, que em produção são manuais), `netbox-token.sh`, `netbox-init.sh` (o `palantir netbox-init --apply` com um token de administrador de uso único, apagado no fim) e `netbox-webhook.sh` (webhook e event rule do Palantir, manuais em produção). Idempotente | Já roda no `docker-up`; direto, para refazer o cadastro base |
| `make docker-seed` | `seed/seed.py`, depois do `docker-up` (que já roda o `docker-base`) (site `pop-centro`, devices de exemplo, VLANs e um cabo, os mesmos dos fixtures). Idempotente | Para testar com os fakes; dispensável com `docker-up-lab`, em que o `import` traz a rede real |
| `make docker-token` | Recria o token v2 do usuário `palantir` no NetBox local, grava em `.local/secrets.yaml` sem exibir e reinicia o Palantir. Não faz nada se o token atual autentica | Quando o `/readyz?strict=1` mostra o NetBox com 401 |
| `make docker-secret KEY=<chave>` | Troca um segredo (ou vários: `KEY="netdisco_username netdisco_password"`) de `.local/secrets.yaml` com `palantir secret set`, num contêiner de uso único: pede o valor sem eco, valida e reinicia o Palantir. Com `docker-up-lab`, acrescente `PALANTIR_CONFIG=./.local/config.lab.yaml` | Token novo do Netdisco ou do LibreNMS, sem `docker-down` |
| `make docker-palantir ARGS="..."` | Roda `palantir <ARGS>` no contêiner do Palantir em execução (`ARGS="check"`, `ARGS="secret list"`, `ARGS="import --apply"`) | Qualquer subcomando sem digitar o `docker compose exec` |
| `make docker-test` | Roteiro de ponta a ponta (`smoke.sh`): `/healthz`, `/readyz` autenticado, `migrate` idempotente, `version`, seed, `collect` duas vezes com saída igual e sem falhas, leitura do NetBox, importação (dry-run, apply, reaplicação) e provisionamento pelo webhook real do NetBox local (R2, R6) | Para validar uma fase que toca integração |
| `make docker-down` | Derruba o ambiente e **apaga os volumes** (bancos do NetBox e do Palantir). Mantém `deploy/docker/.local/` | Para recomeçar do zero |

Sequência típica do zero: `make docker-up && make docker-seed && make docker-test`. Nada disso exige reset depois:

- Trocar um token: `make docker-secret KEY=netdisco_token` e depois `make docker-palantir ARGS="check"`.
- Device novo no Netdisco ou no LibreNMS: `make docker-palantir ARGS="import"` (dry-run) e `ARGS="import --apply"`.
- Mudar `config.yaml` (regras de importação, URLs): os comandos avulsos leem o arquivo a cada execução; reinicie só o Palantir (`docker compose -f deploy/docker/docker-compose.yml restart palantir`) se o editor tiver trocado o arquivo por outro (o contêiner continua vendo o antigo) ou para o `serve` ler a mudança.

`make docker-down` só para recomeçar do zero: apaga os bancos do NetBox e do Palantir.

### Previstos

Citado no `CLAUDE.md` e ainda sem alvo no Makefile:

| Alvo | O que fará | Versão |
| --- | --- | --- |
| `make test-integration` | Testes contra o laboratório (exige configuração de laboratório) | quando houver laboratório disponível |

## palantir

```
palantir <comando> [opções]
palantir --help | help | -h         lista os comandos
palantir --version | version | -v   versão e commit
palantir <comando> --help           opções do comando
```

Os comandos que leem configuração aceitam `--config` (padrão `/etc/inet-palantir/config.yaml`) e `--secrets` (padrão `/etc/inet-palantir/secrets.yaml`, permissão 0600). Só `secret` (a ação e a chave) e `import report` (a ação) aceitam argumentos posicionais.

| Comando | O que faz | Grava fora do Palantir? | Versão |
| --- | --- | --- | --- |
| `serve` | API HTTP (`/healthz`, `/readyz`), portal e workers River. Desligamento gracioso em SIGINT/SIGTERM (até 45 s) | Não, na 0.2 | 0.1 |
| `migrate` | Migrações do River e do Palantir; idempotente. Lê só `database_url` do `config.yaml` | Não | 0.1 |
| `collect` | Lê as fontes e imprime a visão normalizada | Não (só leitura) | 0.2 |
| `fakeserver` | Fakes do Netdisco (`--netdisco :9000`) e do LibreNMS (`--librenms :9001`) a partir de `--fixtures` (padrão `testdata`). Só ambiente local | Não | 0.1 |
| `netbox-init` | Cria no NetBox o cadastro base da importação: custom fields, tags, fabricantes, platforms e as roles de `import.roles`. Só cria; sites e o usuário `palantir` são manuais. Simula sem `--apply`; nos dois modos pede um token de administrador (ou lê de `PALANTIR_NETBOX_ADMIN_TOKEN`), que não é gravado | Só com `--apply` (NetBox) | 0.3 |
| `check` | Testa o acesso a cada ferramenta (leitura autenticada leve) e mostra `ok`, `credencial recusada`, `rota não encontrada` ou `inacessível` | Não (só leitura) | 0.3 |
| `secret` | `secret list` mostra quais segredos estão definidos (nunca o valor); `secret set <chave>...` troca valores pedidos sem eco, valida e grava mantendo dono e permissão | Não (só o `secrets.yaml`) | 0.3 |
| `import` | Cadastra no NetBox o que as fontes observam, sem revisão manual; planilhas CSV de divergências. Simula sem `--apply`, salvo `modes.import: apply` | Só em apply (NetBox) | 0.3 |
| `setup` | Instalador interativo: perfil produção ou testes, endereços e tokens; gera `config.yaml` e `secrets.yaml` | Não (só arquivos locais) | 0.3 |
| `provision` | Provisiona um device no LibreNMS e no Netdisco | Sim | 0.4 |
| `reconcile` | Um ciclo de reconcile sob demanda: o mesmo ciclo do `import`, no modo `modes.reconcile` (dry-run por padrão); o `serve` roda o mesmo a cada `schedules.reconcile` e depois de eventos do NetBox | Só em apply (NetBox) | 0.5 |
| `vlanpath` | Calcula e imprime os caminhos de VLAN a partir do Netdisco e do LibreNMS (`--vlan`, `--format json`). O ciclo completo grava os mesmos caminhos em `vlan_paths` | Não (só leitura) | 0.6 |
| `export` | Grava a topologia (`--site`, `*` para todos) ou o caminho de uma VLAN (`--vlan`) em DOT ou draw.io (`--format`, `--out`), a partir do último ciclo completo | Não (só leitura do banco) | 0.6 |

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

### import

```
palantir import [--apply | --dry-run] [--device NOME|IP]... [--out DIR] [--timeout 30m]
```

| Opção | Padrão | Efeito |
| --- | --- | --- |
| `--apply` | `modes.import` (padrão `dry-run`) | Grava no NetBox e registra vínculos, pendências e findings no banco (a execução e as linhas das planilhas vão para o banco em qualquer modo) |
| `--dry-run` | — | Força a simulação, mesmo com `modes.import: apply` |
| `--device` | todos | Limita a importação; repetível ou separado por vírgula |
| `--out` | `import.output_dir/<data-hora>` | Diretório das planilhas CSV |
| `--timeout` | `30m` | Prazo da importação inteira |

Exemplos:

```bash
palantir import                                  # simula e gera as planilhas
palantir import --out /tmp/planilhas             # idem, em outro diretório
palantir import --apply                          # cadastra no NetBox
palantir import --apply --device SW-CENTRO-01    # só um device
```

### import report

```
palantir import report [--run N] [--out DIR]
```

Gera de novo, a partir do banco, as planilhas CSV de uma execução registrada (ADR 0007), iguais às gravadas por ela. Só lê o banco do Palantir.

| Opção | Padrão | Efeito |
| --- | --- | --- |
| `--run` | a mais recente do `import` ou do `reconcile` manual | Número da execução (o `palantir import` mostra "Execução registrada: #N") |
| `--out` | `import.output_dir/execucao-<N>` | Diretório das planilhas CSV |

Ficam as últimas `import.retention_runs` execuções (padrão 30); uma execução apagada pela retenção sai com erro.

### setup

```bash
palantir setup                                   # pergunta tudo; grava em /etc/inet-palantir
palantir setup --dir /tmp/teste --profile testes # outro diretório, perfil de testes
PALANTIR_NETBOX_TOKEN=... PALANTIR_NETDISCO_TOKEN=... PALANTIR_LIBRENMS_TOKEN=... \
  palantir setup --non-interactive --netbox-url https://netbox... --netdisco-url https://netdisco... --librenms-url https://librenms...
```

### secret e check

```bash
palantir secret list                              # o que está definido, sem valores
palantir secret set netdisco_token                # pede o valor sem eco
printf '%s\n' "$VALOR" | palantir secret set librenms_token   # sem terminal
palantir check                                    # confere as três ferramentas
```

### Dentro do ambiente Docker

No ambiente local, o binário está no contêiner `palantir` e já usa a configuração e os segredos do Compose (fakes ou laboratório, conforme o `make docker-up*` usado):

```bash
COMPOSE="docker compose -f deploy/docker/docker-compose.yml"

make docker-palantir ARGS="check"                   # atalho para o exec abaixo
make docker-secret KEY=netdisco_token               # troca o token e reinicia o Palantir
$COMPOSE exec -T palantir palantir version
$COMPOSE exec -T palantir palantir collect
$COMPOSE exec -T palantir palantir collect --source netbox
$COMPOSE exec -T palantir palantir collect --format json > visao.json
$COMPOSE exec -T palantir palantir import                  # dry-run com os fakes ou o laboratório
$COMPOSE exec -T palantir palantir import --apply          # grava só no NetBox local
$COMPOSE exec -T palantir palantir migrate
$COMPOSE logs -f palantir                           # logs JSON do serve
curl -s http://127.0.0.1:8080/readyz?strict=1      # estado de todas as dependências
```

### Em produção (LXC)

O `serve` roda como a unit systemd `inet-palantir` (ver [deploy-lxc.md](deploy-lxc.md)). Os outros comandos rodam no LXC como o usuário do serviço, com os caminhos padrão de configuração:

```bash
runuser -u palantir -- palantir version
runuser -u palantir -- palantir collect --device SW-CENTRO-01
runuser -u palantir -- palantir import                       # planilhas em /var/lib/inet-palantir/import
runuser -u palantir -- palantir secret set netdisco_password  # troca a senha; depois:
systemctl restart inet-palantir
runuser -u palantir -- palantir check
systemctl status inet-palantir
journalctl -u inet-palantir -f
```
