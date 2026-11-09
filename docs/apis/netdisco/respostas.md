# Netdisco: modelos de resposta

> Coletado em 2026-11-09 na instância de produção (Netdisco 2.117000), só com GET, uma requisição por vez, numa amostra de 3 devices: um MikroTik RB3011 (RouterOS), um Huawei S6720 (VRP) e uma OLT ZTE. **Só nomes de campos e tipos**; nenhum valor real está neste arquivo. As respostas brutas ficam fora do Git, em `deploy/docker/.local/netdisco-raw/`. Gerado por inferência a partir das respostas: campos sempre vazios na amostra aparecem como `null` e precisam ser confirmados com mais dados.

## Convenções

- Tipos JSON: `string`, `integer`, `number`, `boolean`. `| null` = o campo veio vazio em pelo menos uma amostra.
- `(opcional)` = o campo apareceu em só parte dos itens ou das amostras.
- `<chave: IP, MAC ou número>` = objeto cujas chaves são dados (mapa), não nomes fixos.
- Datas e horários vêm como `string` (formato do PostgreSQL, ex.: `AAAA-MM-DD HH:MM:SS`); os campos `*_stamp` e `since_*` são texto formatado para exibição.

## Respostas comuns

| Status | Quando | Corpo |
| --- | --- | --- |
| 401 | Sem chave ou chave inválida/expirada | `{"error": "string", "return_url": "string"}` |
| 404 | Device ou porta inexistente, **ou** porta sem a entrada pedida (`neighbor`, `agg_master`, `last_node`, `power`, `wireless`) | `{"error": "Bad Device or Port", "return_url": "string"}` |

Observações da coleta:

- `.../port/{port}/neighbor` deu 404 também numa porta com vizinho LLDP: só responde quando o vizinho é um device descoberto pelo próprio Netdisco. O vizinho de cada porta vem nos campos `remote_*` de `.../ports`.
- `search/device` sempre devolve os campos de data (`*_stamp`, `since_*`, `uptime_age`) além dos pedidos em `fields`; `name` e `dns` só voltam se pedidos.
- A lista de portas traz `manual_topo`, indicando portas com topologia manual (ver decisão pendente sobre a M3.4 no [README.md](README.md)).
- `GET /logout` não foi chamado: invalidaria a chave usada na coleta.

## General

### `GET /api/v1/statistics`

Returns the latest row from the statistics table.

Status observado: 200.

```jsonc
{
  "day": "string",
  "device_count": "integer",
  "device_ip_count": "integer",
  "device_link_count": "integer",
  "device_port_count": "integer",
  "device_port_up_count": "integer",
  "ip_active_count": "integer",
  "ip_table_count": "integer",
  "netdisco_ver": "string",
  "node_active_count": "integer",
  "node_table_count": "integer",
  "perl_ver": "string",
  "pg_ver": "string",
  "phone_count": "integer",
  "python_ver": "string",
  "schema_ver": "string",
  "snmpinfo_ver": "string",
  "wap_count": "integer"
}
```

### `GET /logout`

Destroy user API Key and session cookie.

Status observado: pulada.

Não chamada na coleta (invalidaria a chave). Pelo swagger, responde `{}`.

## User

### `GET /api/v1/users`

List all users with their roles and token status.

Status observado: 200.

```jsonc
[
  {
    "admin": "boolean",
    "fullname": "null (sempre vazio na amostra)",
    "last_on": "string",
    "ldap": "boolean",
    "note": "null (sempre vazio na amostra)",
    "port_control": "boolean",
    "radius": "boolean",
    "tacacs": "boolean",
    "token_acl": "string",
    "token_auth_only": "boolean",
    "token_hint": "string",
    "token_permanent": "boolean",
    "username": "string"
  }
]
```

## Search

### `GET /api/v1/search/device`

Device Search.

Parâmetros de consulta: `q`, `name`, `location`, `dns`, `ip`, `description`, `mac`, `model`, `os`, `os_ver`, `vendor`, `layers`, `matchall`, `fields`, `seeallcolumns`, `limit`, `offset`.

Status observado: 200.

