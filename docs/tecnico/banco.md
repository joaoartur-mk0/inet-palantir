# Banco de dados

> Especificação: desenvolvimento.md, seção 5. Código: `migrations/`, `queries/`, `internal/store/`.

O modelo da rede fica no NetBox. O banco do Palantir (PostgreSQL 16) guarda observações, vínculos entre ferramentas, pendências, caminhos de VLAN, auditoria de provisionamento, findings e webhooks recebidos, além da fila do River.

## Migrações

| Origem | Onde | Como |
| --- | --- | --- |
| River | biblioteca `rivermigrate`, na versão fixada no `go.mod` | aplicadas primeiro |
| Palantir | `migrations/*.sql` (goose), embutidas no binário (`migrations.FS`) | aplicadas depois |

Um lock consultivo do PostgreSQL cobre as duas etapas: execuções simultâneas de `palantir migrate` são serializadas. O lock fica numa conexão dedicada, fora do pool (quem espera não ocupa conexões do pool), e é liberado ao fechá-la. A espera é limitada pelo prazo do comando (5 minutos).

- `palantir migrate` aplica as duas e informa as versões aplicadas; num banco atualizado não faz nada (idempotente).
- `store.SchemaChecker` (criado uma vez pelo `serve`) confere, **só lendo**, se o banco tem todas as migrações que o binário espera. Usado pelo `/readyz`; um resultado "nada pendente" é reaproveitado por 30 s.
  - As versões esperadas vêm do próprio binário (fontes do goose e versões conhecidas pelo River), calculadas uma vez.
  - As aplicadas são lidas com `SELECT` simples nas tabelas de controle `goose_db_version` e `river_migration` (tabela ausente = nada aplicado). Sem lock, sem DDL e sem passar pelo goose ou pelo River em tempo de consulta.
  - Pendente = alguma versão esperada não aplicada (vale a linha mais recente de cada versão no goose). Versões aplicadas que o binário não conhece (banco mais novo, caso de rollback) não contam.
  - Lacuna = falta uma versão mais antiga que outra já aplicada. O goose recusa aplicar fora de ordem, então o `/readyz` informa que é preciso correção manual: aplicar a migração que falta com cuidado (por exemplo, `goose -allow-missing up` no LXC, depois de revisar o SQL) ou restaurar o backup.
- **Nunca edite uma migração já aplicada**; crie uma nova com o próximo número (`00002_...sql`).
- Cada migração tem `-- +goose Up` e `-- +goose Down`.

## Tabelas

