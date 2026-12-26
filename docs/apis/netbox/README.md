# Contrato da API do NetBox

> Fonte: `openapi.json` desta pasta (OpenAPI 3.0.3, compactado), exportado de `GET /api/schema/?format=json` do **NetBox 4.7.4** local (`netboxcommunity/netbox:v4.7.4-5.1.1`, a mesma versão da produção) em 2026-11-09. 322 rotas e 1111 schemas, com os modelos de requisição e resposta completos. O schema é genérico: não contém dados da instância.

O NetBox é a documentação da rede e o cadastro base; a fonte dos devices é o cadastro do Palantir (ADR 0010). O Palantir lê dele o cadastro (0.2), cria e atualiza na importação o que as fontes informam (0.3, ADR 0006), escreve no journal (0.4) e mantém tudo atualizado na reconciliação (0.5), sem tocar em tags nem agrupamentos que não venham do portal (R5). **Só apaga o device excluído pelo portal** (R4).

## Autenticação

- **Só tokens v2** no NetBox 4.7: `Authorization: Bearer nbt_<key>.<token>`. O formato antigo (`Authorization: Token <token>`) foi descontinuado no 4.5 e removido no 4.7, embora a descrição do `tokenAuth` no schema ainda cite os dois.
- O token pertence ao usuário de serviço `palantir` (`netbox.service_username`); webhooks cujo `username` é esse usuário são ignorados (R6).
- Token em `secrets.yaml` (`netbox_token`, `config.Secret`, R10). O prefixo fixo `nbt_` facilita a detecção de segredos vazados.
- Permissões: leitura para a 0.2; escrita nos objetos da importação a partir da 0.3; exclusão só de device, para a exclusão pelo portal (ADR 0010). Lista completa em `docs/operacao/deploy-lxc.md`. O cadastro base (custom fields, choice sets, roles) é criado pelo `palantir netbox-init` com um token de administrador informado na hora, nunca pelo token de serviço.

## Convenções da API

| Assunto | Como |
| --- | --- |
| Paginação | `limit` (padrão 50, máximo 1000) e `offset`. Resposta: `{"count", "next", "previous", "results": [...]}`; seguir `next` até `null` |
| Resposta reduzida | `brief=true` (representação mínima) ou `fields=a,b,c` (só os campos pedidos) |
| Dispositivos | `exclude=config_context` **não funciona no 4.7.4** (testado em 2026-11-10 no NetBox local: o campo continua vindo) e não está no schema; o Palantir não usa |
| Filtro por custom field | `cf_<nome>=<valor>` (ex.: `cf_palantir_collect=api`). Não aparece no schema porque os custom fields são definidos por instância |
| Filtro por tag | `tag=<slug>` (ex.: `tag=monitorar`) |
| Atualização parcial | `PATCH` com só os campos alterados; nunca `PUT` |
| Lote | `POST`/`PATCH` na rota de lista com um array JSON |
| Auditoria | Toda gravação aparece em `GET /api/core/object-changes/` com o usuário do token (filtros `user_id`, `request_id`); é onde a aprovação de pendências fica registrada com o usuário de serviço |

## Rotas usadas pelo Palantir

### Saúde

| Uso | Rota |
| --- | --- |
| Checagem autenticada no `/readyz` (0.2) | `GET /api/status/` (versão do NetBox, plugins, workers) |

### Leitura — `IntendedStore.Snapshot` (0.2)

| Objeto | Rota | Filtros e opções |
| --- | --- | --- |
| Devices | `GET /api/dcim/devices/` | `limit=1000`; `tag`, `status`, `site`, `role`, `platform`, `has_primary_ip`, `cf_<nome>` |
| Interfaces | `GET /api/dcim/interfaces/` | `device_id`, `limit=1000` |
| Cabos | `GET /api/dcim/cables/` | `device_id`, `site_id`; custom field `link_source`; `status` (`connected`, `planned`, `decommissioning`) e `bundle` (M4.7) |
| Wireless links (M4.7) | `GET /api/wireless/wireless-links/` | `interface_a` e `interface_b` (interface com `device`), `status`. Opcional: sem permissão (403), o ciclo segue sem eles |
| Cable bundles (M4.7) | `GET /api/dcim/cable-bundles/` | `name`. Opcional: sem permissão (403), o ciclo segue sem eles |
| IPs | `GET /api/ipam/ip-addresses/` | `device_id`, `assigned_object_id` |
| VLANs e grupos | `GET /api/ipam/vlans/`, `GET /api/ipam/vlan-groups/` | `group_id`, `vid` |
| Prefixos | `GET /api/ipam/prefixes/` | `site_id`, `vlan_id` |
| Cadastro base | `GET /api/dcim/sites/`, `/api/dcim/device-roles/`, `/api/dcim/platforms/`, `/api/dcim/device-types/`, `/api/dcim/manufacturers/` | `brief=true` |
| Custom fields e tags | `GET /api/extras/custom-fields/`, `GET /api/extras/custom-field-choice-sets/`, `GET /api/extras/tags/` | confere na inicialização que `palantir_collect`, `credential_profile`, `librenms_id`, `netdisco_ip`, `last_seen`, `firmware_version`, `link_source` e a tag `monitorar` existem |

### Escrita (sempre com `Mode`, R2)