```jsonc
[
  {
    "chassis_id": "null (sempre vazio na amostra)",
    "first_seen_stamp": "string",
    "ip": "string",
    "last_arpnip_stamp": "string | null",
    "last_discover_stamp": "string",
    "last_macsuck_stamp": "string | null",
    "model": "string",
    "module_serials": [
      "string"
    ],
    "os": "string | null",
    "serial": "null (sempre vazio na amostra)",
    "since_first_seen": "string",
    "since_last_arpnip": "string | null",
    "since_last_discover": "string",
    "since_last_macsuck": "string | null",
    "uptime_age": "string",
    "vendor": "string"
  }
]
```

### `GET /api/v1/search/node`

Node Search.

Parâmetros de consulta: `q`, `partial`, `deviceports`, `port_context`, `show_vendor`, `archived`, `daterange`, `age_invert`.

Status observado: 200.

```jsonc
[]  // lista vazia na amostra
```

### `GET /api/v1/search/port`

Port Search.

Parâmetros de consulta: `q`, `partial`, `uplink`, `descr`, `ethernet`.

Status observado: 200.

```jsonc
[]  // lista vazia na amostra
```

### `GET /api/v1/search/vlan`

VLAN Search.

Parâmetros de consulta: `q`.

Status observado: 200.

```jsonc
[
  {
    "dns": "null (sempre vazio na amostra)",
    "ip": "string",
    "model": "string",
    "os": "string | null",
    "pcount": "integer",
    "vendor": "string",
    "vlans": {
      "description": "string",
      "vlan": "integer"
    }
  }
]
```

## Objects

### `GET /api/v1/object/device/{ip}`

Returns a row from the device table.

Status observado: 200.

```jsonc
{
  "chassis_id": "string",
  "contact": "string",
  "creation": "string",
  "custom_fields": "string",
  "description": "string",
  "dns": "null (sempre vazio na amostra)",
  "fan": "string | null",
  "ip": "string",
  "is_pseudo": "integer",
  "last_arpnip": "string",
  "last_discover": "string",
  "last_macsuck": "string | null",
  "layers": "string",
  "location": "string",
  "log": "null (sempre vazio na amostra)",
  "mac": "string | null",
  "model": "string",
  "name": "string",
  "os": "string | null",
  "os_ver": "string | null",
  "pae_is_enabled": "integer",
  "poe": "null (sempre vazio na amostra)",
  "ps1_status": "null (sempre vazio na amostra)",
  "ps1_type": "null (sempre vazio na amostra)",
  "ps2_status": "null (sempre vazio na amostra)",
  "ps2_type": "null (sempre vazio na amostra)",
  "serial": "string",
  "slots": "null (sempre vazio na amostra)",
  "snmp_class": "string",
  "snmp_engineid": "string",
  "snmp_ver": "integer",
  "tags": [],  // lista vazia na amostra
  "uptime": "integer",
  "vendor": "string",
  "vtp_domain": "null (sempre vazio na amostra)",
  "vtp_mode": "null (sempre vazio na amostra)"
}
```

### `GET /api/v1/object/device/{ip}/device_ips`

Returns device_ips rows for a given device.

Status observado: 200.

```jsonc
[
  {
    "alias": "string",
    "creation": "string",
    "dns": "null (sempre vazio na amostra)",
    "first_seen": "string",
    "ip": "string",
    "port": "string | null",
    "subnet": "string | null"
  }
]
```

### `GET /api/v1/object/device/{ip}/modules`

Returns modules rows for a given device.

Status observado: 200.

```jsonc
[
  {
    "class": "string",
    "creation": "string",
    "description": "string",
    "fru": "integer",
    "fw_ver": "string",
    "hw_ver": "string",
    "index": "integer",
    "ip": "string",
    "last_discover": "string",
    "model": "string",
    "name": "string | null",
    "parent": "integer",
    "pos": "integer",
    "serial": "string",
    "sw_ver": "string",
    "type": "string"
  }
]
```

### `GET /api/v1/object/device/{ip}/neighbors`

Returns layer 2 neighbor relation data for a given device.

Parâmetros de consulta: `scope`, `hops`, `vlan`.

Status observado: 200.

```jsonc
{
  "centernode": "string",
  "data": {
    "links": [],  // lista vazia na amostra
    "nodes": [
      {
        "COLORVALUE": "string",
        "ID": "string",
        "INFOSTRING": "string",
        "LABEL": "string",
        "LINK": "string",
        "ORIG_LABEL": "string",
        "SIZEVALUE": "integer"
      }
    ]
  },
  "newnodes": "integer",
  "numsizes": "integer"
}
```

