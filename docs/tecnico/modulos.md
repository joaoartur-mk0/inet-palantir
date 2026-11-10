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
- `Checker`: interface das verificações; `DBChecker` (ping e migrações pendentes) e `HTTPChecker` (URL base de uma ferramenta, sem credenciais).
- Depende de: `internal/store`.

### `internal/jobs`

Cliente River ([jobs.md](jobs.md)).

- `NewClient(pool, concurrency, log)`: filas `default`, `observe` e `collect` (esta com `concurrency.collectors`, R12).
- `Start`/`Stop`. Sem workers registrados (caso da 0.1), o cliente só insere jobs.
- Depende de: `internal/config`.

### `internal/fakes`

Simuladores do ambiente local: `NewNetdisco()` e `NewLibreNMS()`. Na 0.1 respondem só na URL base.

## Pacotes previstos

Os adaptadores de `internal/sources/` são escritos contra os contratos de [docs/apis/](../apis/README.md): rotas usadas, modelos de resposta e pendências de cada ferramenta.

| Pacote | Responsabilidade | Versão |
| --- | --- | --- |
| `internal/sources/netbox` | `IntendedStore`: snapshot e gravação no NetBox | 0.2 |
| `internal/sources/netdisco` | `Observer` e `TopologyRegistry` | 0.2 / 0.4 |
| `internal/sources/librenms` | `Observer` e `MonitorRegistry` | 0.2 / 0.4 |
| `internal/normalize` | `CanonicalIfName`, `DeviceKey`, `Platform` e `Merge` (mescla com desempate R9 e divergências; desenvolvimento.md, 4.4 e 4.5) | 0.2 |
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
