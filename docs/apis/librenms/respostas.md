# LibreNMS: modelos de resposta

> Coletado em 2026-11-09 na instância de produção (LibreNMS **26.10.2**, API v0), só com GET, uma requisição por vez, numa amostra de 3 dos 8 devices: uma OLT ZTE (`zxa10`), um Datacom DM4370 (`datacom-dmos`) e um Huawei S6720 (`vrp`). **Só nomes de campos e tipos**; nenhum valor real está neste arquivo. As respostas brutas ficam fora do Git, em `deploy/docker/.local/librenms-raw/`. Gerado por inferência: campos sempre vazios na amostra aparecem como `null` e precisam ser confirmados com mais dados.

## Convenções

- Tipos JSON: `string`, `integer`, `number`, `boolean`. `| null` = o campo veio vazio em pelo menos uma amostra.
- `(opcional)` = o campo apareceu em só parte dos itens ou das amostras.
- `<chave: IP, MAC ou número>` = objeto cujas chaves são dados (mapa), não nomes fixos.
- O mesmo campo pode vir como texto numa rota e número em outra (`device_id`, `ignore`, `disabled`); o cliente aceita os dois.

## Envelope e erros

Toda resposta JSON tem o envelope `{"status": "ok" | "error", "message": "string" (opcional), "count": "integer" (opcional), "<coleção>": [...]}`. Os modelos abaixo mostram o envelope completo.

| Status | Quando | Corpo |
| --- | --- | --- |
| 401 | Sem token ou token inválido | `{"message": "string"}` |
| 404 | **Nada encontrado** (lista vazia, device sem IPs, sem enlaces, recurso não usado na instância) | `{"status": "error", "message": "string"}` |
| 500 | Erro interno (observado só em `list_ospfv3`: "Error retrieving ospfv3_nbrs", OSPFv3 não coletado) | `{"status": "error", "message": "string"}` |

O cliente do Palantir trata 404 dessas rotas como "sem dado", não como falha.

## Rotas não chamadas

| Rota | Motivo |
| --- | --- |
| `get_alert` `GET /api/v0/faults/:id` | parâmetro sem valor na instância |
| `get_alert_rule` `GET /api/v0/rules/:id` | parâmetro sem valor na instância |
| `get_bill` `GET /api/v0/bills/:id` | parâmetro sem valor na instância |
| `get_bill_graph` `GET /api/v0/bills/:id/graphs/:graph_type` | devolve imagem (PNG) |
| `get_bill_graphdata` `GET /api/v0/bills/:id/graphdata/:graph_type` | parâmetro sem valor na instância |
| `get_bill_history` `GET /api/v0/bills/:id/history` | parâmetro sem valor na instância |
| `get_bill_history_graph` `GET /api/v0/bills/:id/history/:bill_hist_id/graphs/:graph_type` | devolve imagem (PNG) |
| `get_bill_history_graphdata` `GET /api/v0/bills/:id/history/:bill_hist_id/graphdata/:graph_type` | parâmetro sem valor na instância |
| `get_devices_by_group` `GET /api/v0/devicegroups/:name` | parâmetro sem valor na instância |
| `discover_device` `GET /api/v0/devices/:hostname/discover` | dispara redescoberta (efeito colateral) |
| `get_health_graph` `GET /api/v0/devices/:hostname/graphs/health/:type(/:sensor_id)` | devolve imagem (PNG) |
| `get_wireless_graph` `GET /api/v0/devices/:hostname/graphs/wireless/:type(/:sensor_id)` | devolve imagem (PNG) |
| `get_graph_generic_by_hostname` `GET /api/v0/devices/:hostname/:type` | devolve imagem (PNG) |
| `get_graph_by_service` `GET /api/v0/devices/:hostname/services/:service_id/graphs/:datasource` | devolve imagem (PNG) |
| `get_graph_by_port_hostname` `GET /api/v0/devices/:hostname/ports/:ifname/:type` | devolve imagem (PNG) |
| `search_oxidized` `GET api/v0/oxidized/config/search/:searchstring` | busca em configurações com senhas |
| `get_oxidized_config` `GET api/v0/oxidized/config/:hostname` | devolve configuração com senhas |
| `get_graph_by_portgroup` `GET /api/v0/portgroups/:group` | devolve imagem (PNG) |
| `get_graph_by_portgroup_multiport_bits` `GET /api/v0/portgroups/multiport/bits/:id` | devolve imagem (PNG) |
| `get_ports_by_group` `GET /api/v0/port_groups/:name` | parâmetro sem valor na instância |
| `edit_bgp_descr` `GET /api/v0/bgp/:id` | escrita (PATCH) |
| `get_vrf` `GET /api/v0/routing/vrf/:id` | parâmetro sem valor na instância |

## ARP

Documentação: [ARP.md](ARP.md).

### `list_arp`

`GET /api/v0/resources/ip/arp/:query` · status observado: 200.

```jsonc
{
  "arp": [],  // lista vazia na amostra
  "status": "string"
}
```

## Alerts

Documentação: [Alerts.md](Alerts.md).

### `list_alerts`

`GET /api/v0/faults` · status observado: 200.

```jsonc
{
  "alerts": [],  // lista vazia na amostra
  "count": "integer",
  "status": "string"
}
```

### `list_alert_rules`

`GET /api/v0/rules` · status observado: 200.

```jsonc
{
  "count": "integer",
  "rules": [],  // lista vazia na amostra
  "status": "string"
}
```

### `get_alert_template`

`GET /api/v0/alert_templates/:id` · status observado: 200.

```jsonc
{
  "alert_templates": [
    {
      "alert_rules": [],  // lista vazia na amostra
      "id": "integer",
      "name": "string",
      "template": "string",
      "title": "string",
      "title_rec": "string"
    }
  ],
  "count": "integer",
  "status": "string"
}
```

### `list_alert_templates`

`GET /api/v0/alert_templates` · status observado: 200.

```jsonc
{
  "alert_templates": [
    {
      "alert_rules": [],  // lista vazia na amostra
      "id": "integer",
      "name": "string",
      "template": "string",
      "title": "string | null",
      "title_rec": "string | null"
    }
  ],
  "count": "integer",
  "status": "string"
}
```

## Bills

Documentação: [Bills.md](Bills.md).

### `list_bills`

`GET /api/v0/bills` · status observado: 200.