### `GET /api/v1/object/device/{ip}/nodes`

Returns the nodes found on a given Device.

Parâmetros de consulta: `active_only`, `include`, `port_context`.

Status observado: 200.

```jsonc
[
  {
    "active": "integer",
    "mac": "string",
    "port": "string",
    "switch": "string",
    "time_first": "string",
    "time_last": "string",
    "time_recent": "string",
    "vlan": "string"
  }
]
```

### `GET /api/v1/object/device/{ip}/port/{port}`

Returns a row from the device_port table.

Status observado: 200.

```jsonc
"array | union"
```

### `GET /api/v1/object/device/{ip}/port/{port}/active_nodes`

Returns active_nodes rows for a given port.

Status observado: 200.

```jsonc
[
  {
    "active": "integer",
    "mac": "string",
    "port": "string",
    "switch": "string",
    "time_first": "string",
    "time_last": "string",
    "time_recent": "string",
    "vlan": "string"
  }
]
```

### `GET /api/v1/object/device/{ip}/port/{port}/active_nodes_with_age`

Returns active_nodes_with_age rows for a given port.

Status observado: 200.

```jsonc
[
  {
    "active": "integer",
    "mac": "string",
    "port": "string",
    "switch": "string",
    "time_first": "string",
    "time_last": "string",
    "time_last_age": "string",
    "time_recent": "string",
    "vlan": "string"
  }
]
```

### `GET /api/v1/object/device/{ip}/port/{port}/agg_master`

Returns the related agg_master table entry for a given port.

Status observado: 200, 404.

```jsonc
{
  "creation": "string",
  "custom_fields": "string",
  "descr": "string",
  "duplex": "null (sempre vazio na amostra)",
  "duplex_admin": "null (sempre vazio na amostra)",
  "first_seen": "string",
  "has_subinterfaces": "integer",
  "ip": "string",
  "is_master": "integer",
  "is_uplink": "null (sempre vazio na amostra)",
  "lastchange": "integer",
  "mac": "string",
  "manual_topo": "integer",
  "mtu": "integer",
  "name": "string",
  "port": "string",
  "pvid": "integer",
  "remote_id": "null (sempre vazio na amostra)",
  "remote_ip": "null (sempre vazio na amostra)",
  "remote_port": "null (sempre vazio na amostra)",
  "remote_type": "null (sempre vazio na amostra)",
  "slave_of": "null (sempre vazio na amostra)",
  "speed": "string",
  "speed_admin": "null (sempre vazio na amostra)",
  "stp": "null (sempre vazio na amostra)",
  "tags": [],  // lista vazia na amostra
  "type": "string",
  "up": "string",
  "up_admin": "string",
  "vlan": "string"
}
```

### `GET /api/v1/object/device/{ip}/port/{port}/last_node`

Returns the related last_node table entry for a given port.

Status observado: 200, 404.

```jsonc
{
  "active": "integer",
  "mac": "string",
  "oui": "string",
  "port": "string",
  "switch": "string",
  "time_first": "string",
  "time_last": "string",
  "time_recent": "string",
  "vlan": "string"
}
```

### `GET /api/v1/object/device/{ip}/port/{port}/logs`

Returns logs rows for a given port.

Status observado: 200.

```jsonc
[]  // lista vazia na amostra
```

### `GET /api/v1/object/device/{ip}/port/{port}/neighbor`

Returns the related neighbor table entry for a given port.

Status observado: 404.

Na amostra só houve 404 "Bad Device or Port" (porta sem essa entrada); o modelo de sucesso precisa ser confirmado com uma porta que tenha o dado.

### `GET /api/v1/object/device/{ip}/port/{port}/nodes`

Returns nodes rows for a given port.

Status observado: 200.

```jsonc
[
  {
    "active": "integer",
    "mac": "string",
    "port": "string",
    "switch": "string",
    "time_first": "string",
    "time_last": "string",
    "time_recent": "string",
    "vlan": "string"
  }
]
```

### `GET /api/v1/object/device/{ip}/port/{port}/nodes_with_age`

Returns nodes_with_age rows for a given port.

Status observado: 200.

