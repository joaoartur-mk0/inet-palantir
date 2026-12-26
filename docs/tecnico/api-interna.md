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
| `GET /api/v1/map?site=&vlan=` | Mapa físico de um POP (`*`: todos), com as VLANs de cada enlace | viewer | 0.5 |
| `GET /api/v1/map/device?nome=&foto=` | Detalhe de um device da foto: IP, MAC, fabricante, modelo, VLANs e interfaces | viewer | 0.6 |
| `GET /api/v1/vlans?status=&q=` | Caminhos de VLAN do último ciclo completo | viewer | 0.6 |
| `POST /api/v1/pending/{id}/approve` | Aprova device novo sem site ou sem role: cria no NetBox com o site e a role escolhidos. Corpo `{"site": "...", "role": "...", "snmp_community": "..."}`; a comunidade só vale (e é obrigatória) para o descoberto, e nunca volta na resposta (R10) | approver | 0.5 |
| `POST /api/v1/pending/{id}/exception` | Marca como exceção | approver |
| `POST /api/v1/pending/{id}/reopen` | Reabre uma exceção | approver | 0.5 |
| `POST /api/v1/pending/{id}/retry` | Repete o provisionamento que falhou | approver | 0.5 | 0.5 |
| `GET /api/v1/provisioning?state=` | Inventário de provisionamento (M4.11) | viewer | 0.6 |
| `GET /api/v1/sync-matrix` | Matriz de sincronização (M4.17): `total`, `synced`, `outside_registry` e, por device do cadastro, `palantir`, `netbox`, `librenms` e `netdisco` (cada um `{ok, text}`) e `synced` | viewer | 0.6 |
| `POST /api/v1/provisioning/{id}/retry` | Tenta provisionar agora o device `{id}` do NetBox | approver | 0.6 |
| `GET /api/v1/vlans/{group}/{id}/path` | Caminho de uma VLAN | viewer | 0.6 |
| `POST /api/v1/run/reconcile` | Dispara reconciliação manual | approver | 0.5 |
| `POST /api/v1/run/sync` | Dispara o ciclo do Sincronizar | approver | 0.5 |
| `GET /api/v1/settings` | Grupos de configuração guardados no banco | approver | 0.6 |
| `PUT /api/v1/settings/{key}` | Troca um grupo de configuração | approver | 0.6 |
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

