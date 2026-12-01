# API interna

> Especificação: desenvolvimento.md, seção 6.3. Código: `internal/api/`, `cmd/palantir/serve.go`.

O `palantir serve` expõe a API HTTP (Gin) em `listen` (padrão `127.0.0.1:8080`), atrás do proxy reverso com TLS. As rotas `/api/` respondem JSON; o portal ([portal.md](portal.md)) usa o mesmo servidor. Cada requisição é registrada no log JSON com método, rota, status e latência; `/healthz` e `/readyz` ficam em nível debug.

## Endpoints

| Método e rota | Uso | Papel | Disponível em |
| --- | --- | --- | --- |
| `GET /healthz` | Processo de pé | — | 0.1 |
| `GET /readyz` | Banco e ferramentas integradas acessíveis | — | 0.1 |
| `GET /api/v1/status` | Última execução de cada job e erros recentes | viewer | 0.5 |
| `GET /api/v1/pending?status=open` | Lista de pendências | viewer | 0.5 |
| `GET /api/v1/map?site=` | Mapa físico de um POP | viewer | 0.5 |
| `POST /api/v1/pending/{id}/approve` | Aprova device novo sem site ou sem role: cria no NetBox com o site e a role escolhidos | approver | 0.5 |
| `POST /api/v1/pending/{id}/exception` | Marca como exceção | approver |
| `POST /api/v1/pending/{id}/reopen` | Reabre uma exceção | approver | 0.5 |
| `POST /api/v1/pending/{id}/retry` | Repete o provisionamento que falhou | approver | 0.5 | 0.5 |
| `GET /api/v1/vlans/{group}/{id}/path` | Caminho de uma VLAN | viewer | 0.6 |
| `POST /api/v1/run/reconcile` | Dispara reconciliação manual | approver | 0.5 |
| `POST /api/v1/run/collect/{device}` | Coleta um equipamento agora | approver | 0.6 |
| `POST /api/v1/webhooks/netbox` | Webhook do NetBox ([webhook.md](webhook.md)) | assinatura HMAC | 0.4 |

## GET /healthz

Responde `200` sempre que o processo está de pé, sem consultar dependências.

```json
{"status": "ok"}
```

## GET /readyz

Executa as verificações em paralelo, cada uma com limite de 5 s. Responde `200` se as obrigatórias passam (`database`) e `503` se alguma falha. As ferramentas externas (`netbox`, `netdisco`, `librenms`) aparecem no JSON com `"optional": true` e **não derrubam o status** (decisão de 2026-11-11): o `make deploy` usa este endpoint para decidir se mantém a versão nova e não pode reverter um binário saudável porque uma ferramenta está fora do ar. Com `?strict=1`, qualquer falha dá `503` (para monitoramento).

| Verificação | O que confere |
| --- | --- |
| `database` | O banco responde a um ping **e** não há migração pendente do Palantir nem do River (binário novo com banco antigo não está pronto). Só lê com `SELECT` simples: não cria tabela nem pega lock |
| `netbox`, `netdisco`, `librenms` | Leitura autenticada com o token de cada ferramenta, nas rotas de saúde dos contratos: `GET /api/status/` (NetBox), `GET /api/v1/statistics` (Netdisco) e `GET /api/v0/ping` (LibreNMS). Token inválido ou vencido falha (`HTTP 401`). O resultado de cada uma é reaproveitado por 10 s, para que sondas frequentes não virem uma requisição por chamada às ferramentas (R12) |

Exemplo com o token do Netdisco vencido (status `ok`: só `?strict=1` responderia `503`):

```json
{
  "status": "ok",
  "checks": {
    "database": {"ok": true, "latency_ms": 3},
    "netbox":   {"ok": true, "latency_ms": 12},
    "netdisco": {"ok": false, "latency_ms": 38, "error": "netdisco: GET /api/v1/statistics: HTTP 401: invalid or expired token", "optional": true},
    "librenms": {"ok": true, "latency_ms": 9}
  }
}
```

Um pânico num handler responde `500` e é registrado numa linha JSON com a pilha.

O `serve` sobe mesmo com o banco fora (as conexões são abertas sob demanda), para que o `/readyz` informe o problema em vez de o processo morrer.

## GET /api/v1/status

O último job de cada tipo no River e as 10 execuções mais recentes da importação e do reconcile.

```json
{
  "version": "0.5.0",
  "jobs": [{"kind": "reconcile", "state": "completed", "finalized_at": "2026-11-30T12:00:00Z"},
           {"kind": "provision_device", "state": "retryable", "last_error": "librenms: ..."}],
  "runs": [{"id": 7, "trigger": "reconcile-agendado", "mode": "dry-run", "started_at": "...", "finished_at": "...", "summary": {"mudancas": 2}}]
}
```

## GET /api/v1/pending

Pendências com `status` (`open`, `exception`, `resolved`; vazio ou `todas`: todas), até 500, as vistas mais recentemente primeiro. Cada item traz `id`, `kind`, `object_key`, `observed_value`, `source`, `status`, `first_seen` e `last_seen`.

## GET /api/v1/map

O mapa físico de um site (sem `site`, o primeiro), montado da última foto da topologia ([portal.md](portal.md#mapa-físico)). Responde `404` enquanto não houver foto.

```json
{
  "site": "POP-CENTRO", "taken_at": "2026-12-01T16:41:00Z", "sites": ["POP-CENTRO", "POP-NORTE"],
  "nodes": [{"id": "RB-CENTRO-01", "site": "POP-CENTRO", "role": "rb", "platform": "routeros-v7"},
            {"id": "RB-NORTE-01", "site": "POP-NORTE", "foreign": true}],
  "edges": [{"id": "RB-CENTRO-01|sfp1~RB-NORTE-01|sfp1", "source": "RB-CENTRO-01", "target": "RB-NORTE-01",
             "a_if": "sfp1", "b_if": "sfp1", "state": "porta-down", "origin": "lldp", "cable_id": 12}],
  "unavailable": ["librenms"]
}
```

## POST /api/v1/run/reconcile

Põe um reconcile manual na fila (gatilho `reconcile-manual`). Responde `{"message": "..."}`: enfileirado, ou já havia um na fila ou rodando. Exige approver e, contra CSRF, o cabeçalho `X-CSRF-Token` do portal ou `Content-Type: application/json` (que um formulário de outro site não envia):

```bash
curl -u noc -X POST -H 'Content-Type: application/json' https://palantir.example.net/api/v1/run/reconcile
```

## Decisões sobre pendências

`POST /api/v1/pending/{id}/approve|exception|reopen|retry`, só approver, com o mesmo cuidado contra CSRF do reconcile manual (`X-CSRF-Token` ou `Content-Type: application/json`). Respondem `{"message": "..."}`: `200` quando a decisão foi aplicada, `404` para pendência inexistente, `409` quando ela não se aplica (já decidida, outro tipo, outro ciclo rodando) e `400` para escolha inválida. O `approve` recebe `site` e `role` no corpo JSON (`{"site": "pop-centro", "role": "sw"}`, com `Content-Type: application/json`) ou, pelo portal, como formulário com o token CSRF. As regras de cada uma estão em [portal.md](portal.md#decisões-sobre-pendências).

## Autenticação

Delegada ao proxy reverso, que autentica o usuário (basic auth no Caddy) e o repassa em `portal.auth.user_header`, aceito só de `trusted_proxies`; origem fora de `portal.sources` recebe `403`, sem usuário `401`, e rota de approver para viewer `403`. Detalhes em [portal.md](portal.md#autenticação-e-papéis). `/healthz`, `/readyz` e o webhook não exigem autenticação.