```jsonc
[
  {
    "active": "integer",
    "mac": "string",
    "port": "string",
    "switch": "string",
    "time_first": "string",
    "time_last": "string",
    "time_last_age": "string",
    "time_recent": "string",
    "vlan": "string"
  }
]
```

### `GET /api/v1/object/device/{ip}/port/{port}/port_vlans`

Returns port_vlans rows for a given port.

Status observado: 200.

```jsonc
[
  {
    "creation": "string",
    "egress_tag": "integer",
    "ip": "string",
    "last_discover": "string",
    "native": "integer",
    "port": "string",
    "vlan": "integer",
    "vlantype": "null (sempre vazio na amostra)"
  }
]
```

### `GET /api/v1/object/device/{ip}/port/{port}/power`

Returns the related power table entry for a given port.

Status observado: 404.

Na amostra só houve 404 "Bad Device or Port" (porta sem essa entrada); o modelo de sucesso precisa ser confirmado com uma porta que tenha o dado.

### `GET /api/v1/object/device/{ip}/port/{port}/properties`

Returns the related properties table entry for a given port.

Status observado: 200.

```jsonc
{
  "error_disable_cause": "null (sempre vazio na amostra)",
  "faststart": "integer",
  "ifindex": "integer",
  "ip": "string",
  "pae_authconfig_port_control": "null (sempre vazio na amostra)",
  "pae_authconfig_port_status": "null (sempre vazio na amostra)",
  "pae_authconfig_state": "null (sempre vazio na amostra)",
  "pae_authsess_mab": "null (sempre vazio na amostra)",
  "pae_authsess_user": "null (sempre vazio na amostra)",
  "pae_is_authenticator": "null (sempre vazio na amostra)",
  "pae_is_supplicant": "null (sempre vazio na amostra)",
  "pae_last_eapol_frame_source": "null (sempre vazio na amostra)",
  "port": "string",
  "raw_speed": "integer",
  "remote_dns": "null (sempre vazio na amostra)",
  "remote_is_discoverable": "integer",
  "remote_is_phone": "integer",
  "remote_is_wap": "integer",
  "remote_model": "null (sempre vazio na amostra)",
  "remote_os_ver": "null (sempre vazio na amostra)",
  "remote_serial": "null (sempre vazio na amostra)",
  "remote_vendor": "null (sempre vazio na amostra)"
}
```

### `GET /api/v1/object/device/{ip}/port/{port}/ssid`

Returns ssid rows for a given port.

Status observado: 200.

```jsonc
[]  // lista vazia na amostra
```

### `GET /api/v1/object/device/{ip}/port/{port}/vlans`

Returns vlans rows for a given port.

Status observado: 200.

```jsonc
[
  {
    "creation": "string",
    "description": "string (opcional)",
    "egress_tag": "integer (opcional)",
    "ip": "string",
    "last_discover": "string",
    "native": "integer (opcional)",
    "port": "string (opcional)",
    "vlan": "integer",
    "vlantype": "null (sempre vazio na amostra) (opcional)"
  }
]
```

### `GET /api/v1/object/device/{ip}/port/{port}/wireless`

Returns the related wireless table entry for a given port.

Status observado: 404.

Na amostra só houve 404 "Bad Device or Port" (porta sem essa entrada); o modelo de sucesso precisa ser confirmado com uma porta que tenha o dado.

### `GET /api/v1/object/device/{ip}/port_vlans`

Returns port_vlans rows for a given device.

Status observado: 200.

```jsonc
[
  {
    "creation": "string",
    "egress_tag": "integer",
    "ip": "string",
    "last_discover": "string",
    "native": "integer",
    "port": "string",
    "vlan": "integer",
    "vlantype": "null (sempre vazio na amostra)"
  }
]
```

### `GET /api/v1/object/device/{ip}/ports`

Returns ports rows for a given device.

Status observado: 200.

```jsonc
[
  {
    "creation": "string",
    "custom_fields": "string",
    "descr": "string",
    "duplex": "string | null",
    "duplex_admin": "string | null",
    "first_seen": "string",
    "has_subinterfaces": "integer",
    "ip": "string",
    "is_master": "integer",
    "is_uplink": "integer | null",
    "lastchange": "integer",
    "mac": "string",
    "manual_topo": "integer",
    "mtu": "integer",
    "name": "string",
    "port": "string",
    "pvid": "integer | null",
    "remote_id": "string | null",
    "remote_ip": "string | null",
    "remote_port": "string | null",
    "remote_type": "string | null",
    "slave_of": "string | null",
    "speed": "string",
    "speed_admin": "null (sempre vazio na amostra)",
    "stp": "string | null",
    "tags": [],  // lista vazia na amostra
    "type": "string",
    "up": "string",
    "up_admin": "string",
    "vlan": "string | null"
  }
]
```

