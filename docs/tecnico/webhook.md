# Webhook do NetBox

> Especificação: desenvolvimento.md, seção 6.2. Código: `internal/api/webhook.go` e `internal/jobs/webhook.go`. Tarefa M3.1.

`POST /api/v1/webhooks/netbox` recebe os eventos do NetBox e enfileira o job `netbox_event`, que decide o provisionamento e agenda um reconcile para 2 minutos depois ([jobs.md](jobs.md)). O webhook e a event rule são criados à mão no NetBox ([deploy-lxc.md](../operacao/deploy-lxc.md#webhook-no-netbox-manual)).

## Ordem das verificações

| Passo | Recusa | Resposta |
| --- | --- | --- |
| 1. Origem: o IP do cliente está em `netbox.webhook_sources` | fora da lista, ou lista vazia | `403` |
| 2. Corpo até 4 MiB | maior | `413` |
| 3. `X-Hook-Signature`: HMAC-SHA512 do corpo com `netbox_webhook_secret`, em hexadecimal, comparado em tempo constante | ausente, malformado ou diferente | `401` |
| 4. Corpo: `event` (`created`, `updated`, `deleted`), `object_type` e `data.id` | faltando ou inválido | `400` |
| 5. Grava em `webhook_events`; o mesmo evento repetido não grava nem enfileira de novo (R3) | — | `200 {"status":"repetido"}` |
| 6. `username` igual a `netbox.service_username`: registrado com `ignored = true`, não enfileirado (R6) | — | `200 {"status":"ignorado"}` |
| 7. Enfileira `netbox_event` na **mesma transação** do registro | — | `202 {"status":"enfileirado"}` |

Falha no banco responde `500`, sem registrar nada. O log de cada recusa tem o motivo e a origem, nunca o corpo nem o segredo (R10).

## Corpo (NetBox 4.7.4)

Sem body template, o NetBox manda (conferido em `extras/webhooks.py` da versão instalada e no `make docker-test`):

```json
{"event": "updated", "timestamp": "...", "object_type": "dcim.device",
 "data": {"id": 42, "name": "...", "primary_ip": {"address": "192.0.2.10/24"}, "custom_fields": {...}},
 "request": {"id": "<uuid>", "path": "...", "method": "PATCH", "GET": {}, "user": "<usuário>"},
 "snapshots": {"prechange": {...}, "postchange": {...}}}
```

O autor vem de `request.user` e o `request_id` de `request.id`. Um evento sem `request` (script ou job do próprio NetBox) não tem autor: não é do Palantir, que sempre grava pela API, e o instante (`timestamp`) identifica o reenvio.

## Origem atrás do proxy

A origem é o IP da conexão. O `X-Forwarded-For` só vale quando a conexão vem de um proxy de `trusted_proxies` (padrão: `127.0.0.1` e `::1`, o Caddy do LXC); de qualquer outro endereço o cabeçalho é ignorado, e um cliente não consegue se passar pelo NetBox.

## Deduplicação por objeto

O `request_id` do NetBox identifica a requisição HTTP, não o objeto: uma edição em lote ou a criação de um device com interfaces gera vários webhooks com o mesmo `request_id`. Um evento é identificado por `(request_id, model, object_id, event)` (migração 00003).

## Evento de IP

Num evento de `ipam.ipaddress` atribuído a uma interface de device, o job leva o id do device (`data.assigned_object.device.id`) e provisiona esse device: mudar o IP primário no IPAM não gera evento de device. Os outros modelos ficam registrados e não provisionam.

## Device excluído

No evento `deleted` de um device, o job leva o último estado mandado pelo NetBox (nome, IP primário na ordem `primary_ip4`, `primary_ip6`, `primary_ip`, como o resto do Palantir, e os custom fields `librenms_id` e `netdisco_ip`): depois da exclusão, não há mais de onde lê-los para desativar e remover o device no LibreNMS e no Netdisco.