```jsonc
{
  "bills": [],  // lista vazia na amostra
  "count": "integer",
  "status": "string"
}
```

## DeviceGroups

Documentação: [DeviceGroups.md](DeviceGroups.md).

### `get_devicegroups`

`GET /api/v0/devicegroups` · status observado: 404.

Sem dado na amostra: 404 "No device groups found".

Modelo de sucesso a confirmar quando houver dado na instância.

## Devices

Documentação: [Devices.md](Devices.md).

### `get_device`

`GET /api/v0/devices/:hostname` · status observado: 200.

```jsonc
{
  "count": "integer",
  "devices": [
    {
      "agent_uptime": "integer",
      "authalgo": "null (sempre vazio na amostra)",
      "authlevel": "null (sempre vazio na amostra)",
      "authname": "null (sempre vazio na amostra)",
      "authpass": "null (sempre vazio na amostra)",
      "bgpLocalAs": "null (sempre vazio na amostra)",
      "community": "string",
      "cryptoalgo": "null (sempre vazio na amostra)",
      "cryptopass": "null (sempre vazio na amostra)",
      "device_id": "integer",
      "disable_notify": "integer",
      "disabled": "integer",
      "display": "string",
      "display_template": "string",
      "features": "null (sempre vazio na amostra)",
      "hardware": "string | null",
      "hostname": "string",
      "icon": "string",
      "ignore": "integer",
      "ignore_status": "integer",
      "inserted": "string",
      "ip": "string",
      "last_discovered": "string",
      "last_discovered_timetaken": "number",
      "last_ping": "string",
      "last_ping_timetaken": "number",
      "last_poll_attempted": "null (sempre vazio na amostra)",
      "last_polled": "string",
      "last_polled_timetaken": "number",
      "lat": "null (sempre vazio na amostra)",
      "lng": "null (sempre vazio na amostra)",
      "location": "string | null",
      "location_id": "integer | null",
      "max_depth": "integer",
      "mtu_status": "integer",
      "notes": "null (sempre vazio na amostra)",
      "os": "string",
      "override_sysLocation": "integer",
      "overwrite_ip": "null (sempre vazio na amostra)",
      "poller_group": "integer",
      "port": "integer",
      "port_association_mode": "integer",
      "purpose": "null (sempre vazio na amostra)",
      "retries": "null (sempre vazio na amostra)",
      "serial": "null (sempre vazio na amostra)",
      "snmpEngineID": "string",
      "snmp_disable": "integer",
      "snmpver": "string",
      "status": "integer",
      "status_reason": "string",
      "sysContact": "string | null",
      "sysDescr": "string",
      "sysName": "string",
      "sysObjectID": "string",
      "timeout": "null (sempre vazio na amostra)",
      "transport": "string",
      "type": "string",
      "uptime": "integer",
      "version": "string | null"
    }
  ],
  "status": "string"
}
```

### `availability`

`GET /api/v0/devices/:hostname/availability` · status observado: 200.

```jsonc
{
  "availability": [
    {
      "availability_perc": "string",
      "duration": "integer"
    }
  ],
  "status": "string"
}
```

### `outages`

`GET /api/v0/devices/:hostname/outages` · status observado: 200.

```jsonc
{
  "outages": [
    {
      "going_down": "integer",
      "up_again": "integer"
    }
  ],
  "status": "string"
}
```

### `get_graphs`

`GET /api/v0/devices/:hostname/graphs` · status observado: 200.

```jsonc
{
  "count": "integer",
  "graphs": [
    {
      "desc": "string",
      "name": "string"
    }
  ],
  "status": "string"
}
```

### `list_available_health_graphs`

`GET /api/v0/devices/:hostname/health(/:type)(/:sensor_id)` · status observado: 200.

```jsonc
{
  "count": "integer",
  "graphs": [
    {
      "desc": "string",
      "name": "string"
    }
  ],
  "status": "string"
}
```

### `list_available_wireless_graphs`

`GET /api/v0/devices/:hostname/wireless(/:type)(/:sensor_id)` · status observado: 200.

```jsonc
{
  "count": "integer",
  "graphs": [
    {
      "desc": "string",
      "name": "string"
    }
  ],
  "status": "string"
}
```

### `get_device_wireless_sensors`

`GET /api/v0/devices/:hostname/wireless-sensors` · status observado: 200, 404.

```jsonc
{
  "count": "integer",
  "status": "string",
  "wireless_sensors": [
    {
      "access_point_id": "null (sempre vazio na amostra)",
      "device_id": "integer",
      "entPhysicalIndex": "null (sempre vazio na amostra)",
      "entPhysicalIndex_measured": "null (sempre vazio na amostra)",
      "lastupdate": "string",
      "rrd_type": "string",
      "sensor_aggregator": "string",
      "sensor_alert": "integer",
      "sensor_class": "string",
      "sensor_current": "integer",
      "sensor_custom": "string",
      "sensor_deleted": "integer",
      "sensor_descr": "string",
      "sensor_divisor": "integer",
      "sensor_id": "integer",
      "sensor_index": "string",
      "sensor_limit": "null (sempre vazio na amostra)",
      "sensor_limit_low": "null (sempre vazio na amostra)",
      "sensor_limit_low_warn": "null (sempre vazio na amostra)",
      "sensor_limit_warn": "null (sempre vazio na amostra)",
      "sensor_multiplier": "integer",
      "sensor_oids": [
        "string"
      ],
      "sensor_prev": "integer",
      "sensor_type": "string"
    }
  ]
}
```

Sem dado na amostra: 404 "No wireless sensors found".

### `get_device_ports`

`GET /api/v0/devices/:hostname/ports` · status observado: 200.

```jsonc
{
  "ports": [
    {
      "ifName": "string",
      "ifOperStatus": "string",
      "port_id": "integer"
    }
  ],
  "status": "string"
}
```

### `get_device_fdb`

`GET /api/v0/devices/:hostname/fdb` · status observado: 200.

```jsonc
{
  "ports_fdb": [
    {
      "created_at": "string",
      "device_id": "integer",
      "mac_address": "string",
      "port_id": "integer",
      "ports_fdb_id": "integer",
      "updated_at": "string",
      "vlan_id": "integer"
    }
  ],
  "status": "string"
}
```

### `get_device_nac`