O mapa físico de um site (sem `site`, o primeiro; `site=*`, todos os POPs), montado da última foto da topologia ([portal.md](portal.md#mapa-físico)). Com `vlan=N` e sem `site`, mostra todos os POPs. Cada enlace traz as VLANs com as regras do cálculo de caminhos: `vlans` (carregadas pelas duas pontas), `vlans_one_side` (carregadas por uma ponta, com a outra sem dado, por exemplo só com a PVID), `all_vlans` (as duas pontas aceitam todas), `all_vlans_one_side` (uma aceita todas e a outra não diz) e `vlans_complete` (as VLANs fora das listas com certeza não passam; sem ele, não se sabe). Cada nó traz o `ip` de gerência quando a foto tem. Responde `404` enquanto não houver foto.

```json
{
  "site": "POP-CENTRO", "taken_at": "2026-12-01T16:41:00Z", "sites": ["POP-CENTRO", "POP-NORTE"],
  "nodes": [{"id": "RB-CENTRO-01", "site": "POP-CENTRO", "role": "rb", "platform": "routeros-v7", "ip": "10.0.0.1"},
            {"id": "RB-NORTE-01", "site": "POP-NORTE", "foreign": true}],
  "edges": [{"id": "RB-CENTRO-01|sfp1~RB-NORTE-01|sfp1", "source": "RB-CENTRO-01", "target": "RB-NORTE-01",
             "a_if": "sfp1", "b_if": "sfp1", "state": "porta-down", "origin": "lldp", "cable_id": 12}]
}
```

## GET /api/v1/map/device

O detalhe de um device (`nome`, como no NetBox) na última foto da topologia, para o painel de inspeção do mapa: `ip` (o primário do NetBox ou, sem ele, o observado), `mac` (MAC do chassi, só do Netdisco), `vendor`, `model`, `vlans` (a tabela de VLANs do device ou, sem ela, as VLANs que as portas carregam) e `interfaces` (todas as observadas, em ordem natural, com `description`, `admin_up`, `oper_up`, `speed_mbps`, `mac`, `mode`, `native`, `tagged` e `parent`). `all_vlans` indica que, sem tabela de VLANs, alguma porta aceita todas (`tagged-all`). Campos sem dado são omitidos; fotos anteriores a esta versão não têm nenhum deles. Com `foto=` (o `taken_at` do mapa aberto), responde `409` se a foto já mudou, para o painel não misturar duas fotos. `400` sem `nome`; `404` sem foto ou com o device fora dela. O portal guarda a última foto já decodificada e só a lê de novo quando ela muda.

```json
{
  "name": "RB-CENTRO-01", "site": "POP-CENTRO", "role": "rb", "platform": "routeros-v7", "netbox_id": 1,
  "ip": "10.0.0.1", "mac": "02:00:00:00:00:01", "vendor": "MikroTik", "model": "CCR2004",
  "vlans": [{"id": 10, "name": "clientes"}],
  "interfaces": [{"name": "ether1", "oper_up": true, "speed_mbps": 1000, "mode": "tagged", "native": 1, "tagged": [10]}]
}
```

## GET /api/v1/vlans

Lista os caminhos de VLAN gravados pelo último ciclo completo (M6.3), filtrados por `status` (`complete`, `partial`, `broken`, `multi_origin`, `no_origin`) e `q` (VID ou parte do nome): `[{"vlan": 10, "name": "clientes", "status": "complete", "origins": ["RB-CENTRO-01"], "hops": 3, "unreached": 0, "computed_at": "..."}]`.

## GET /api/v1/vlans/{group}/{id}/path

O caminho completo de uma VLAN (`group` é sempre `global`): os campos de `vlan_paths` (origens, saltos, não alcançados, motivos), `computed_at` e `findings`, os findings de VLAN abertos dela. `404` para grupo ou VID inválido ou VLAN sem caminho gravado.

## POST /api/v1/run/reconcile

Põe um reconcile manual na fila (gatilho `reconcile-manual`). Responde `{"message": "..."}`: enfileirado, ou já havia um na fila ou rodando. Exige approver e, contra CSRF, o cabeçalho `X-CSRF-Token` do portal ou `Content-Type: application/json` (que um formulário de outro site não envia):

```bash
curl -u noc -X POST -H 'Content-Type: application/json' https://palantir.example.net/api/v1/run/reconcile
```

## POST /api/v1/run/sync

Põe na fila o ciclo do Sincronizar (gatilho `sincronizar`, M4.9): importa o que o LibreNMS e o Netdisco veem e leva às duas ferramentas os devices do NetBox que faltam numa delas. Mesma resposta e mesmo cuidado contra CSRF do reconcile manual.

```bash
curl -u noc -X POST -H 'Content-Type: application/json' https://palantir.example.net/api/v1/run/sync
```

## Provisionamento (M4.11)

`GET /api/v1/provisioning?state=` devolve o inventário de estado, uma entrada por device do NetBox: `netbox_id`, `name`, `primary_ip`, `platform`, `netbox_status`, `monitored`, `state`, `reasons`, `librenms` (`ausente`, `ativo`, `desativado`), `librenms_id`, `netdisco_known`, `netdisco_job`, `mode`, `attempts`, `last_attempt_at`, `next_attempt_at` e `state_since`. `state` filtra por um estado ([provisionamento.md](provisionamento.md#inventário-de-estado-device_inventory-m411)); valor desconhecido devolve todos.

`POST /api/v1/provisioning/{id}/retry`, só approver e com o mesmo cuidado contra CSRF do reconcile manual, põe na fila um `provision_device` do device (modo `modes.provision`, R2). Responde `{"message": "..."}`: `200` (pedido, ou já havia um na fila), `404` para device fora do inventário e `409` para `nao_monitorado`, `inativo` e `excluido`, que mudam no NetBox.

## Configurações (M4.10)

Só com `config_storage: database` ([configuracao.md](configuracao.md#configurações-no-banco-config_storage-adr-0009)); com `file`, respondem `503`. Só approver. Nenhum segredo passa por aqui (R10).

`GET /api/v1/settings` devolve `{"settings": [{"key", "value", "updated_by", "updated_at", "restart"}]}`: `value` é o trecho YAML do grupo, na forma canônica, e `restart` diz o que dele só vale ao reiniciar (ausente quando tudo vale no ciclo seguinte).

`PUT /api/v1/settings/{key}` troca o grupo `key` (um de `concurrency`, `import`, `modes`, `provision`, `reconcile`, `schedules`, `telegram`, `vlanpath`) pelo trecho YAML de `{"value": "..."}`. O grupo inteiro é trocado: campo ausente volta ao padrão. A configuração inteira é validada antes de gravar; recusada, responde `400` com o motivo e nada é gravado. Gravado, entra no histórico (`settings_history`) com o usuário, e responde `200` com quando passa a valer. Mesmo cuidado contra CSRF do reconcile manual.

```bash
curl -u noc -X PUT -H 'Content-Type: application/json' \
  -d '{"value": "import: apply\nreconcile: apply\nprovision: apply\napprove_pending: apply\n"}' \
  https://palantir.example.net/api/v1/settings/modes
```

## Decisões sobre pendências

`POST /api/v1/pending/{id}/approve|exception|reopen|retry`, só approver, com o mesmo cuidado contra CSRF do reconcile manual (`X-CSRF-Token` ou `Content-Type: application/json`). Respondem `{"message": "..."}`: `200` quando a decisão foi aplicada, `404` para pendência inexistente, `409` quando ela não se aplica (já decidida, outro tipo, outro ciclo rodando) e `400` para escolha inválida. O `approve` recebe `site` e `role` no corpo JSON (`{"site": "pop-centro", "role": "sw"}`, com `Content-Type: application/json`) ou, pelo portal, como formulário com o token CSRF. As regras de cada uma estão em [portal.md](portal.md#decisões-sobre-pendências).

## Autenticação

Delegada ao proxy reverso, que autentica o usuário (basic auth no Caddy) e o repassa em `portal.auth.user_header`, aceito só de `trusted_proxies`; origem fora de `portal.sources` recebe `403`, sem usuário `401`, e rota de approver para viewer `403`. Detalhes em [portal.md](portal.md#autenticação-e-papéis). `/healthz`, `/readyz` e o webhook não exigem autenticação.
