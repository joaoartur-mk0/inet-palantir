# Banco de dados

> Especificação: desenvolvimento.md, seção 5. Código: `migrations/`, `queries/`, `internal/store/`.

O modelo da rede fica no NetBox. O banco do Palantir (PostgreSQL 16) guarda observações, vínculos entre ferramentas, pendências, caminhos de VLAN, auditoria de provisionamento, findings e webhooks recebidos, além da fila do River.

## Migrações

| Origem | Onde | Como |
| --- | --- | --- |
| River | biblioteca `rivermigrate`, na versão fixada no `go.mod` | aplicadas primeiro |
| Palantir | `migrations/*.sql` (goose), embutidas no binário (`migrations.FS`) | aplicadas depois, com lock consultivo do PostgreSQL para impedir duas migrações simultâneas |

- `palantir migrate` aplica as duas e informa as versões aplicadas; num banco atualizado não faz nada (idempotente).
- `store.HasPending` informa se o binário tem migração do Palantir ainda não aplicada (usado pelo `/readyz`).
- **Nunca edite uma migração já aplicada**; crie uma nova com o próximo número (`00002_...sql`).
- Cada migração tem `-- +goose Up` e `-- +goose Down`.

## Tabelas

| Tabela | Conteúdo | Chave natural | Migração |
| --- | --- | --- | --- |
| `observed_snapshots` | Fotografia de cada ciclo de observação, uma linha por fonte por ciclo | — | 00001 |
| `id_map` | Mesmo objeto no NetBox, LibreNMS e Netdisco | `(kind, canonical_key)` | 00001 |
| `pending_items` | Pendências da reconciliação (decisão humana) | `(kind, object_key)` | 00001 |
| `vlan_paths` | Caminhos de VLAN calculados | `(vlan_group, vlan_id)` | 00001 |
| `provisioning_log` | Cada ação de provisionamento, com modo e resultado | — | 00001 |
| `findings` | Inconsistências técnicas | `(kind, object_key)` | 00001 |
| `webhook_events` | Webhooks recebidos (deduplicação e auditoria) | `request_id` | 00001 |

Índices: `observed_snapshots (source, taken_at DESC)` e `pending_items (status)`. O esquema completo, com comentários de cada coluna, está em `migrations/00001_inicial.sql`.

## Consultas (sqlc)

O SQL é escrito à mão em `queries/` e o código Go é gerado em `internal/store/*.gen.go` por `make generate` (sqlc com `pgx/v5`, tipos anuláveis como ponteiros). O código gerado é versionado; não edite os `*.gen.go`.

| Consulta | Arquivo | O que faz |
| --- | --- | --- |
| `UpsertIDMap` | `queries/id_map.sql` | Grava o vínculo entre ferramentas. Idempotente (R3): repetir não cria linha nem altera `updated_at`; valores nulos não apagam os já conhecidos |
| `GetIDMap` | `queries/id_map.sql` | Busca o vínculo por `(kind, canonical_key)` |

## Conexão

`store.Connect` abre um `pgxpool` com `database_url` e confere o banco com um ping. A senha vem de `PGPASSWORD`, `~/.pgpass` ou autenticação `peer`; nunca da URL (ver [configuracao.md](configuracao.md)).

## Testes

Os testes de banco usam `internal/store/storetest`: um PostgreSQL 16 em contêiner (testcontainers-go) por pacote de teste, com um banco novo por teste. Sem Docker ou Podman disponível, esses testes são pulados. No Podman rootless, o `make test` define `TESTCONTAINERS_RYUK_CONTAINER_PRIVILEGED=true` para que os contêineres sejam removidos ao fim.

## Retenção

`observed_snapshots` 90 dias; `webhook_events` e `provisioning_log` 180 dias; aplicada pelo job diário `retention_cleanup` (versão 1.0). Pendências e findings resolvidos ficam como histórico.
