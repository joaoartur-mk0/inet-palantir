# Módulos

> Especificação: desenvolvimento.md, seções 3.1 e 4. Este arquivo descreve o que está implementado; os pacotes ainda vazios trazem só a responsabilidade e a versão em que entram.

## Binário (`cmd/palantir`)

| Arquivo | Responsabilidade |
| --- | --- |
| `main.go` | Despacho de subcomandos, `--help`, `--version` (versão e commit via `-ldflags`), códigos de saída |
| `common.go` | Opções `--config` e `--secrets`, logger JSON (`log/slog`) |
| `migrate.go` | `palantir migrate` |
| `serve.go` | `palantir serve`: pool do banco, cliente River, API HTTP e desligamento gracioso |
| `fakeserver.go` | `palantir fakeserver` (só ambiente local) |

## Pacotes implementados

### `internal/config`

Lê `config.yaml` e `secrets.yaml` em modo estrito, aplica padrões seguros e valida tudo de uma vez ([configuracao.md](configuracao.md)).

- `Load(configPath, secretsPath) (*Config, error)`, `Defaults()`, `(*Config).Validate()`.
- `Secret`: valor sensível que nunca é revelado em `fmt`, `slog`, JSON ou YAML; acesso só por `Reveal()` (R10).
- `Collectors.Allows(método, site)`: parte de configuração da dupla habilitação da coleta direta (R13).
- Depende de: `internal/model` (`Mode`).

### `internal/model`

Tipos normalizados compartilhados. Na 0.1: `Mode` (`dry-run`, `apply`), recebido por toda função que grava fora do Palantir (R2). Os tipos `Device`, `Interface`, `Link`, `VLAN` e `Observation` entram na 0.2.

### `internal/store`

Acesso ao banco ([banco.md](banco.md)).

- `Open` (pool sem exigir o banco de pé), `Connect` (com ping), `Migrate` (River e goose, sob um lock consultivo), `SchemaChecker` (migrações esperadas x aplicadas, só leitura com `SELECT` simples, cache de 30 s do resultado positivo).
- Código gerado pelo sqlc (`*.gen.go`): `Queries`, `Querier`, `UpsertIDMap`, `GetIDMap`, `TableExists`, `GooseAppliedVersions`, `RiverAppliedVersions`, `AcquireMigrationLock` e os modelos das tabelas.
- `storetest`: PostgreSQL 16 descartável (testcontainers) para testes.
- Depende de: `migrations` (SQL embutido).

### `internal/api`

API HTTP em Gin ([api-interna.md](api-interna.md)).

- `NewRouter(log)`: roteador com recuperação de pânico e log de requisições.
- `RegisterHealth(r, checks)`: `/healthz` e `/readyz`.
- `Checker`: interface das verificações; `DBChecker` (ping e migrações pendentes), `FuncChecker` (adapta o `Ping` autenticado de cada cliente) e `CachedChecker` (reaproveita o resultado por um TTL; não guarda erro de cancelamento de quem perguntou).
- Depende de: `internal/store`.

### `internal/jobs`

Cliente River ([jobs.md](jobs.md)).

- `NewClient(pool, concurrency, log)`: filas `default`, `observe` e `collect` (esta com `concurrency.collectors`, R12).
- `Start`/`Stop`. Sem workers registrados (caso da 0.1), o cliente só insere jobs.
- Depende de: `internal/config`.

### `internal/fakes`

Simuladores do Netdisco e do LibreNMS para os testes e o ambiente local: `NewNetdisco(fixtures fs.FS)` e `NewLibreNMS(fixtures fs.FS)` servem os fixtures anonimizados de `testdata/` nas rotas reais (docs/apis/), exigem o cabeçalho `Authorization` como as APIs reais, devolvem 404 com o corpo de erro de cada ferramenta e recusam qualquer método além de GET (405). No contêiner `fakes`, os fixtures ficam em `/usr/share/inet-palantir/fixtures` (`palantir fakeserver --fixtures`).

### `internal/sources`

