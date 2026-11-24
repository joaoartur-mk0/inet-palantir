# Provisionamento

> Especificação: desenvolvimento.md, seções 4.3 e 6.1, e regras R6–R8. Código: `internal/provision/` (decisão e serviço) e `internal/jobs/provision.go` (jobs). Tarefas M3.2–M3.5.

O NetBox comanda o LibreNMS e o Netdisco: cada evento de device recebido pelo [webhook](webhook.md) vira um `provision_device`, que lê o estado atual do device no NetBox e nas duas ferramentas, decide pela tabela abaixo e executa. Tudo respeita `modes.provision` (R2): em `dry-run`, nada é enviado, e cada ação fica registrada em `provisioning_log` com `result = skipped`.

## Tabela 3.3

A `docs/concepcao.md` ainda não foi exportada; esta tabela foi aprovada em 2026-11-23 e é a que o código segue (`provision.Decide`, `TestDecideTabela33`, um caso por linha).

| Situação no NetBox | LibreNMS | Netdisco |
| --- | --- | --- |
| `active` com os pré-requisitos (R7), ainda não cadastrado | cadastra (`add_device` com a SNMP do `credential_profile`, sem `force_add`) e grava `librenms_id` | pede descoberta (job `discover`) e grava `netdisco_ip` |
| `active` com os pré-requisitos, já cadastrado | nada; reativa se estava desativado | nada; descobre se ainda não conhece |
| `active` sem algum pré-requisito | nada | nada |
| `planned`, `staged`, `inventory`, `offline`, `failed` | nada (o que já está cadastrado continua) | nada |
| `decommissioning` | desativa na hora | nada |
| `decommissioning` depois da carência | remove | remove |
| excluído do NetBox | desativa na hora; remove depois da carência | remove depois da carência |
| autor do evento é o usuário `palantir` | ignorado (R6) | ignorado (R6) |

Pré-requisitos (R7): status `active`, IP primário, platform e tag `monitorar`. Sem eles, o device vira a pendência `provision_blocked` (chave `netbox-device:<id>`, que não muda quando o device é renomeado; o nome e os motivos ficam no detalhe) e nada é chamado; a pendência fecha sozinha quando o device fica completo ou deixa de ser `active`. Sem SNMP v1 ou v2c com community no `credential_profile` do device em `secrets.yaml` (v3 não é aceito pelo cadastro), o Netdisco ainda é provisionado e o LibreNMS fica na mesma pendência.

## Identidade nas ferramentas

- **LibreNMS:** pelo `librenms_id` do device; sem ele, pelo IP primário (o device é cadastrado com o IP como hostname). Um device que já estava no LibreNMS sem o vínculo não é cadastrado de novo: o Palantir só grava o `librenms_id`.
- **Netdisco:** pelo `netdisco_ip`; sem ele, pelo IP primário. A descoberta é pedida para esse mesmo IP, e o `netdisco_ip` existente não é reescrito.
- Os vínculos novos vão para os custom fields do device (só `librenms_id` e `netdisco_ip`, num PATCH; nome, tags e agrupamentos não mudam, R5) e para o `id_map`. O PATCH é feito pelo usuário `palantir`, e o webhook que ele gera é ignorado (R6).
- **Device excluído:** o webhook traz o último estado (nome, IP primário, `librenms_id`), que o Palantir guarda no `id_map` na hora; sem ele, o vínculo vem do `id_map`. Sem nenhum dos dois, não há o que desprovisionar.

## Carência (R8)

`decommissioning` e exclusão desativam na hora e agendam o `remove_device` para depois de `provision.removal_grace` (padrão 7 dias, mínimo 1 h). Na hora de remover, o estado é lido de novo: se o device voltou para outro status, nada é removido. A carência conta da **última** desativação registrada em `provisioning_log`: um device que voltou a `active` e saiu de novo espera a carência inteira outra vez (o job adia a si mesmo, sem gastar tentativa). Há no máximo uma remoção agendada por device.

## Conferência depois do cadastro (`post_provision_check`)

Quando um `provision_device` cadastra, reativa ou pede descoberta de fato (`apply`), o `post_provision_check` é agendado para 30 minutos depois. Ele lê o device de novo nas duas ferramentas, com os mesmos observadores do `palantir collect`, e monta uma mensagem com:

- LibreNMS: cadastrado ou não, `librenms_id` e número de interfaces;
- Netdisco: número de interfaces ou, se ainda não descobriu, o status do último job `discover` da fila;
- número de divergências entre as fontes no device (R9) e as fontes que não responderam.

A mensagem vai para o journal do device no NetBox (`info` quando tudo bate, `warning` quando algo pede atenção) e para o Telegram (`telegram.mode: send`) ou só para o log (`log`, padrão). Falha no Telegram não repete o job, porque o journal já foi escrito. Em `dry-run` não há conferência: nada foi cadastrado.

## Falhas e repetição

Falha numa ferramenta não impede a outra; o erro faz o job tentar de novo (até 5 vezes, com o backoff do River). A repetição é idempotente (R3): antes de decidir, a situação atual é lida de novo, e o que já foi feito não é refeito.