`GET /api/v0/devices/:hostname/nac` · status observado: 200.

```jsonc
{
  "ports_nac": [],  // lista vazia na amostra
  "status": "string"
}
```

### `get_device_ip_addresses`

`GET /api/v0/devices/:hostname/ip` · status observado: 200, 404.

```jsonc
{
  "addresses": [
    {
      "context_name": "string",
      "ipv4_address": "string",
      "ipv4_address_id": "integer",
      "ipv4_network_id": "integer",
      "ipv4_prefixlen": "integer",
      "port_id": "integer"
    }
  ],
  "count": "integer",
  "status": "string"
}
```

Sem dado na amostra: 404 "Device N does not have any IP addresses".

### `get_port_stack`

`GET /api/v0/devices/:hostname/port_stack` · status observado: 200.

```jsonc
{
  "mappings": [],  // lista vazia na amostra
  "status": "string"
}
```

### `get_device_transceivers`

`GET /api/v0/devices/:hostname/transceivers` · status observado: 200.

```jsonc
{
  "status": "string",
  "transceivers": [
    {
      "cable": "null (sempre vazio na amostra)",
      "channels": "integer",
      "connector": "null (sempre vazio na amostra)",
      "created_at": "string",
      "date": "null (sempre vazio na amostra)",
      "ddm": "null (sempre vazio na amostra)",
      "device_id": "integer",
      "distance": "integer",
      "encoding": "null (sempre vazio na amostra)",
      "entity_physical_index": "integer",
      "id": "integer",
      "index": "string",
      "model": "string",
      "oui": "null (sempre vazio na amostra)",
      "port_id": "integer",
      "revision": "null (sempre vazio na amostra)",
      "serial": "string",
      "type": "string",
      "updated_at": "string",
      "vendor": "string",
      "wavelength": "integer"
    }
  ]
}
```

### `get_components`

`GET /api/v0/devices/:hostname/components` · status observado: 200.

```jsonc
{
  "status": "string"
}
```

### `get_port_stats_by_port_hostname`

`GET /api/v0/devices/:hostname/ports/:ifname` · status observado: 200.

```jsonc
{
  "count": "integer",
  "port": {
    "deleted": "integer",
    "device_id": "integer",
    "disabled": "integer",
    "ifAdminStatus": "string",
    "ifAdminStatus_prev": "string",
    "ifAlias": "string",
    "ifConnectorPresent": "string | null",
    "ifDescr": "string",
    "ifDuplex": "null (sempre vazio na amostra)",
    "ifInErrors": "integer",
    "ifInErrors_delta": "integer",
    "ifInErrors_prev": "integer",
    "ifInErrors_rate": "integer",
    "ifInOctets": "integer",
    "ifInOctets_delta": "integer",
    "ifInOctets_prev": "integer",
    "ifInOctets_rate": "integer",
    "ifInUcastPkts": "integer",
    "ifInUcastPkts_delta": "integer",
    "ifInUcastPkts_prev": "integer",
    "ifInUcastPkts_rate": "integer",
    "ifIndex": "integer",
    "ifLastChange": "integer",
    "ifMtu": "integer",
    "ifName": "string",
    "ifOperStatus": "string",
    "ifOperStatus_prev": "string",
    "ifOutErrors": "integer",
    "ifOutErrors_delta": "integer",
    "ifOutErrors_prev": "integer",
    "ifOutErrors_rate": "integer",
    "ifOutOctets": "integer",
    "ifOutOctets_delta": "integer",
    "ifOutOctets_prev": "integer",
    "ifOutOctets_rate": "integer",
    "ifOutUcastPkts": "integer",
    "ifOutUcastPkts_delta": "integer",
    "ifOutUcastPkts_prev": "integer",
    "ifOutUcastPkts_rate": "integer",
    "ifPhysAddress": "string",
    "ifSpeed": "integer",
    "ifSpeed_prev": "integer",
    "ifTrunk": "null (sempre vazio na amostra)",
    "ifType": "string",
    "ifVlan": "string | null",
    "ifVrf": "integer",
    "ignore": "integer",
    "in_perc": "number",
    "in_pps": "string",
    "in_rate": "string",
    "out_perc": "number",
    "out_pps": "string",
    "out_rate": "string",
    "pagpDeviceId": "null (sempre vazio na amostra)",
    "pagpEthcOperationMode": "null (sempre vazio na amostra)",
    "pagpGroupIfIndex": "null (sempre vazio na amostra)",
    "pagpOperationMode": "null (sempre vazio na amostra)",
    "pagpPartnerDeviceId": "null (sempre vazio na amostra)",
    "pagpPartnerDeviceName": "null (sempre vazio na amostra)",
    "pagpPartnerGroupIfIndex": "null (sempre vazio na amostra)",
    "pagpPartnerIfIndex": "null (sempre vazio na amostra)",
    "pagpPartnerLearnMethod": "null (sempre vazio na amostra)",
    "pagpPortState": "null (sempre vazio na amostra)",
    "poll_period": "integer",
    "poll_prev": "integer",
    "poll_time": "integer",
    "portName": "null (sempre vazio na amostra)",
    "port_descr_circuit": "null (sempre vazio na amostra)",
    "port_descr_descr": "null (sempre vazio na amostra)",
    "port_descr_notes": "null (sempre vazio na amostra)",
    "port_descr_speed": "null (sempre vazio na amostra)",
    "port_descr_type": "null (sempre vazio na amostra)",
    "port_id": "integer"
  },
  "status": "string"
}
```

### `list_sensors`

`GET /api/v0/resources/sensors` · status observado: 200.

```jsonc
{
  "sensors": [
    {
      "device_id": "integer",
      "entPhysicalIndex": "string | null",
      "entPhysicalIndex_measured": "string | null",
      "group": "string | null",
      "lastupdate": "string",
      "poller_type": "string",
      "rrd_type": "string",
      "sensor_alert": "integer",
      "sensor_class": "string",
      "sensor_current": "number",
      "sensor_custom": "string",
      "sensor_deleted": "integer",
      "sensor_descr": "string",
      "sensor_divisor": "integer",
      "sensor_id": "integer",
      "sensor_index": "string",
      "sensor_limit": "number | null",
      "sensor_limit_low": "number | null",
      "sensor_limit_low_warn": "number | null",
      "sensor_limit_warn": "number | null",
      "sensor_multiplier": "integer",
      "sensor_oid": "string",
      "sensor_prev": "number | null",
      "sensor_type": "string",
      "user_func": "string | null"
    }
  ],
  "status": "string"
}
```