### `GET /api/v1/object/device/{ip}/power_modules`

Returns PoE module status and aggregated port statistics for a given device.

Status observado: 200.

```jsonc
[]  // lista vazia na amostra
```

### `GET /api/v1/object/device/{ip}/powered_ports`

Returns powered_ports rows for a given device.

Status observado: 200.

```jsonc
[
  {
    "admin": "string",
    "class": "null (sempre vazio na amostra)",
    "ip": "string",
    "module": "integer",
    "port": "string",
    "power": "integer",
    "status": "string"
  }
]
```

### `GET /api/v1/object/device/{ip}/ssids`

Returns ssids rows for a given device.

Status observado: 200.

```jsonc
[]  // lista vazia na amostra
```

### `GET /api/v1/object/device/{ip}/vlans`

Returns vlans rows for a given device.

Status observado: 200.

```jsonc
[
  {
    "creation": "string",
    "description": "string",
    "ip": "string",
    "last_discover": "string",
    "vlan": "integer"
  }
]
```

### `GET /api/v1/object/device/{ip}/wireless_ports`

Returns wireless_ports rows for a given device.

Status observado: 200.

```jsonc
[]  // lista vazia na amostra
```

### `GET /api/v1/object/vlan/{vlan}/nodes`

Returns the nodes found in a given VLAN.

Parâmetros de consulta: `active_only`, `include`.

Status observado: 200, pulada.

```jsonc
[]  // lista vazia na amostra
```

## Queue

### `GET /api/v1/queue/backends`

Return list of currently active backend names (usually FQDN).

Status observado: 200.

```jsonc
[
  "string"
]
```

### `GET /api/v1/queue/jobs`

Return jobs in the queue, optionally filtered by fields.

Parâmetros de consulta: `limit`, `device`, `port`, `action`, `status`, `username`, `userip`, `backend`.

Status observado: 200.

```jsonc
[
  {
    "action": "string",
    "backend": "string",
    "debug": "null (sempre vazio na amostra)",
    "device": "string",
    "device_key": "null (sempre vazio na amostra)",
    "duration": "string",
    "entered": "string",
    "entered_stamp": "string",
    "finished": "string",
    "finished_stamp": "string",
    "job": "integer",
    "log": "string",
    "port": "null (sempre vazio na amostra)",
    "started": "string",
    "started_stamp": "string",
    "status": "string",
    "subaction": "null (sempre vazio na amostra)",
    "userip": "null (sempre vazio na amostra)",
    "username": "null (sempre vazio na amostra)"
  }
]
```

### `GET /api/v1/queue/status`

Return counts of jobs by status. queued/running reflect current state; done/failed are optionally scoped by since..

Parâmetros de consulta: `since`.

Status observado: 200.

```jsonc
{
  "done": "integer",
  "failed": "integer",
  "queued": "integer",
  "running": "integer",
  "since": "string"
}
```

## Reports

### `GET /api/v1/report/device/deviceaddrnodns`

IPs without DNS Entries Report.

Status observado: 200.

```jsonc
[
  {
    "alias": "string",
    "contact": "string",
    "dns": "null (sempre vazio na amostra)",
    "ip": "string",
    "location": "string",
    "name": "string"
  }
]
```

### `GET /api/v1/report/device/devicebylocation`

Inventory by Location Report.

Status observado: 200.

```jsonc
[
  {
    "dns": "null (sempre vazio na amostra)",
    "ip": "string",
    "location": "string",
    "model": "string",
    "name": "string",
    "vendor": "string"
  }
]
```

### `GET /api/v1/report/device/devicednsmismatch`

Device Name / DNS Mismatches Report.

Status observado: 200.

```jsonc
[
  {
    "contact": "string",
    "dns": "null (sempre vazio na amostra)",
    "ip": "string",
    "location": "string",
    "name": "string"
  }
]
```

### `GET /api/v1/report/device/deviceinventory`

Device Inventory Report.