Interfaces das fontes (desenvolvimento.md, 4.3): `Observer` e `Scope` (devices por nome ou IP; vazio = todos).

- `httpapi`: cliente HTTP comum. Autenticação por cabeçalho, sem o valor em erro ou log (R10); requisições simultâneas e timeout por requisição vindos de `<ferramenta>.concurrency` e `<ferramenta>.timeout` (R12); corpo de até 64 MiB; `StatusError` e `IsNotFound` (404 é "sem dado" no Netdisco e no LibreNMS). Tipos `Int`, `Bool` e `Str` aceitam número ou texto, como as duas APIs devolvem.
- `netdisco`: `Client` (só GET: `search/device` paginado, detalhe, portas, VLAN por porta, VLANs, IPs, módulos, `statistics` para o `/readyz`) e `Observer`. Vizinhos vêm dos campos `remote_*` das portas; o Netdisco não informa o protocolo, então `Link.Source` fica vazio. Portas das OLTs ZTE chegam com o `ifIndex` no nome.
- `librenms`: `Client` (só GET: `list_devices`, portas com `columns` e `with=vlans`, VLANs, enlaces, IPs, `port_stack`, inventário, `ping` para o `/readyz`) e `Observer`. Devices desativados no LibreNMS não são lidos (estado parado não vence como especialista). O serial vem do chassi no inventário quando o device não informa. O pai da porta vem do `port_stack`: para agregação, o membro fica sob o Eth-Trunk/bond; para subinterface (`GE0/0/1.100`), a subinterface fica sob a física. Com mais de uma VLAN sem tag na porta, a nativa é a que bate com o PVID (`ifVlan`).

Os observadores já entregam os nomes de interface canônicos (`normalize.CanonicalIfName` com a platform do device) e deixam a descrição vazia quando ela só repete o nome da porta. `sources.ReadDevices` é o laço comum: lê até `<ferramenta>.concurrency` devices ao mesmo tempo, com `concurrency.per_device_timeout` para todas as leituras de cada device (R12). Falha num device vira `Failure` e o ciclo continua (R11); falha ao listar devices é erro da fonte. Endereços de loopback ficam de fora. Testes de arquivo-ouro em `testdata/<fonte>/observation.golden.json` (`go test ./internal/sources/<fonte> -update`).

### `internal/normalize`

`CanonicalIfName`, `DeviceKey`, `Platform` e `Merge` (mescla com desempate R9 e divergências; desenvolvimento.md, 4.4 e 4.5).

## Pacotes previstos

Os adaptadores de `internal/sources/` são escritos contra os contratos de [docs/apis/](../apis/README.md): rotas usadas, modelos de resposta e pendências de cada ferramenta.

| Pacote | Responsabilidade | Versão |
| --- | --- | --- |
| `internal/sources/netbox` | `IntendedStore`: snapshot e gravação no NetBox | 0.2 |
| `internal/sources/netdisco` | `TopologyRegistry` (o `Observer` já existe) | 0.4 |
| `internal/sources/librenms` | `MonitorRegistry` (o `Observer` já existe) | 0.4 |
| `internal/importer` | Importação inicial | 0.3 |
| `internal/provision` | NetBox → LibreNMS e Netdisco (R7, R8) | 0.4 |
| `internal/notify` | Telegram e notificador de log | 0.4 |
| `internal/reconcile` | Observado x NetBox, mudanças automáticas (R5) e pendências | 0.5 |
| `internal/portal` | Páginas, mapas e assets embutidos | 0.5 |
| `internal/collectors` (`routeros`, `huawei`, `zte`, `sshexec`) | Coleta direta opcional (R1, R11, R12, R13) | 0.6 |
| `internal/vlanpath` | Caminhos de VLAN e inconsistências | 0.6 |

## Dependências entre pacotes (0.1)

```
cmd/palantir ─┬─> internal/config ─> internal/model
              ├─> internal/store ──> migrations
              ├─> internal/api ────> internal/store
              ├─> internal/jobs ───> internal/config
              └─> internal/fakes
```