### `list_devices`

`GET /api/v0/devices` · status observado: 200.

```jsonc
{
  "count": "integer",
  "devices": [
    {
      "agent_uptime": "integer",
      "authalgo": "null (sempre vazio na amostra)",
      "authlevel": "null (sempre vazio na amostra)",
      "authname": "null (sempre vazio na amostra)",
      "authpass": "null (sempre vazio na amostra)",
      "bgpLocalAs": "integer | null",
      "community": "string",
      "cryptoalgo": "null (sempre vazio na amostra)",
      "cryptopass": "null (sempre vazio na amostra)",
      "dependency_parent_hostname": "null (sempre vazio na amostra)",
      "dependency_parent_id": "null (sempre vazio na amostra)",
      "device_id": "integer",
      "disable_notify": "integer",
      "disabled": "integer",
      "display": "string",
      "display_template": "string",
      "features": "null (sempre vazio na amostra)",
      "hardware": "string | null",
      "hostname": "string",
      "icon": "string",
      "ignore": "integer",
      "ignore_status": "integer",
      "inserted": "string",
      "ip": "string",
      "last_discovered": "string",
      "last_discovered_timetaken": "number",
      "last_ping": "string",
      "last_ping_timetaken": "number",
      "last_poll_attempted": "null (sempre vazio na amostra)",
      "last_polled": "string",
      "last_polled_timetaken": "number",
      "lat": "null (sempre vazio na amostra)",
      "lng": "null (sempre vazio na amostra)",
      "location": "string | null",
      "location_id": "integer | null",
      "max_depth": "integer",
      "mtu_status": "integer",
      "notes": "null (sempre vazio na amostra)",
      "os": "string",
      "override_sysLocation": "integer",
      "overwrite_ip": "null (sempre vazio na amostra)",
      "poller_group": "integer",
      "port": "integer",
      "port_association_mode": "integer",
      "purpose": "null (sempre vazio na amostra)",
      "retries": "null (sempre vazio na amostra)",
      "serial": "string | null",
      "snmpEngineID": "string",
      "snmp_disable": "integer",
      "snmpver": "string",
      "status": "integer",
      "status_reason": "string",
      "sysContact": "string | null",
      "sysDescr": "string",
      "sysName": "string",
      "sysObjectID": "string",
      "timeout": "null (sempre vazio na amostra)",
      "transport": "string",
      "type": "string",
      "uptime": "integer",
      "version": "string | null"
    }
  ],
  "status": "string"
}
```

### `device_under_maintenance`

`GET /api/v0/devices/:hostname/maintenance` · status observado: 200.

```jsonc
{
  "is_under_maintenance": "boolean",
  "status": "string"
}
```

### `list_oxidized`

`GET /api/v0/oxidized(/:hostname)` · status observado: 200.

```jsonc
[
  {
    "hostname": "string",
    "ip": "string",
    "os": "string"
  }
]
```

### `get_device_groups`

`GET /api/v0/devices/:hostname/groups` · status observado: 404.

Sem dado na amostra: 404 "No device groups found".

Modelo de sucesso a confirmar quando houver dado na instância.

## Inventory

Documentação: [Inventory.md](Inventory.md).

### `get_inventory`

`GET /api/v0/inventory/:hostname` · status observado: 200.

```jsonc
{
  "count": "integer",
  "inventory": [
    {
      "device_id": "integer",
      "entPhysicalAlias": "string | null",
      "entPhysicalAssetID": "string | null",
      "entPhysicalClass": "string",
      "entPhysicalContainedIn": "integer",
      "entPhysicalDescr": "string",
      "entPhysicalFirmwareRev": "string",
      "entPhysicalHardwareRev": "string",
      "entPhysicalIndex": "integer",
      "entPhysicalIsFRU": "string | null",
      "entPhysicalMfgDate": "string | null",
      "entPhysicalMfgName": "string",
      "entPhysicalModelName": "string",
      "entPhysicalName": "string | null",
      "entPhysicalParentRelPos": "integer",
      "entPhysicalSerialNum": "string",
      "entPhysicalSoftwareRev": "string | null",
      "entPhysicalVendorType": "string",
      "entPhysical_id": "integer",
      "ifIndex": "null (sempre vazio na amostra)"
    }
  ],
  "status": "string"
}
```

### `get_inventory_for_device`

`GET /api/v0/inventory/:hostname/all` · status observado: 200.

```jsonc
{
  "count": "integer",
  "inventory": [
    {
      "device_id": "integer",
      "entPhysicalAlias": "string | null",
      "entPhysicalAssetID": "string | null",
      "entPhysicalClass": "string",
      "entPhysicalContainedIn": "integer",
      "entPhysicalDescr": "string",
      "entPhysicalFirmwareRev": "string",
      "entPhysicalHardwareRev": "string",
      "entPhysicalIndex": "integer",
      "entPhysicalIsFRU": "string | null",
      "entPhysicalMfgDate": "string | null",
      "entPhysicalMfgName": "string",
      "entPhysicalModelName": "string",
      "entPhysicalName": "string | null",
      "entPhysicalParentRelPos": "integer",
      "entPhysicalSerialNum": "string",
      "entPhysicalSoftwareRev": "string | null",
      "entPhysicalVendorType": "string",
      "entPhysical_id": "integer",
      "ifIndex": "integer | null"
    }
  ],
  "status": "string"
}
```

## Locations

Documentação: [Locations.md](Locations.md).

### `list_locations`

`GET /api/v0/resources/locations` · status observado: 200.

```jsonc
{
  "count": "integer",
  "locations": [
    {
      "fixed_coordinates": "integer",
      "id": "integer",
      "lat": "null (sempre vazio na amostra)",
      "lng": "null (sempre vazio na amostra)",
      "location": "string",
      "timestamp": "string"
    }
  ],
  "status": "string"
}
```

## Logs

Documentação: [Logs.md](Logs.md).

### `list_eventlog`

`GET /api/v0/logs/eventlog/:hostname` · status observado: 200.