Status observado: 200.

```jsonc
[
  {
    "device_details": "string | null",
    "device_name": "string",
    "ip": "string",
    "location": "string",
    "model": "string",
    "os": "string | null",
    "serial": "string",
    "vendor": "string",
    "version": "string | null"
  }
]
```

### `GET /api/v1/report/device/devicemultipleaddresses`

Devices with Multiple Addresses Report.

Status observado: 200.

```jsonc
[
  {
    "contact": "string",
    "count": "integer",
    "devname": "string",
    "ip": "string",
    "location": "string"
  }
]
```

### `GET /api/v1/report/device/devicepoestatus`

Power over Ethernet (PoE) Status Report.

Status observado: 200.

```jsonc
[]  // lista vazia na amostra
```

### `GET /api/v1/report/device/devicesharedaddresses`

IPs on Multiple Devices Report.

Status observado: 200.

```jsonc
[]  // lista vazia na amostra
```

### `GET /api/v1/report/device/devicesmissingmodeloros`

Devices missing Model or OS Report.

Status observado: 200.

```jsonc
[
  {
    "device_details": "string | null",
    "device_name": "string",
    "ip": "string",
    "location": "string",
    "model": "string",
    "os": "null (sempre vazio na amostra)",
    "serial": "string",
    "snmp_class": "string",
    "vendor": "string",
    "version": "string | null"
  }
]
```

### `GET /api/v1/report/device/portutilization`

Port Utilization Report.

Parâmetros de consulta: `age_num`, `age_unit`.

Status observado: 200.

```jsonc
[
  {
    "dns": "null (sempre vazio na amostra)",
    "ip": "string",
    "port_count": "integer",
    "ports_free": "integer",
    "ports_in_use": "integer",
    "ports_shutdown": "integer"
  }
]
```

### `GET /api/v1/report/device/recentlyaddeddevices`

Recently Added Devices Report.

Parâmetros de consulta: `since`.

Status observado: 200.

```jsonc
[
  {
    "contact": "string",
    "creation": "string",
    "devname": "string",
    "ip": "string",
    "location": "string",
    "model": "string",
    "os": "string | null",
    "os_ver": "string | null",
    "serial": "string",
    "vendor": "string"
  }
]
```

### `GET /api/v1/report/ip/duplicateprivatenetworks`

Duplicate Private Networks Report.

Status observado: 200.

```jsonc
[
  {
    "count": "integer",
    "seen": [
      "string"
    ],
    "subnet": "string"
  }
]
```

### `GET /api/v1/report/ip/ipinventory`

IP Inventory Report.

Parâmetros de consulta: `subnet`, `daterange`, `age_invert`, `limit`, `never`.

Status observado: 200.

```jsonc
[
  {
    "active": "integer",
    "age": "string",
    "dns": "null (sempre vazio na amostra)",
    "ip": "string",
    "mac": "string",
    "nbname": "null (sempre vazio na amostra)",
    "node": "integer",
    "time_first": "string",
    "time_last": "string",
    "vendor": "string"
  }
]
```

### `GET /api/v1/report/ip/subnets`

Subnet Utilization Report.

Parâmetros de consulta: `subnet`, `daterange`, `age_invert`.

Status observado: 200.

```jsonc
[
  {
    "active": "integer",
    "percent": "integer",
    "subnet": "string",
    "subnet_size": "integer"
  }
]
```

### `GET /api/v1/report/node/nodemultiips`

Nodes with multiple active IP addresses Report.

Status observado: 200.

```jsonc
[
  {
    "dns": "null (sempre vazio na amostra)",
    "ip_count": "integer",
    "mac": "string",
    "name": "string",
    "port": "string",
    "switch": "string",
    "vendor": "string"
  }
]
```

### `GET /api/v1/report/node/nodesdiscovered`

Nodes discovered through LLDP/CDP Report.

Parâmetros de consulta: `remote_id`, `remote_type`, `aps`, `phones`, `matchall`.

Status observado: 200.

```jsonc
[
  {
    "dns": "null (sempre vazio na amostra)",
    "ip": "string",
    "name": "string",
    "port": "string",
    "remote_id": "string",
    "remote_ip": "string",
    "remote_port": "string | null",
    "remote_type": "string"
  }
]
```

### `GET /api/v1/report/port/duplexmismatch`

