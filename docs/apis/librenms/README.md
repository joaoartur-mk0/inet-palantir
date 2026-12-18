# Contrato da API do LibreNMS

> Fonte: os arquivos desta pasta, cópia da documentação oficial da API do LibreNMS (2026-11-09). [`index.md`](index.md) é a página de entrada; cada arquivo é uma categoria de rotas. **Versão instalada em produção: 26.10.2** (confirmada por `GET /api/v0/system` em 2026-11-09). O modelo de resposta de cada rota GET, observado nessa instância, está em **[respostas.md](respostas.md)** (campos aninhados, tipos e nulabilidade; nenhum valor real).

O LibreNMS é o especialista em estado e monitoramento (R9). O Palantir lê dele devices, portas, estado, VLANs, enlaces e inventário (0.2) e cadastra, desativa e remove devices conforme o NetBox (0.4, R7 e R8).

## Particularidades do contrato

- **API usada: v0** (`/api/v0`), a estável e documentada. A v1 ([`v1.md`](v1.md)) está em beta, vem desligada por padrão e só tem `health` e `system`; não é usada.
- **Respostas incompletas na documentação.** Os exemplos de device trazem `...` no lugar da maioria dos campos. Os campos reais estão em [respostas.md](respostas.md); os fixtures anonimizados para testes ficam em `testdata/librenms/`.
- **404 como "nada encontrado".** Listas vazias e recursos sem dado respondem `404 {"status": "error", "message": "..."}` (ex.: device sem IPs, sem enlaces, sem grupos). O cliente trata como "sem dado".
- **401** responde `{"message": "..."}`, sem o campo `status`.
- **Na instância da INET** (2026-11-09): 8 devices (Huawei VRP, Datacom DM4370, OLTs ZTE), nenhum MikroTik; grupos, VRFs, MPLS e NAC não são usados (404); `list_ospfv3` responde 500 ("Error retrieving ospfv3_nbrs"); `get_links` e `get_device_ip_addresses` dão 404 em parte dos devices.
- **Tipos inconsistentes.** O mesmo campo aparece como texto (`"device_id": "1"`, `"ignore": "0"`) ou número (`"ignore": 0`) conforme a rota. O cliente aceita os dois.
- **Device identificado por `:hostname`**, que aceita o hostname ou o `device_id`. O Palantir usa o `device_id` (guardado no custom field `librenms_id` e no `id_map`), que não muda se o hostname mudar.
- Sem OpenAPI: o cliente é escrito à mão, só com as rotas abaixo (desenvolvimento.md, seção 2).

## Autenticação

- Token criado na interface do LibreNMS (**Settings → API Settings → API Access**), no formato `{id}|{secret}`, exibido uma única vez.
- Cabeçalho `Authorization: Bearer <token>`. A v0 também aceita `X-Auth-Token`, mas o Palantir usa só `Bearer`.
- Token em `secrets.yaml` (`librenms_token`). No ambiente local apontado para a produção, usar um token de usuário somente leitura.

> **A confirmar:** o nível de usuário necessário para `add_device`, `update_device_field` e `del_device` (0.4). Leitura funciona com usuário de leitura global.

## Rotas usadas pelo Palantir

### Saúde

| Uso | Rota | Arquivo |
| --- | --- | --- |
| Checagem autenticada no `/readyz` (0.2) | `GET /api/v0/ping` → `{"message": "pong"}` | [System.md](System.md) |
| Versão instalada | `GET /api/v0/system` | [System.md](System.md) |

### Leitura — `Observer` (0.2)

| Uso | Rota | Parâmetros relevantes | Arquivo |
| --- | --- | --- | --- |
| Listar devices | `GET /api/v0/devices` | `type` (`all`, `active`, `ignored`, `up`, `down`, `disabled`, `os`, `mac`, `ipv4`, `hostname`, `sysName`, `device_id`, `serial`, `hardware`...), `query`, `order` | [Devices.md](Devices.md) `list_devices` |
| Detalhe do device | `GET /api/v0/devices/:hostname` | — | [Devices.md](Devices.md) `get_device` |
| Portas do device | `GET /api/v0/devices/:hostname/ports` | `columns` (lista de colunas); `with=vlans` (VLANs tagged e untagged por porta) | [Devices.md](Devices.md) `get_device_ports` |
| Detalhe de uma porta | `GET /api/v0/ports/:portid` | `with` (`vlans`, `device`, `statistics`) | [Ports.md](Ports.md) `get_port_info` |
| Hierarquia de portas (bond, VLAN sobre interface) | `GET /api/v0/devices/:hostname/port_stack` | — | [Devices.md](Devices.md) `get_port_stack` |
| IPs do device | `GET /api/v0/devices/:hostname/ip` | — | [Devices.md](Devices.md) `get_device_ip_addresses` |
| VLANs do device | `GET /api/v0/devices/:hostname/vlans` | — | [Switching.md](Switching.md) `get_vlans` |
| Enlaces LLDP/CDP do device | `GET /api/v0/devices/:hostname/links` | — (campos: `local_port_id`, `remote_device_id`, `remote_port`, `protocol`, `active`) | [Switching.md](Switching.md) `get_links` |
| Inventário (seriais, módulos) | `GET /api/v0/inventory/:hostname/all` | — | [Inventory.md](Inventory.md) `get_inventory_for_device` |
| Transceptores (sinal óptico) | `GET /api/v0/devices/:hostname/transceivers` | — | [Devices.md](Devices.md) `get_device_transceivers` |
| Disponibilidade | `GET /api/v0/devices/:hostname/availability` | — | [Devices.md](Devices.md) `availability` |