| Tabela | Conteúdo | Chave natural | Migração |
| --- | --- | --- | --- |
| `observed_snapshots` | Fotografia de cada ciclo de observação, uma linha por fonte por ciclo. Hoje só a foto da topologia do mapa físico (`source = topologia`, M4.4; desde a M6.3, com o modo e as VLANs das portas dos enlaces e, por device, IP, MAC, fabricante, modelo, VLANs e interfaces), substituída a cada ciclo completo: fica só a mais recente | — | 00001 |
| `id_map` | Mesmo objeto no NetBox, LibreNMS e Netdisco. A chave de device é a da linha com o mesmo `netbox_id`, senão o nome, ou `<nome>#<netbox_id>` quando o nome já é de outro device (`store.DeviceIDMapKey`, usada pela importação e pelo provisionamento) | `(kind, canonical_key)` | 00001 |
| `pending_items` | Pendências da reconciliação (decisão humana) | `(kind, object_key)` só entre as abertas (status fora de `resolved`/`applied`) | 00001, 00002 |
| `link_absences` | Conexões do NetBox (cabo ou wireless link) não vistas: primeira e última ausência; passada `reconcile.link_absence_grace`, a conexão vai para `decommissioning` (M4.7). A linha sai quando a conexão é vista de novo ou deixa de estar ativa | `link_key` (`cable:<id>` ou `wireless:<id>`) | 00009 |
| `import_overrides` | Site e role escolhidos por um approver para um device novo (M4.3), com quem decidiu; valem só na criação (R5) | `device` (`normalize.DeviceKey`) | 00008 |
| `portal_devices` | Devices cadastrados pelo portal (M4.8): IP de gerência, nome, platform, modelo, site, role, perfil de credencial, descrição e `monitored` (Monitorar, M4.11), com quem criou, alterou e retirou. Os ativos sem `netbox_id` entram no ciclo como a fonte `portal`; `netbox_id` é o device criado. Retirar só preenche `retired_at`, a linha fica. Desde a M4.13 (ADR 0010): `origin` (`portal`, `netbox` ou `descoberto`), `deleted_by`/`deleted_at` da exclusão pelo portal, `owned_at` (desde quando os campos do portal valem sobre o NetBox; nulo num cadastro ligado que ainda não tomou os valores do NetBox como ponto de partida) e `credential_profile` opcional, limpo depois da cópia única do perfil para `device_credentials` | `mgmt_ip` só entre os ativos (`retired_at` e, desde a 00016, `deleted_at` nulos) | 00010, 00015, 00016 |
| `device_credentials` | Credenciais de cada device do cadastro (M4.13, ADR 0010, R10): uma linha por tipo (`snmp`, `ssh`, `telnet`, `routeros`), valor cifrado em AES-256-GCM com a chave mestra e dado autenticado `device:<id>:<tipo>`; `username` e `version` em claro só para o portal mostrar. Trocas e remoções vão para `secrets_history` com o nome `device:<id>:<tipo>`, sem o valor; a rotação da chave mestra recifra também estas linhas | `device_id`, `kind` | 00016 |
| `vlan_paths` | Caminhos de VLAN calculados pelo `internal/vlanpath` (M6.1), trocados por inteiro a cada ciclo completo (R3): `status`, `hops` (os saltos) e `detail` (nome, origens, laço, devices não alcançados e motivos). VLAN que deixou de existir sai da tabela | `(vlan_group, vlan_id)` | 00001, 00011 |
| `provisioning_log` | Índice `(netbox_id, target, id)` para o marco e os discovers de cada job (migração 00004). Cada ação de provisionamento, com modo e resultado; também os marcos de saída do device (`target = netbox`, `action` `decommission`, `restore` ou `removed`), de onde conta a carência (R8) e a conferência da remoção | — | 00001 |
| `findings` | Inconsistências técnicas: `collect_failed` (R11) e os de VLAN (M6.2, `detail.origem = vlanpath`): `vlan_not_allowed` e `vlan_native_mismatch` (chave pelas pontas do enlace, em ordem fixa), `vlan_no_origin`, `vlan_multi_origin` e `vlan_loop` (chave `vlan:<VID>`) | `(kind, object_key)` só entre os abertos (`resolved_at` nulo) | 00001, 00002 |
| `webhook_events` | Webhooks recebidos (deduplicação e auditoria) | `(request_id, model, object_id, event)` | 00001, 00003 |
| `import_runs` | Cada execução do ciclo de importação (ADR 0007): início, fim, modo, escopo, fontes que falharam, resumo, `trigger` (`import`, `reconcile-agendado`, `reconcile-evento`, `reconcile-manual`, `aprovacao`, `cadastro-portal`), `rows_hash` (conteúdo das linhas) e `rows_from` (a execução que guarda as linhas, quando o reconcile automático repetiu as de uma anterior) | `id` | 00005, 00006, 00007 |
| `import_rows` | As linhas das planilhas de cada execução, com as colunas dos CSVs e `seq` (a ordem em que foram geradas); apagadas junto com a execução | `(run_id, seq)` | 00005 |
| `settings` | Grupos de configuração sem segredo com `config_storage: database` (M4.10, ADR 0009): o trecho YAML de cada grupo (`modes`, `schedules`, `concurrency`, `provision`, `reconcile`, `import`, `vlanpath`, `telegram`), quem gravou e quando | `key` | 00012 |
| `settings_history` | Cada gravação de `settings`, com o valor, quem e quando (inclusive a semeadura, autor `semeadura`) | `id` | 00012 |
| `secrets` | Segredos com `config_storage: database` (M4.10, ADR 0009, R10): uma linha por chave de primeiro nível do `secrets.yaml`, com o valor YAML cifrado em AES-256-GCM (`nonce`, `ciphertext`), o `key_id` da chave mestra que o cifrou, quem gravou e quando. Nenhum valor em claro | `name` | 00013 |
| `secrets_history` | Cada troca de segredo (`set`, `remove`, `rotate`), com a chave mestra, quem e quando; nunca o valor | `id` | 00013 |
| `device_inventory` | Inventário de estado do provisionamento (M4.11): uma linha por device do NetBox, com o estado (`provisionado`, `aguardando`, `dry_run`, `falhou`, `bloqueado`, `nao_monitorado`, `inativo`, `saindo`, `excluido`), os motivos, a situação no LibreNMS e no Netdisco, as tentativas seguidas e a próxima. O ciclo completo marca `excluido` só as linhas gravadas antes do começo dele. Derivada: o NetBox continua a fonte da verdade | `netbox_id` | 00014 |

| `netdisco_auth_state` | Linha única do estado do `netdisco_auth` (M4.18, ADR 0011): modo, resumo sem segredo do conjunto desejado (`fingerprint`), última conferência, gravação e reinício, reinício pendente, última mudança e último erro. Nenhuma community | `id` | 00017 |
| `netdisco_auth_entries` | O que está no `deployment.yml` por cadastro: IP e revisão da SNMP gravados e quando. A entrada vale quando o Netdisco reiniciou depois (`restarted_at >= written_at`) | `device_id` | 00017 |

Índices: `observed_snapshots (source, taken_at DESC)` e `pending_items (status)`. O esquema completo, com comentários de cada coluna, está em `migrations/00001_inicial.sql`.

A `00002_historico_de_itens.sql` (decisão de 2026-11-11) troca o UNIQUE de `findings` e `pending_items` por índices únicos parciais: um item resolvido que volta a acontecer vira linha nova e as ocorrências anteriores ficam como histórico; só pode haver um item aberto por `(kind, object_key)`. Uma exceção aceita (`exception`) conta como aberta. A reversão (`Down`) só funciona sem histórico (uma linha por chave).

