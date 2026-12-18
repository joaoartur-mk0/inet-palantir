# Jobs

> Especificação: desenvolvimento.md, seção 6.1. Código: `internal/jobs/`.

Os jobs rodam no River, com a fila guardada no próprio PostgreSQL do Palantir ([ADR 0003](../adr/0003-river-postgres.md)). O cliente é criado pelo `palantir serve`.

## Filas

| Fila | Concorrência | Uso |
| --- | --- | --- |
| `default` | 10 | eventos do NetBox, provisionamento, reconciliação, cálculo, portal, resumo, retenção |
| `observe` | 2 | leitura do Netdisco e do LibreNMS |
| `collect` | `concurrency.collectors` (padrão 8) | coleta direta por equipamento (R12) |
| `provision` | `provision.concurrency` (padrão 4) | `provision_device`, `remove_device` e `post_provision_check`, com prazo `provision.job_timeout` por job (padrão 5 min, R12) |

## Ciclo de vida

- `jobs.NewClient` registra os workers. Sem nenhum, o cliente só insere jobs e não processa filas (o River exige pelo menos um worker). A partir da 0.4, o `serve` registra os jobs de provisionamento.
- O `serve` inicia os jobs com `StartRetrying`: se o banco não responder, o `serve` sobe assim mesmo (o `/readyz` mostra o banco fora) e tenta iniciar os jobs de novo a cada 10 s. Depois de `Stop`, nada é iniciado.
- O cliente é iniciado com um contexto que não é cancelado pelo sinal: o desligamento dos jobs é controlado só por `Stop`, independentemente da configuração do River.
- No desligamento (SIGINT/SIGTERM), o `serve` desliga o HTTP e os jobs em paralelo, com prazo de 45 s. `Stop` para de buscar jobs e espera os em andamento; depois de 30 s (`SoftStopTimeout`) cancela o contexto dos que restarem. Um job que ignora o cancelamento não impede a saída do processo: o pool do banco é fechado com limite de 5 s. Um segundo sinal encerra o processo na hora.
- O River registra seus logs no mesmo logger JSON, com `component=river`.

## Jobs previstos

| Job | Disparo | Fila | Versão |
| --- | --- | --- | --- |
| `observe_netdisco`, `observe_librenms` | Periódico, 1 h | `observe` | 0.2 |
| `netbox_event` | Webhook | `default` | 0.4 |
| `provision_device`, `remove_device`, `post_provision_check` | `netbox_event` e os próprios jobs | `provision` | 0.4 |
| `reconcile` | Periódico (`schedules.reconcile`, 2 min) e 2 min depois de cada evento do NetBox | `default` | 0.5 |
| `daily_summary` | Diário, no horário de `schedules.daily_summary` (fuso do LXC) | `default` | 0.5 |
| `render_portal` | Periódico e após eventos | `default` | 0.6 (o portal da 0.5 é dinâmico) |
| `collect_device` | Periódico por platform | `collect` | 0.6 |
| `compute_vlan_paths` | Não é job: é um passo do ciclo de importação/reconcile (M6.1, M6.2). Todo ciclo completo (todas as fontes, sem `--device`) calcula os caminhos de VLAN da visão mesclada e troca a tabela `vlan_paths`, e abre os findings de VLAN (`vlan_*`, origem `vlanpath`), também em dry-run. Os findings de VLAN que sumiram são fechados só se todos foram gravados e nenhum device falhou na leitura. Uma falha só é registrada no log e fica o estado do ciclo anterior (R11) | — | 0.6 |
| `retention_cleanup` | Diário, 03:00 | `default` | 1.0 |

Regras gerais: no máximo 5 tentativas com backoff; falha num equipamento vira finding `collect_failed` sem interromper o ciclo (R11).

## Provisionamento (0.4)

Registrados pelo `serve`, com `modes.provision` ([provisionamento.md](provisionamento.md)).