Para listagens grandes, sempre usar `columns` (a documentação recomenda isso em `get_all_ports`).

### Escrita — `MonitorRegistry` (0.4, sempre com `Mode`, R2)

| Uso | Rota | Corpo | Arquivo |
| --- | --- | --- | --- |
| Achar o device (`Lookup`) | `GET /api/v0/devices/:hostname` com o `librenms_id` ou, sem ele, o IP; se não achar, `GET /api/v0/devices?type=ipv4&query=<ip>` (ou `ipv6`), aceitando só um device (o mesmo device pode vir em mais de uma linha) | — (404 = não cadastrado) | [Devices.md](Devices.md) `get_device`, `list_devices` |
| IP consultado pelo LibreNMS (troca de IP) | `GET /api/v0/devices/:id`, campo `ip` (ou o hostname, se for IP) | — | [Devices.md](Devices.md) `get_device` |
| Cadastrar device (`Ensure`) | `POST /api/v0/devices` | `hostname` (IP primário do NetBox), `snmpver` (`v1` ou `v2c`, padrão `v2c`), `community` (da credencial SNMP do device no cadastro, `config.Secret`, R10, ADR 0010), `display_template` (nome do NetBox), `location` (site) e `override_sysLocation: true` | [Devices.md](Devices.md) `add_device` |
| Pedir redescoberta | `GET /api/v0/devices/:hostname/discover` | — | [Devices.md](Devices.md) `discover_device` |
| Trocar a credencial SNMP (`readd`) | `DELETE /api/v0/devices/:hostname` e `POST /api/v0/devices` | a API documentada não troca a `community` de um device existente: o Palantir remove e cadastra de novo (decisão de 2026-12-17) | [Devices.md](Devices.md) `del_device`, `add_device` |
| Desativar (`Disable`, decommissioning) e reativar (`Enable`) | `PATCH /api/v0/devices/:hostname` | `{"field": "disabled", "data": 1}` (ou `0`) | [Devices.md](Devices.md) `update_device_field` |
| Remover após a carência (`Remove`, R8) | `DELETE /api/v0/devices/:hostname` | — | [Devices.md](Devices.md) `del_device` |

> **A confirmar antes da 0.4:**
> - `update_device_field` recebe o **nome da coluna** do banco do LibreNMS. As colunas `disabled` e `ignore` aparecem nas respostas, mas a documentação não lista quais colunas a rota aceita; confirmar no laboratório.
> - `add_device` sem `force_add` faz as checagens de SNMP e de duplicidade. O Palantir **não usa `force_add`**: device que não responde vira pendência, não cadastro forçado.

## Rotas que o Palantir nunca usa

| Categoria | Motivo |
| --- | --- |
| Alertas, regras e transportes ([Alerts.md](Alerts.md)) | Configuração de monitoramento é da equipe, não do Palantir |
| Grupos de devices, pollers, serviços, faturamento, localizações | Fora do escopo |
| `update_port_description`, notas de porta, componentes, pais do host, manutenção, `rename_device` | Gravações que a especificação não prevê |
| Oxidized | Configurações dos equipamentos não são lidas pelo Palantir |
| Gráficos (PNG) | Sem uso; o portal não embute gráficos do LibreNMS |

## Arquivos desta pasta

[ARP](ARP.md) · [Alerts](Alerts.md) · [Bills](Bills.md) · [DeviceGroups](DeviceGroups.md) · [Devices](Devices.md) · [Inventory](Inventory.md) · [Locations](Locations.md) · [Logs](Logs.md) · [PollerGroups](PollerGroups.md) · [Pollers](Pollers.md) · [Port_Groups](Port_Groups.md) · [PortGroups](PortGroups.md) · [PortSecurity](PortSecurity.md) · [Ports](Ports.md) · [Routing](Routing.md) · [Services](Services.md) · [Switching](Switching.md) · [System](System.md) · [v1 (beta)](v1.md)