| Versão | Uso | Rota |
| --- | --- | --- |
| 0.3 | Importação: criar devices, interfaces, IPs, VLANs e cabos (tag `importado-v1` no que for criado) | `POST /api/dcim/devices/`, `/api/dcim/interfaces/`, `/api/ipam/ip-addresses/`, `/api/ipam/vlans/`, `/api/dcim/cables/` |
| 0.3 | Atualizar objetos existentes conforme a visão mesclada (R5, ADR 0006): serial, firmware (`custom_fields.firmware_version`), modelo, interfaces (estado, descrição, VLANs, LAG), IPs, cabos; nunca nome, tags e agrupamentos | `PATCH` na rota do objeto |
| 0.3 | Tags atuais de uma interface, relidas antes de gravar `porta-inativa` | `GET /api/dcim/interfaces/{id}/` |
| 0.3 | `palantir netbox-init`: cadastro base, só criação, com token de administrador informado na hora (M2.5). Choice set: `name` e `extra_choices` (`[[valor, rótulo]]`); custom field: `name`, `type`, `object_types` (`["dcim.device"]`), `label`, `choice_set` (id) e `default`; role: `name`, `slug`, `color` | `POST /api/extras/custom-field-choice-sets/`, `/api/extras/custom-fields/`, `/api/extras/tags/`, `/api/dcim/manufacturers/`, `/api/dcim/platforms/`, `/api/dcim/device-roles/` |
| 0.3, 0.4 | Vínculos entre ferramentas (também depois do cadastro no LibreNMS e no Netdisco) | `PATCH /api/dcim/devices/{id}/` só com `custom_fields.librenms_id` e `custom_fields.netdisco_ip` |
| 0.4 | Registro no journal do device (`post_provision_check`) | `POST /api/extras/journal-entries/`: obrigatórios `assigned_object_type` (`dcim.device`), `assigned_object_id` e `comments`; `kind` `info` ou `warning`. Exige `add` em journal entry para o usuário `palantir` |
| 0.4 | Um device para o provisionamento | `GET /api/dcim/devices/?id=<id>` (lista vazia = excluído) |
| 0.5 | Reconciliação periódica: as mesmas atualizações da 0.3, em ciclo, e `last_seen` | `PATCH` na rota do objeto |
| 0.5.2 | Conexões (M4.7): criar wireless link entre interfaces sem fio; criar bundle e ligar a ele os cabos entre o mesmo par de devices; retirar (status `decommissioning`) a conexão ausente pelo prazo e devolver (`connected`) quando volta. Nunca apaga (R4) | `POST /api/wireless/wireless-links/` (`interface_a`, `interface_b`, `status`), `PATCH /api/wireless/wireless-links/{id}/` (`status`), `POST /api/dcim/cable-bundles/` (`name`), `PATCH /api/dcim/cables/{id}/` (`status`, `bundle`) |

| 0.6 | Exclusão pelo portal (ADR 0010, R4): apaga o device excluído no portal, depois de tirá-lo do LibreNMS e do Netdisco. O NetBox apaga junto as interfaces e solta IPs e cabos; 404 conta como já apagado. O webhook `deleted` que isso gera vem do usuário de serviço e é ignorado (R6) | `DELETE /api/dcim/devices/{id}/` (204) |

### Webhook (0.4)

Configurado no NetBox pela equipe, não pelo Palantir: um **Webhook** (`/api/extras/webhooks/`) apontando para `POST /api/v1/webhooks/netbox` do Palantir, com segredo (`netbox_webhook_secret`), e uma **Event Rule** (`/api/extras/event-rules/`) que o dispara para devices, interfaces, IPs e cabos. O NetBox assina o corpo com HMAC-SHA512 no cabeçalho `X-Hook-Signature`. Corpo padrão (sem body template) na 4.7.4: `event` (`created`, `updated`, `deleted`), `timestamp`, `object_type` (`dcim.device`), `data` (o objeto serializado), `request` (`id`, `user`, `path`, `method`; ausente em evento sem requisição) e `snapshots` ([webhook.md](../../tecnico/webhook.md#corpo-netbox-474)).

## Rotas que o Palantir nunca usa

| Rota | Motivo |
| --- | --- |
| `DELETE` em qualquer outra rota | O Palantir só apaga o device excluído pelo portal (R4, ADR 0010) |
| `PUT` | Substitui o objeto inteiro; o Palantir só faz `PATCH` |
| `/api/users/*`, `/api/extras/webhooks/`, `/api/extras/event-rules/` (escrita) | Administração do NetBox, feita pela equipe |

## Particularidades observadas

- Custom field de **seleção** volta como objeto `{"value": "...", "label": "..."}` (ex.: `palantir_collect`, `link_source`); texto e inteiro voltam como valor simples ou `null`.
- Velocidade de interface (`speed`) em **kbps**.
- O usuário de serviço só lê o que a permissão (`ObjectPermission`) permite; sem permissão de `view`, a lista volta vazia, não 403.
- O NetBox não tem campo nativo para versão de firmware: ela fica no custom field de texto `firmware_version` do device (decisão de 2026-11-11), lido no `Snapshot` (`Version`) e gravado pelo `Apply`.

## Geração do cliente (0.2)

O cliente é gerado com `oapi-codegen` (v2.8.2, `go tool`) a partir de `openapi.json` (desenvolvimento.md, seção 2), em `internal/sources/netbox/nbapi` (`make generate`). Como o schema tem 322 rotas, a geração é **filtrada** pelo `operationId` das rotas desta página (`oapi-codegen.yaml`): `status_retrieve`, `dcim_devices_list`, `dcim_devices_partial_update`, `dcim_interfaces_list`, `dcim_cables_list`, `ipam_ip_addresses_list`, `ipam_vlans_list`, `extras_custom_fields_list`. Mesmo assim o arquivo gerado tem cerca de 30 mil linhas, quase todas structs de filtros das listas (até 375 parâmetros por rota); só `github.com/oapi-codegen/runtime` entra no binário. Ao atualizar o NetBox: exportar o schema novo, substituir este arquivo, regenerar o cliente e rodar `make test-integration` no laboratório (desenvolvimento.md, seção 8.4).
