# API interna

> Especificação: desenvolvimento.md, seção 6.3. Código: `internal/api/`, `cmd/palantir/serve.go`.

O `palantir serve` expõe a API HTTP (Gin) em `listen` (padrão `127.0.0.1:8080`), atrás do proxy reverso com TLS. Toda resposta é JSON. Cada requisição é registrada no log JSON com método, rota, status e latência; `/healthz` e `/readyz` ficam em nível debug.

## Endpoints

| Método e rota | Uso | Papel | Disponível em |
| --- | --- | --- | --- |
| `GET /healthz` | Processo de pé | — | 0.1 |
| `GET /readyz` | Banco e ferramentas integradas acessíveis | — | 0.1 |
| `GET /api/v1/status` | Última execução de cada job e erros recentes | viewer | 0.5 |
| `GET /api/v1/pending?status=open` | Lista de pendências | viewer | 0.5 |
| `POST /api/v1/pending/{id}/approve` | Aprova e grava no NetBox | approver | 0.5 |
| `POST /api/v1/pending/{id}/exception` | Marca como exceção | approver | 0.5 |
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

Executa as verificações em paralelo, cada uma com limite de 5 s. Responde `200` se as obrigatórias passam (`database`) e `503` se alguma falha. As ferramentas externas (`netbox`, `netdisco`, `librenms`) aparecem no JSON com `"optional": true` e **não derrubam o status** (decisão de 2026-11-11): o `make deploy` usa este endpoint para decidir se mantém a versão nova e não pode reverter um binário saudável porque uma ferramenta está fora do ar. Com `?strict=1`, qualquer falha dá `503` (para monitoramento; o `wait-ready.sh` do ambiente local usa assim).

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

## Autenticação

Delegada ao proxy reverso (LDAP ou OIDC), que repassa usuário e grupos em cabeçalhos aceitos só a partir do próprio proxy. Implementada com o portal (0.5). `/healthz` e `/readyz` não exigem autenticação.
