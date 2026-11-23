# Jobs

> Especificação: desenvolvimento.md, seção 6.1. Código: `internal/jobs/`.

Os jobs rodam no River, com a fila guardada no próprio PostgreSQL do Palantir ([ADR 0003](../adr/0003-river-postgres.md)). O cliente é criado pelo `palantir serve`.

## Filas

| Fila | Concorrência | Uso |
| --- | --- | --- |
| `default` | 10 | eventos do NetBox, provisionamento, reconciliação, cálculo, portal, resumo, retenção |
| `observe` | 2 | leitura do Netdisco e do LibreNMS |
| `collect` | `concurrency.collectors` (padrão 8) | coleta direta por equipamento (R12) |

## Ciclo de vida

- `jobs.NewClient` registra os workers. **Na 0.1 ainda não há job registrado**: o cliente é criado só para inserir jobs e não processa filas, porque o River exige pelo menos um worker para trabalhar. O primeiro job (`observe_netdisco`) entra na 0.2, e a partir daí as filas acima passam a ser processadas.
- O cliente é iniciado com um contexto que não é cancelado pelo sinal: o desligamento dos jobs é controlado só por `Stop`, independentemente da configuração do River.
- No desligamento (SIGINT/SIGTERM), o `serve` desliga o HTTP e os jobs em paralelo, com prazo de 45 s. `Stop` para de buscar jobs e espera os em andamento; depois de 30 s (`SoftStopTimeout`) cancela o contexto dos que restarem. Um job que ignora o cancelamento não impede a saída do processo: o pool do banco é fechado com limite de 5 s. Um segundo sinal encerra o processo na hora.
- O River registra seus logs no mesmo logger JSON, com `component=river`.

## Jobs previstos

| Job | Disparo | Fila | Versão |
| --- | --- | --- | --- |
| `observe_netdisco`, `observe_librenms` | Periódico, 1 h | `observe` | 0.2 |
| `netbox_event`, `provision_device`, `remove_device`, `post_provision_check` | Webhook | `default` | 0.4 |
| `reconcile`, `render_portal`, `daily_summary` | Periódico e após eventos | `default` | 0.5 |
| `collect_device` | Periódico por platform | `collect` | 0.6 |
| `compute_vlan_paths` | Ao fim de `reconcile` | `default` | 0.6 |
| `retention_cleanup` | Diário, 03:00 | `default` | 1.0 |

Regras gerais: no máximo 5 tentativas com backoff; falha num equipamento vira finding `collect_failed` sem interromper o ciclo (R11).

## Provisionamento (0.4)

Registrados quando o `serve` liga o provisionamento ([provisionamento.md](provisionamento.md)).

| Job | Inserido por | Unicidade | Faz |
| --- | --- | --- | --- |
| `netbox_event` | webhook, na mesma transação de `webhook_events` | a de `webhook_events` (por evento) | evento de device vira `provision_device`; outros modelos encerram |
| `provision_device` | `netbox_event`, para rodar 30 s depois | um por device ainda por rodar ou rodando | aplica a tabela 3.3 com o estado lido na hora |
| `remove_device` | `provision_device`, para depois de `provision.removal_grace` | um por device ainda por rodar | remove do LibreNMS e do Netdisco se o device continua saindo (R8) |

A espera de 30 s junta os eventos próximos do mesmo device (criar e logo pôr a tag `monitorar`, por exemplo): o job lê o estado de então. A unicidade vale só para jobs ainda por rodar ou rodando (o River exige `running` na lista); depois de concluído, o próximo evento enfileira de novo. O evento de exclusão não é juntado a outro, porque é o único que traz o último estado do device.