```jsonc
{
  "count": "integer",
  "logs": [
    {
      "datetime": "string",
      "device_id": "integer",
      "event_id": "integer",
      "host": "integer",
      "hostname": "string",
      "message": "string",
      "reference": "null (sempre vazio na amostra)",
      "severity": "integer",
      "sysName": "string",
      "type": "string",
      "username": "string"
    }
  ],
  "status": "string",
  "total": "integer"
}
```

### `list_syslog`

`GET /api/v0/logs/syslog/:hostname` · status observado: 200.

```jsonc
{
  "count": "integer",
  "logs": [],  // lista vazia na amostra
  "status": "string",
  "total": "integer"
}
```

### `list_alertlog`

`GET /api/v0/logs/alertlog/:hostname` · status observado: 200.

```jsonc
{
  "count": "integer",
  "logs": [],  // lista vazia na amostra
  "status": "string",
  "total": "integer"
}
```

### `list_authlog`

`GET /api/v0/logs/authlog` · status observado: 200.

```jsonc
{
  "count": "integer",
  "logs": [
    {
      "address": "string",
      "datetime": "string",
      "id": "integer",
      "result": "string",
      "user": "string"
    }
  ],
  "status": "string",
  "total": "integer"
}
```

## Pollers

Documentação: [Pollers.md](Pollers.md).

### `list_pollers`

`GET /api/v0/pollers` · status observado: 200.

```jsonc
{
  "pollers": [
    {
      "devices": "integer",
      "id": "integer",
      "last_polled": "string",
      "poller_details": {
        "librenms_version": "string",
        "os_version": "string",
        "php_version": "string"
      },
      "poller_name": "string",
      "time_taken": "integer"
    }
  ],
  "status": "string"
}
```

### `list_poller_log`

`GET /api/v0/pollers/log` · status observado: 200.

```jsonc
{
  "count": "integer",
  "log": [
    {
      "display_name": "string",
      "hostname": "string",
      "last_polled": "string",
      "last_polled_timetaken": "number",
      "poller_group": "string",
      "poller_group_id": "integer"
    }
  ],
  "status": "string"
}
```

## PortSecurity

Documentação: [PortSecurity.md](PortSecurity.md).

### `get_all_port_security`

`GET /api/v0/port_security` · status observado: 200.

```jsonc
{
  "port": [],  // lista vazia na amostra
  "status": "string"
}
```

### `get_port_security_by_port`

`GET /api/v0/port_security/port/:port_id` · status observado: 200.

```jsonc
{
  "count": "integer",
  "port": [],  // lista vazia na amostra
  "status": "string"
}
```

### `get_port_security_by_hostname`

`GET /api/v0/port_security/device/:hostname` · status observado: 200.

```jsonc
{
  "count": "integer",
  "port": [],  // lista vazia na amostra
  "status": "string"
}
```

## Port_Groups

Documentação: [Port_Groups.md](Port_Groups.md).

### `get_port_groups`

`GET /api/v0/port_groups` · status observado: 404.

Sem dado na amostra: 404 "No port groups found".

Modelo de sucesso a confirmar quando houver dado na instância.

## Ports

Documentação: [Ports.md](Ports.md).

### `get_all_ports`

`GET /api/v0/ports` · status observado: 200.

```jsonc
{
  "ports": [
    {
      "ifName": "string",
      "port_id": "integer"
    }
  ],
  "status": "string"
}
```

### `search_ports`

`GET /api/v0/ports/search/:field/:search` · status observado: 200.

```jsonc
{
  "ports": [
    {
      "device_id": "integer",
      "ifAlias": "string",
      "ifIndex": "integer",
      "ifName": "string",
      "port_id": "integer"
    }
  ],
  "status": "string"
}
```

### `search_ports in specific field(s)`

`GET /api/v0/ports/search/:field/:search` · status observado: 200.

```jsonc
{
  "ports": [
    {
      "device_id": "integer",
      "ifAlias": "string",
      "ifIndex": "integer",
      "ifName": "string",
      "port_id": "integer"
    }
  ],
  "status": "string"
}
```

### `ports_with_associated_mac`

`GET /api/v0/ports/mac/:search?filter=first` · status observado: 200.

```jsonc
{
  "ports": {
    "deleted": "integer",
    "device_id": "integer",
    "disabled": "integer",
    "fdb_entries_count": "integer",
    "ifAdminStatus": "string",
    "ifAdminStatus_prev": "string",
    "ifAlias": "string",
    "ifConnectorPresent": "string",
    "ifDescr": "string",
    "ifDuplex": "string",
    "ifInErrors": "integer",
    "ifInErrors_delta": "integer",
    "ifInErrors_prev": "integer",
    "ifInErrors_rate": "integer",
    "ifInOctets": "integer",
    "ifInOctets_delta": "integer",
    "ifInOctets_prev": "integer",
    "ifInOctets_rate": "integer",
    "ifInUcastPkts": "integer",
    "ifInUcastPkts_delta": "integer",
    "ifInUcastPkts_prev": "integer",
    "ifInUcastPkts_rate": "integer",
    "ifIndex": "integer",
    "ifLastChange": "integer",
    "ifMtu": "integer",
    "ifName": "string",
    "ifOperStatus": "string",
    "ifOperStatus_prev": "string",
    "ifOutErrors": "integer",
    "ifOutErrors_delta": "integer",
    "ifOutErrors_prev": "integer",
    "ifOutErrors_rate": "integer",
    "ifOutOctets": "integer",
    "ifOutOctets_delta": "integer",
    "ifOutOctets_prev": "integer",
    "ifOutOctets_rate": "integer",
    "ifOutUcastPkts": "integer",
    "ifOutUcastPkts_delta": "integer",
    "ifOutUcastPkts_prev": "integer",
    "ifOutUcastPkts_rate": "integer",
    "ifPhysAddress": "string",
    "ifSpeed": "integer",
    "ifSpeed_prev": "integer",
    "ifTrunk": "null (sempre vazio na amostra)",
    "ifType": "string",
    "ifVlan": "null (sempre vazio na amostra)",
    "ifVrf": "integer",
    "ignore": "integer",
    "pagpDeviceId": "null (sempre vazio na amostra)",
    "pagpEthcOperationMode": "null (sempre vazio na amostra)",
    "pagpGroupIfIndex": "null (sempre vazio na amostra)",
    "pagpOperationMode": "null (sempre vazio na amostra)",
    "pagpPartnerDeviceId": "null (sempre vazio na amostra)",
    "pagpPartnerDeviceName": "null (sempre vazio na amostra)",
    "pagpPartnerGroupIfIndex": "null (sempre vazio na amostra)",
    "pagpPartnerIfIndex": "null (sempre vazio na amostra)",
    "pagpPartnerLearnMethod": "null (sempre vazio na amostra)",
    "pagpPortState": "null (sempre vazio na amostra)",
    "poll_period": "integer",
    "poll_prev": "integer",
    "poll_time": "integer",
    "portName": "null (sempre vazio na amostra)",
    "port_descr_circuit": "null (sempre vazio na amostra)",
    "port_descr_descr": "null (sempre vazio na amostra)",
    "port_descr_notes": "null (sempre vazio na amostra)",
    "port_descr_speed": "null (sempre vazio na amostra)",
    "port_descr_type": "null (sempre vazio na amostra)",
    "port_id": "integer"
  },
  "status": "string"
}
```