| Job | Inserido por | Unicidade | Faz |
| --- | --- | --- | --- |
| `netbox_event` | webhook, na mesma transação de `webhook_events` | a de `webhook_events` (por evento) | evento de device vira `provision_device`; outros modelos encerram |
| `provision_device` | `netbox_event`, para rodar 30 s depois; o próprio job, 1 h depois, com troca de IP pendente (`recheck`) | um por device ainda por rodar ou rodando (e uma conferência `recheck`) | aplica a tabela 3.3 com o estado lido na hora; com `recheck`, só confere a troca de IP |
| `remove_device` | `provision_device`, para depois de `provision.removal_grace` | um por device ainda por rodar | remove do LibreNMS e do Netdisco se o device continua saindo (R8) |
| `post_provision_check` | `provision_device` que cadastrou de fato, para 30 min depois | um por device ainda por rodar | confere a descoberta, escreve no journal do device e avisa no Telegram |
| `netdisco_auth` (M4.18) | periódico, a cada 1 min (e na subida), com `netdisco.device_auth.enabled` e a chave mestra | um por vez | mantém o bloco do Palantir no `device_auth` do Netdisco ([provisionamento.md](provisionamento.md#device_auth-do-netdisco-m418)); sem mudança no cadastro, não abre SSH |
| `provision_retry` (M4.11) | periódico, a cada 5 min (e na subida) | um por vez | põe na fila o `provision_device` dos devices do inventário com tentativa vencida (`device_inventory.next_attempt_at`), sem os que têm pendência de provisionamento em exceção; tira a tentativa da agenda na mesma transação |

A espera de 30 s junta os eventos próximos do mesmo device (criar e logo pôr a tag `monitorar`, por exemplo): o job lê o estado de então. A unicidade vale só para jobs ainda por rodar ou rodando (o River exige `running` na lista); depois de concluído, o próximo evento enfileira de novo. Um evento que chega com o job do device **rodando** (que pode ter lido o NetBox antes da mudança) ou em `retryable` (que pode ser descartado ao fim das tentativas), ou adiado bem além da espera normal (depois das tentativas, de hora em hora), enfileira um job de acompanhamento (`after` = id desse job), no máximo um por job. O `remove_device` que acorda antes da carência do marco de saída se adia (`JobSnooze`) pelo tempo que falta. `provision_device` e `remove_device` pegam uma trava consultiva por device (`pg_try_advisory_lock`, em `queries/provision.sql`) numa conexão dedicada, fora do pool, como o `migrate`: os jobs com trava não esgotam as conexões do pool, e fechar a conexão solta a trava mesmo se o unlock falhar; com outro job do mesmo device rodando, ou sem conseguir a conexão da trava (banco com problema), o job se adia por 10 s, sem gastar tentativa, e dois cadastros do mesmo device nunca rodam juntos. Essas conexões somam até `provision.concurrency` (padrão 4) ao pool do banco: o `max_connections` do PostgreSQL precisa comportar o pool mais elas. Um evento absorvido por um job do device que ainda não vai aplicá-lo (rodando, em retryable ou adiado) ganha acompanhamento, encadeado até 3 vezes. O evento de exclusão não é juntado a outro, porque é o único que traz o último estado do device.

## Reconcile (0.5)

Registrado pelo `serve` (M4.1). Roda o mesmo ciclo do `palantir import` ([cli.md](cli.md#reconcile)) no modo `modes.reconcile` (padrão `dry-run`): leitura ao vivo das fontes e do NetBox, mescla (R9), mudanças automáticas (R5), vínculos, pendências e execução em `import_runs`, sem planilhas em disco (as linhas ficam em `import_rows` e o `palantir import report` as refaz).

| Gatilho | Quando | `trigger` |
| --- | --- | --- |
| Agendado | a cada `schedules.reconcile` (padrão 2 min, decisão de 2026-11-30), job periódico do River | `reconcile-agendado` |
| Evento | todo `netbox_event` aceito agenda um ciclo para 2 min depois | `reconcile-evento` |
| Manual | `palantir reconcile`, ou **Rodar reconcile agora** no portal | `reconcile-manual` |
| Sincronizar | botão **Sincronizar** do portal (M4.9) | `sincronizar` |

- Um reconcile por vez, ainda por rodar ou rodando (unicidade por estado, sem os argumentos): o agendado e os de evento se juntam, e um ciclo demorado não acumula outros atrás dele.
- Um evento que chega com um reconcile **rodando** (que pode ter lido o NetBox antes da mudança) ganha um ciclo de acompanhamento (`after` = id desse job), um por ciclo em execução.
- Linhas repetidas (decisão de 2026-11-30): uma execução agendada ou por evento com as mesmas linhas de uma anterior desses gatilhos (`rows_hash`) é registrada sem gravar as linhas de novo e aponta para a que as tem (`rows_from`); o `palantir import report` lê de lá.
- Uma tentativa só: uma falha (fonte fora) não é repetida, porque o próximo ciclo agendado vem logo; o erro fica no log do job.
- Prazo por ciclo: `reconcile.job_timeout` (padrão 10 min, máximo 1 h, R12).
- `import`, `reconcile` manual e o job pegam a mesma trava consultiva (classe `IMP`, conexão fora do pool). O job que encontra outro ciclo rodando se adia 30 s (`JobSnooze`, sem gastar tentativa); os comandos manuais esperam a trava até 5 min, conferindo a cada 2 s.
- As gravações do ciclo no NetBox são do usuário `palantir`: os webhooks que elas geram são ignorados (R6) e não disparam outro reconcile.
- **Sincronização (M4.9):** ao fim de cada ciclo do job, a varredura põe na fila (`provision`, mesma unicidade do webhook, R3 e R12) o `provision_device` dos devices criados pelo próprio ciclo (o webhook deles é ignorado, R6) e, num ciclo completo (as duas fontes lidas, R11), dos devices do NetBox `active` com os pré-requisitos (R7) que faltam no LibreNMS (pelo `librenms_id` ou, sem ele, pelo IP primário como IP de gerência) ou no Netdisco (pelo `netdisco_ip` ou pelo IP primário, entre os IPs de gerência e de interface). O `provision_device` decide o resto pela tabela 3.3 em `modes.provision` (R2): cadastra no LibreNMS, só grava o `librenms_id` de quem já estava lá, ou pede a descoberta ao Netdisco. O agendado e o de evento pulam os devices com pendência de provisionamento em exceção e os que têm a próxima tentativa agendada pelo `provision_retry` (M4.11): quem já está no inventário segue o backoff dele (5 min, 15 min, 1 h e `provision.retry_max`), para não sondar nem anunciar no Telegram a cada ciclo um device que a ferramenta recusou ou não consegue descobrir (R12); o **Sincronizar** do portal inclui todos. Quem grava nas ferramentas é o `provision_device`, no modo `modes.provision`, mesmo com `modes.reconcile` em dry-run: é o modo do provisionamento que decide se o cadastro sai de fato. Um IP primário que o Netdisco vê como IP de interface de outro device (VIP, IP duplicado) conta como presente no Netdisco, como na busca do próprio provisionamento. O gatilho `sincronizar` fica na unicidade do job (`sync`): um reconcile agendado na fila não absorve o pedido. O resumo da execução (`import_runs.summary`, chave `sincronizacao`) traz quantos foram criados, quantos estavam só no LibreNMS, só no Netdisco ou em nenhuma das duas, quantos entraram na fila e a falha ao enfileirar, se houve (o ciclo segue). O `palantir import` e o `palantir reconcile` da linha de comando não varrem.

## Resumo diário (0.5)

Registrado pelo `serve` (M4.5). O `daily_summary` é um job periódico do River com agenda própria: todo dia no horário de `schedules.daily_summary` (padrão `08:00`), no fuso do LXC (`timedatectl`). O argumento é o dia (`AAAA-MM-DD`) e o job é único por dia em qualquer estado: um reinício do `serve` não manda o mesmo resumo duas vezes (R3). Ao subir, o `serve` confere o dia: se o horário de hoje já passou e o resumo do dia ainda não saiu (o serviço estava fora no horário, num deploy por exemplo), ele sai na hora. Até 3 tentativas, com prazo de 2 min cada (R12).

O resumo cobre as 24 horas anteriores e só lê o banco do Palantir:

- pendências novas por tipo, com até 3 exemplos cada, e o total de abertas;
- decisões de pessoas (exceção, aprovação, reabertura, com quem decidiu) e as resolvidas sozinhas pelo Palantir;
- provisionamento por ferramenta, ação, modo e resultado (sem os marcos de saída);
- execuções do ciclo de importação por gatilho e modo, com as mudanças gravadas (apply) ou só planejadas (dry-run);
- findings abertos e o link das pendências no portal (`portal.base_url`).

A primeira linha mostra os modos em uso, para ficar claro o que foi só simulado. O envio segue `telegram.mode`: `send` manda ao Telegram, `log` (padrão) registra a mensagem no log do serviço. O Telegram não é ferramenta da rede, por isso não há um `modes.*` para ele (decisão da M4.5). A lista de equipamentos com coleta direta desligada entra com os coletores (0.6).