Mismatched Duplex Report.

Status observado: 200.

```jsonc
[]  // lista vazia na amostra
```

### `GET /api/v1/report/port/halfduplex`

Ports in Half Duplex Mode Report.

Status observado: 200.

```jsonc
[]  // lista vazia na amostra
```

### `GET /api/v1/report/port/portadmindown`

Ports Administratively Disabled Report.

Status observado: 200.

```jsonc
[
  {
    "description": "string",
    "dns": "null (sempre vazio na amostra)",
    "ip": "string",
    "name": "string",
    "port": "string",
    "up_admin": "string"
  }
]
```

### `GET /api/v1/report/port/portblocking`

Blocked - Spanning Tree Report.

Status observado: 200.

```jsonc
[]  // lista vazia na amostra
```

### `GET /api/v1/report/port/portmultinodes`

Ports with multiple nodes attached Report.

Parâmetros de consulta: `vlan`.

Status observado: 200.

```jsonc
[
  {
    "description": "string",
    "dns": "null (sempre vazio na amostra)",
    "ip": "string",
    "mac_count": "integer",
    "name": "string",
    "port": "string"
  }
]
```

### `GET /api/v1/report/port/portserrordisabled`

Blocked - Error-Disabled Report.

Status observado: 200.

```jsonc
[]  // lista vazia na amostra
```

### `GET /api/v1/report/port/portssid`

Port SSID Inventory Report.

Parâmetros de consulta: `ssid`.

Status observado: 200.

```jsonc
[]  // lista vazia na amostra
```

### `GET /api/v1/report/port/portswithmostvlans`

Ports with the most VLANs Report.

Parâmetros de consulta: `threshold`.

Status observado: 200.

```jsonc
[
  {
    "ip": "string",
    "port": "string",
    "vlans": "integer"
  }
]
```

### `GET /api/v1/report/port/portvlanmismatch`

Mismatched VLANs Report.

Status observado: 200.

```jsonc
[]  // lista vazia na amostra
```

### `GET /api/v1/report/vlan/devicevlancount`

VLAN Count per Device Report.

Status observado: 200.

```jsonc
[
  {
    "ip": "string",
    "vlans": "integer"
  }
]
```

### `GET /api/v1/report/vlan/vlaninventory`

VLAN Inventory Report.

Status observado: 200.

```jsonc
[
  {
    "dcount": "integer",
    "description": "string",
    "pcount": "integer",
    "vlan": "integer"
  }
]
```

### `GET /api/v1/report/vlan/vlanmultiplenames`

VLANs With Multiple Names Report.

Status observado: 200.

```jsonc
[
  {
    "dcount": "integer",
    "description": [
      "string"
    ],
    "pcount": "integer",
    "vlan": "integer"
  }
]
```

### `GET /api/v1/report/vlan/vlansneverconfigured`

VLANs Known but Not Configured Report.

Parâmetros de consulta: `chunk_size`.

Status observado: 200.

```jsonc
[
  {
    "ip": "string",
    "vlans": [
      "string"
    ]
  }
]
```

### `GET /api/v1/report/vlan/vlansonlyuplinks`

VLANs Only On Uplinks Report.

Parâmetros de consulta: `chunk_size`.

Status observado: 200.

```jsonc
[
  {
    "ip": "string",
    "vlans": [
      "string"
    ]
  }
]
```

### `GET /api/v1/report/vlan/vlansunused`

VLANs No Longer Used Report.

Parâmetros de consulta: `chunk_size`, `since`.

Status observado: 200.

```jsonc
[
  {
    "ip": "string",
    "vlans": [
      "string"
    ]
  }
]
```

### `GET /api/v1/report/wireless/apchanneldist`

Access Point Channel Distribution Report.

Status observado: 200.

```jsonc
[]  // lista vazia na amostra
```

### `GET /api/v1/report/wireless/apclients`

Access Point Client Count Report.

Status observado: 200.

```jsonc
[]  // lista vazia na amostra
```

### `GET /api/v1/report/wireless/apradiochannelpower`

Access Point Radios Channel and Power Report.

Status observado: 200.

```jsonc
[]  // lista vazia na amostra
```

### `GET /api/v1/report/wireless/ssidinventory`

SSID Inventory Report.

Status observado: 200.

```jsonc
[]  // lista vazia na amostra
```