### `get_port_info`

`GET /api/v0/ports/:portid?with=vlans` · status observado: 200.

```jsonc
{
  "port": [
    {
      "deleted": "integer",
      "device_id": "integer",
      "disabled": "integer",
      "ifAdminStatus": "string",
      "ifAdminStatus_prev": "string",
      "ifAlias": "string",
      "ifConnectorPresent": "string",
      "ifDescr": "string",
      "ifDuplex": "null (sempre vazio na amostra)",
      "ifInErrors": "integer",
      "ifInErrors_delta": "integer",
      "ifInErrors_prev": "integer",
      "ifInErrors_rate": "integer",
      "ifInOctets": "integer",
      "ifInOctets_delta": "integer",
      "ifInOctets_prev": "integer",
      "ifInOctets_rate": "integer",
      "ifInUcastPkts": "integer",
      "ifInUcastPkts_delta": "integer",
      "ifInUcastPkts_prev": "integer",
      "ifInUcastPkts_rate": "integer",
      "ifIndex": "integer",
      "ifLastChange": "integer",
      "ifMtu": "integer",
      "ifName": "string",
      "ifOperStatus": "string",
      "ifOperStatus_prev": "string",
      "ifOutErrors": "integer",
      "ifOutErrors_delta": "integer",
      "ifOutErrors_prev": "integer",
      "ifOutErrors_rate": "integer",
      "ifOutOctets": "integer",
      "ifOutOctets_delta": "integer",
      "ifOutOctets_prev": "integer",
      "ifOutOctets_rate": "integer",
      "ifOutUcastPkts": "integer",
      "ifOutUcastPkts_delta": "integer",
      "ifOutUcastPkts_prev": "integer",
      "ifOutUcastPkts_rate": "integer",
      "ifPhysAddress": "string",
      "ifSpeed": "integer",
      "ifSpeed_prev": "integer",
      "ifTrunk": "null (sempre vazio na amostra)",
      "ifType": "string",
      "ifVlan": "null (sempre vazio na amostra)",
      "ifVrf": "integer",
      "ignore": "integer",
      "pagpDeviceId": "null (sempre vazio na amostra)",
      "pagpEthcOperationMode": "null (sempre vazio na amostra)",
      "pagpGroupIfIndex": "null (sempre vazio na amostra)",
      "pagpOperationMode": "null (sempre vazio na amostra)",
      "pagpPartnerDeviceId": "null (sempre vazio na amostra)",
      "pagpPartnerDeviceName": "null (sempre vazio na amostra)",
      "pagpPartnerGroupIfIndex": "null (sempre vazio na amostra)",
      "pagpPartnerIfIndex": "null (sempre vazio na amostra)",
      "pagpPartnerLearnMethod": "null (sempre vazio na amostra)",
      "pagpPortState": "null (sempre vazio na amostra)",
      "poll_period": "integer",
      "poll_prev": "integer",
      "poll_time": "integer",
      "portName": "null (sempre vazio na amostra)",
      "port_descr_circuit": "null (sempre vazio na amostra)",
      "port_descr_descr": "null (sempre vazio na amostra)",
      "port_descr_notes": "null (sempre vazio na amostra)",
      "port_descr_speed": "null (sempre vazio na amostra)",
      "port_descr_type": "null (sempre vazio na amostra)",
      "port_id": "integer",
      "vlans": []  // lista vazia na amostra
    }
  ],
  "status": "string"
}
```

### `get_port_ip_info`

`GET /api/v0/ports/:portid/ip` · status observado: 404.

Sem dado na amostra: 404 "Port N does not have any IP addresses".

Modelo de sucesso a confirmar quando houver dado na instância.

### `get_port_transceiver`

`GET /api/v0/ports/:portid/transceiver` · status observado: 200.

```jsonc
{
  "status": "string",
  "transceivers": []  // lista vazia na amostra
}
```

### `get_port_description`

`GET /api/v0/ports/:portid/description` · status observado: 200.

```jsonc
{
  "port_description": "string",
  "status": "string"
}
```

## Routing

Documentação: [Routing.md](Routing.md).

### `list_bgp`

`GET /api/v0/bgp` · status observado: 200.

```jsonc
{
  "bgp_sessions": [
    {
      "astext": "string",
      "bgpLocalAddr": "string",
      "bgpPeerAdminStatus": "string",
      "bgpPeerDescr": "string",
      "bgpPeerFsmEstablishedTime": "integer",
      "bgpPeerIdentifier": "string",
      "bgpPeerIface": "null (sempre vazio na amostra)",
      "bgpPeerInTotalMessages": "integer",
      "bgpPeerInUpdateElapsedTime": "integer",
      "bgpPeerInUpdates": "integer",
      "bgpPeerLastErrorCode": "integer",
      "bgpPeerLastErrorSubCode": "integer",
      "bgpPeerLastErrorText": "null (sempre vazio na amostra)",
      "bgpPeerOutTotalMessages": "integer",
      "bgpPeerOutUpdates": "integer",
      "bgpPeerRemoteAddr": "string",
      "bgpPeerRemoteAs": "integer",
      "bgpPeerState": "string",
      "bgpPeer_id": "integer",
      "context_name": "string",
      "device_id": "integer",
      "vrf_id": "null (sempre vazio na amostra)"
    }
  ],
  "count": "integer",
  "status": "string"
}
```

### `get_bgp`