A `00005_execucoes_da_importacao.sql` (ADR 0007, tarefa M4.6) cria `import_runs` e `import_rows`, com índices `(run_id, sheet, seq)` e `(object)`; `import_rows` referencia a execução com `ON DELETE CASCADE`, para a retenção apagar as linhas junto.

A `00003_webhook_por_objeto.sql` (decisão de 2026-11-23) troca a chave de `webhook_events` de `request_id` para `(request_id, model, object_id, event)`: o `request_id` do NetBox é da requisição, e uma edição em lote gera vários eventos com o mesmo valor ([webhook.md](webhook.md#deduplicação-por-objeto)).

## Consultas (sqlc)

O SQL é escrito à mão em `queries/` e o código Go é gerado em `internal/store/*.gen.go` por `make generate` (sqlc com `pgx/v5`, tipos anuláveis como ponteiros). O código gerado é versionado; não edite os `*.gen.go`.

| Consulta | Arquivo | O que faz |
| --- | --- | --- |
| `UpsertIDMap` | `queries/id_map.sql` | Grava o vínculo entre ferramentas. Idempotente (R3): repetir não cria linha nem altera `updated_at`; valores nulos não apagam os já conhecidos |
| `GetIDMap` | `queries/id_map.sql` | Busca o vínculo por `(kind, canonical_key)` |
| `UpsertPendingItem` | `queries/import.sql` | Registra um item que a importação não resolveu (`kind` `import_*`). Item aberto com a mesma chave só atualiza `observed_value` e `last_seen` (R3); item já resolvido vira histórico e o novo abre outra linha |
| `ResolveStalePendingItems` | `queries/import.sql` | Fecha (`resolved`, `decided_by = palantir`) os itens abertos com o prefixo de `kind` que não apareceram na execução; só itens `open`, nunca os decididos por pessoas |
| `UpsertFinding`, `ResolveStaleFindings` | `queries/import.sql` | Finding `collect_failed` por device (R11) e findings de VLAN (M6.2): abre ou atualiza; fecha os que não apareceram mais, só os do mesmo fluxo (`detail->>'origem'`: `import` para a importação, `vlanpath` para os de VLAN) |
| `InsertImportRun`, `InsertImportRows` | `queries/import.sql` | Grava uma execução da importação e, em lote (`COPY`, `:copyfrom`), as linhas dela |
| `GetImportRun`, `ListImportRuns`, `ListImportRows` | `queries/import.sql` | Lê uma execução, as mais recentes e as linhas de uma execução na ordem `seq` |
| `DeleteOldImportRuns` | `queries/import.sql` | Retenção: fica com as `keep` execuções mais recentes de cada gatilho e com as que guardam as linhas de outra |
| `FindRunWithSameRows`, `LatestImportRunByTrigger` | `queries/import.sql` | A execução com as mesmas linhas (`rows_hash`) entre os gatilhos dados; a mais recente de um gatilho |
| `TableExists` | `queries/schema_status.sql` | Confere se uma tabela existe no schema corrente (mesmo critério do goose), sem criá-la |
| `GooseAppliedVersions`, `RiverAppliedVersions` | `queries/schema_status.sql` | Versões aplicadas do Palantir e do River (linha `main`) |
| `AcquireMigrationLock` | `queries/schema_status.sql` | Lock consultivo de `palantir migrate` |

`sqlc/schema/` declara as tabelas de controle criadas pelas bibliotecas (`goose_db_version` e `river_migration`) só para o sqlc tipar as consultas. Se uma atualização do goose ou do River mudar esse layout, os testes de `internal/store` falham.

## Conexão

`store.Connect` abre um `pgxpool` com `database_url` e confere o banco com um ping. A senha vem de `PGPASSWORD`, `~/.pgpass` ou autenticação `peer`; nunca da URL (ver [configuracao.md](configuracao.md)).

## Testes

Os testes de banco usam `internal/store/storetest`: um PostgreSQL 16 em contêiner (testcontainers-go) por pacote de teste, com um banco novo por teste. Sem Docker ou Podman disponível, esses testes são pulados, exceto com `PALANTIR_REQUIRE_DOCKER` definida (o CI define), quando falham: um CI verde nunca esconde os testes de banco. No Podman rootless, o `make test` define `TESTCONTAINERS_RYUK_CONTAINER_PRIVILEGED=true` para que os contêineres sejam removidos ao fim.

## Retenção

`observed_snapshots` 90 dias; `webhook_events` e `provisioning_log` 180 dias; aplicada pelo job diário `retention_cleanup` (versão 1.0). `import_runs` e `import_rows`: as últimas `import.retention_runs` execuções (padrão 30) **de cada gatilho**, mais as que guardam as linhas de uma que ficou (`rows_from`), apagadas pela própria importação, na transação que grava a nova. Pendências e findings resolvidos ficam como histórico.