`GET /api/v0/bgp/:id` · status observado: 200.

```jsonc
{
  "bgp_session": [
    {
      "astext": "string",
      "bgpLocalAddr": "string",
      "bgpPeerAdminStatus": "string",
      "bgpPeerDescr": "string",
      "bgpPeerFsmEstablishedTime": "integer",
      "bgpPeerIdentifier": "string",
      "bgpPeerIface": "null (sempre vazio na amostra)",
      "bgpPeerInTotalMessages": "integer",
      "bgpPeerInUpdateElapsedTime": "integer",
      "bgpPeerInUpdates": "integer",
      "bgpPeerLastErrorCode": "integer",
      "bgpPeerLastErrorSubCode": "integer",
      "bgpPeerLastErrorText": "null (sempre vazio na amostra)",
      "bgpPeerOutTotalMessages": "integer",
      "bgpPeerOutUpdates": "integer",
      "bgpPeerRemoteAddr": "string",
      "bgpPeerRemoteAs": "integer",
      "bgpPeerState": "string",
      "bgpPeer_id": "integer",
      "context_name": "string",
      "device_id": "integer",
      "vrf_id": "null (sempre vazio na amostra)"
    }
  ],
  "count": "integer",
  "status": "string"
}
```

### `list_cbgp`

`GET /api/v0/routing/bgp/cbgp` · status observado: 200.

```jsonc
{
  "bgp_counters": [
    {
      "AcceptedPrefixes": "integer",
      "AcceptedPrefixes_delta": "integer",
      "AcceptedPrefixes_prev": "integer",
      "AdvertisedPrefixes": "integer",
      "AdvertisedPrefixes_delta": "integer",
      "AdvertisedPrefixes_prev": "integer",
      "DeniedPrefixes": "integer",
      "DeniedPrefixes_delta": "integer",
      "DeniedPrefixes_prev": "integer",
      "PrefixAdminLimit": "integer",
      "PrefixClearThreshold": "integer",
      "PrefixThreshold": "integer",
      "SuppressedPrefixes": "integer",
      "SuppressedPrefixes_delta": "integer",
      "SuppressedPrefixes_prev": "integer",
      "WithdrawnPrefixes": "integer",
      "WithdrawnPrefixes_delta": "integer",
      "WithdrawnPrefixes_prev": "integer",
      "afi": "string",
      "bgpPeerIdentifier": "string",
      "context_name": "string",
      "device_id": "integer",
      "safi": "string"
    }
  ],
  "count": "integer",
  "status": "string"
}
```

### `list_ip_addresses`

`GET /api/v0/resources/ip/addresses/:address_family` · status observado: 200.

```jsonc
{
  "count": "integer",
  "ip_addresses": [
    {
      "context_name": "string",
      "ipv4_address": "string",
      "ipv4_address_id": "integer",
      "ipv4_network_id": "integer",
      "ipv4_prefixlen": "integer",
      "port_id": "integer"
    }
  ],
  "status": "string"
}
```

### `get_network_ip_addresses`

`GET /api/v0/resources/ip/networks/:id/ip` · status observado: 200.

```jsonc
{
  "addresses": [
    {
      "context_name": "string",
      "ipv4_address": "string (opcional)",
      "ipv4_address_id": "integer (opcional)",
      "ipv4_network_id": "integer (opcional)",
      "ipv4_prefixlen": "integer (opcional)",
      "ipv6_address": "string (opcional)",
      "ipv6_address_id": "integer (opcional)",
      "ipv6_compressed": "string (opcional)",
      "ipv6_network_id": "integer (opcional)",
      "ipv6_origin": "string (opcional)",
      "ipv6_prefixlen": "integer (opcional)",
      "port_id": "integer"
    }
  ],
  "count": "integer",
  "status": "string"
}
```

### `list_ip_networks`

`GET /api/v0/resources/ip/networks/:address_family` · status observado: 200.

```jsonc
{
  "count": "integer",
  "ip_networks": [
    {
      "context_name": "string",
      "ipv4_network": "string",
      "ipv4_network_id": "integer"
    }
  ],
  "status": "string"
}
```

### `list_ipsec`

`GET /api/v0/routing/ipsec/data/:hostname` · status observado: 200.

```jsonc
{
  "count": "integer",
  "ipsec": [],  // lista vazia na amostra
  "status": "string"
}
```

### `list_ospf`

`GET /api/v0/ospf` · status observado: 200.

```jsonc
{
  "count": "integer",
  "ospf_neighbours": [
    {
      "context_name": "string",
      "device_id": "integer",
      "id": "integer",
      "ospfNbmaNbrPermanence": "string",
      "ospfNbmaNbrStatus": "string",
      "ospfNbrAddressLessIndex": "integer",
      "ospfNbrEvents": "integer",
      "ospfNbrHelloSuppressed": "string",
      "ospfNbrIpAddr": "string",
      "ospfNbrLsRetransQLen": "integer",
      "ospfNbrOptions": "integer",
      "ospfNbrPriority": "integer",
      "ospfNbrRtrId": "string",
      "ospfNbrState": "string",
      "ospf_nbr_id": "string",
      "port_id": "integer | null"
    }
  ],
  "status": "string"
}
```

### `list_ospf_ports`

`GET /api/v0/ospf_ports` · status observado: 200.

```jsonc
{
  "count": "integer",
  "ospf_ports": [
    {
      "context_name": "string",
      "device_id": "integer",
      "id": "integer",
      "ospfAddressLessIf": "integer",
      "ospfIfAdminStat": "string",
      "ospfIfAreaId": "string",
      "ospfIfAuthKey": "string | null",
      "ospfIfAuthType": "string",
      "ospfIfBackupDesignatedRouter": "string",
      "ospfIfDemand": "string",
      "ospfIfDesignatedRouter": "string",
      "ospfIfEvents": "integer",
      "ospfIfHelloInterval": "integer",
      "ospfIfIpAddress": "string",
      "ospfIfMetricAddressLessIf": "integer | null",
      "ospfIfMetricIpAddress": "string | null",
      "ospfIfMetricStatus": "string | null",
      "ospfIfMetricTOS": "integer | null",
      "ospfIfMetricValue": "integer | null",
      "ospfIfMulticastForwarding": "string",
      "ospfIfPollInterval": "integer",
      "ospfIfRetransInterval": "integer",
      "ospfIfRtrDeadInterval": "integer",
      "ospfIfRtrPriority": "integer",
      "ospfIfState": "string",
      "ospfIfStatus": "string",
      "ospfIfTransitDelay": "integer",
      "ospfIfType": "string",
      "ospf_port_id": "string",
      "port_id": "integer"
    }
  ],
  "status": "string"
}
```

### `list_ospfv3`

`GET /api/v0/ospfv3` · status observado: 500.

Sem dado na amostra: 500 "Error retrieving ospfvN_nbrs".

Modelo de sucesso a confirmar quando houver dado na instância.

### `list_ospfv3_ports`

`GET /api/v0/ospfv3_ports` · status observado: 404.

Sem dado na amostra: 404 "OspfvN ports do not exist".

Modelo de sucesso a confirmar quando houver dado na instância.

### `list_vrf`

`GET /api/v0/routing/vrf` · status observado: 404.

Sem dado na amostra: 404 "VRFs do not exist".

Modelo de sucesso a confirmar quando houver dado na instância.

### `list_mpls_services`

`GET /api/v0/routing/mpls/services` · status observado: 404.

Sem dado na amostra: 404 "MPLS Services do not exist".

Modelo de sucesso a confirmar quando houver dado na instância.

### `list_mpls_saps`

`GET /api/v0/routing/mpls/saps` · status observado: 404.

Sem dado na amostra: 404 "SAPs do not exist".

Modelo de sucesso a confirmar quando houver dado na instância.

## Services

Documentação: [Services.md](Services.md).

### `list_services`

`GET /api/v0/services` · status observado: 200.

```jsonc
{
  "count": "integer",
  "services": [
    []  // lista vazia na amostra
  ],
  "status": "string"
}
```

### `get_service_for_host`

`GET /api/v0/services/:hostname` · status observado: 200.

```jsonc
{
  "count": "integer",
  "services": [
    []  // lista vazia na amostra
  ],
  "status": "string"
}
```

## Switching

Documentação: [Switching.md](Switching.md).

### `list_vlans`

`GET /api/v0/resources/vlans` · status observado: 200.

```jsonc
{
  "count": "integer",
  "status": "string",
  "vlans": [
    {
      "device_id": "integer",
      "vlan_domain": "integer",
      "vlan_id": "integer",
      "vlan_name": "string",
      "vlan_state": "integer",
      "vlan_type": "string | null",
      "vlan_vlan": "integer"
    }
  ]
}
```

### `get_vlans`

`GET /api/v0/devices/:hostname/vlans` · status observado: 200.

```jsonc
{
  "count": "integer",
  "status": "string",
  "vlans": [
    {
      "vlan_domain": "integer",
      "vlan_name": "string",
      "vlan_state": "integer",
      "vlan_type": "string | null",
      "vlan_vlan": "integer"
    }
  ]
}
```

### `list_links`

`GET /api/v0/resources/links` · status observado: 200.

```jsonc
{
  "count": "integer",
  "links": [
    {
      "active": "integer",
      "id": "integer",
      "local_device_id": "integer",
      "local_port_id": "integer",
      "protocol": "string",
      "remote_device_id": "integer",
      "remote_hostname": "string",
      "remote_platform": "null (sempre vazio na amostra)",
      "remote_port": "string",
      "remote_port_id": "integer | null",
      "remote_version": "string"
    }
  ],
  "status": "string"
}
```

### `get_links`

`GET /api/v0/devices/:hostname/links` · status observado: 200, 404.

```jsonc
{
  "count": "integer",
  "links": [
    {
      "active": "integer",
      "id": "integer",
      "local_device_id": "integer",
      "local_port_id": "integer",
      "protocol": "string",
      "remote_device_id": "integer",
      "remote_hostname": "string",
      "remote_platform": "null (sempre vazio na amostra)",
      "remote_port": "string",
      "remote_port_id": "null (sempre vazio na amostra)",
      "remote_version": "string"
    }
  ],
  "status": "string"
}
```

Sem dado na amostra: 404 "Links do not exist".

### `get_link`

`GET /api/v0/resources/links/:id` · status observado: 200.

```jsonc
{
  "count": "integer",
  "link": [
    {
      "active": "integer",
      "id": "integer",
      "local_device_id": "integer",
      "local_port_id": "integer",
      "protocol": "string",
      "remote_device_id": "integer",
      "remote_hostname": "string",
      "remote_platform": "null (sempre vazio na amostra)",
      "remote_port": "string",
      "remote_port_id": "integer",
      "remote_version": "string"
    }
  ],
  "status": "string"
}
```

### `list_fdb`

`GET /api/v0/resources/fdb/:mac` · status observado: 200.

```jsonc
{
  "ports_fdb": [
    {
      "created_at": "string",
      "device_id": "integer",
      "mac_address": "string",
      "port_id": "integer",
      "ports_fdb_id": "integer",
      "updated_at": "string",
      "vlan_id": "integer"
    }
  ],
  "status": "string"
}
```

### `list_fdb_detail`

`GET /api/v0/resources/fdb/:mac/detail` · status observado: 200.

```jsonc
{
  "count": "integer",
  "mac": "string",
  "mac_oui": "string",
  "ports_fdb": [
    {
      "hostname": "string",
      "ifAlias": "string | null",
      "ifDescr": "string | null",
      "ifName": "string | null",
      "last_seen": "string",
      "sysName": "string",
      "updated_at": "string"
    }
  ],
  "status": "string"
}
```

### `list_nac`

`GET /api/v0/resources/nac/:mac` · status observado: 404.

Sem dado na amostra: 404 "Nac entry does not exist".

Modelo de sucesso a confirmar quando houver dado na instância.

## System

Documentação: [System.md](System.md).

### `ping`

`GET /api/v0/ping` · status observado: 200.

```jsonc
{
  "message": "string"
}
```

### `system`

`GET /api/v0/system` · status observado: 200.

```jsonc
{
  "count": "integer",
  "status": "string",
  "system": [
    {
      "database_ver": "string",
      "db_schema": "string",
      "local_branch": "string",
      "local_date": "string",
      "local_sha": "string",
      "local_ver": "string",
      "netsnmp_ver": "string",
      "php_ver": "string",
      "python_ver": "string",
      "rrdtool_ver": "string"
    }
  ]
}
```

