# Netdisco: respostas observadas

> Coletado em 2026-11-09 na instância de produção (Netdisco 2.117000), só com GET, uma requisição por vez, numa amostra de 3 devices: um MikroTik RB3011 (RouterOS), um Huawei S6720 (VRP) e uma OLT ZTE. **Só nomes e tipos de campos**; nenhum valor real está neste arquivo. As respostas brutas ficam fora do Git, em `deploy/docker/.local/netdisco-raw/`.

Tipos: sem anotação = texto; `int`, `bool`, `float`, `null` (vazio na amostra), `object`/listas aninhadas quando indicado.

## Resumo

- 130 chamadas em 72 rotas GET; só `/logout` não foi chamada (invalidaria a chave).
- Nenhuma rota passou de 3 s.
- **404 `{"error": "Bad Device or Port"}`** é a resposta das rotas de "entrada relacionada" de uma porta (`neighbor`, `agg_master`, `last_node`, `power`, `wireless`) quando a porta não tem essa entrada, mesmo com device e porta válidos. O cliente trata 404 nessas rotas como "sem dado", não como erro.
- `.../port/{port}/neighbor` deu 404 também numa porta com vizinho LLDP: a rota só responde quando o vizinho é um device descoberto pelo próprio Netdisco. O vizinho de cada porta vem nos campos `remote_ip`, `remote_id`, `remote_port` e `remote_type` de `.../ports`, e a topologia entre devices conhecidos vem de `.../neighbors`.
- A lista de portas traz `manual_topo`: o Netdisco marca portas com topologia manual. Relevante para a decisão sobre enlaces manuais (M3.4), ver [README.md](README.md).

## Rotas

| Tag | Rota | Status | Resposta | Campos |
| --- | --- | --- | --- | --- |
| General | `/api/v1/statistics` | 200 | objeto | `day`, `device_count` (int), `device_ip_count` (int), `device_link_count` (int), `device_port_count` (int), `device_port_up_count` (int), `ip_active_count` (int), `ip_table_count` (int), `netdisco_ver`, `node_active_count` (int), `node_table_count` (int), `perl_ver`, `pg_ver`, `phone_count` (int), `python_ver`, `schema_ver`, `snmpinfo_ver`, `wap_count` (int) |
| General | `/logout` | pulada | - | invalidaria a chave de API |
| Objects | `/api/v1/object/device/{ip}` | 200 | objeto | `chassis_id`, `contact`, `creation`, `custom_fields`, `description`, `dns` (null), `fan` (null), `ip`, `is_pseudo` (int), `last_arpnip`, `last_discover`, `last_macsuck`, `layers`, `location`, `log` (null), `mac`, `model`, `name`, `os`, `os_ver`, `pae_is_enabled` (int), `poe` (null), `ps1_status` (null), `ps1_type` (null), `ps2_status` (null), `ps2_type` (null), `serial`, `slots` (null), `snmp_class`, `snmp_engineid`, `snmp_ver` (int), `tags`, `uptime` (int), `vendor`, `vtp_domain` (null), `vtp_mode` (null) |
| Objects | `/api/v1/object/device/{ip}/device_ips` | 200 | lista (1–18 itens) | `alias`, `first_seen`, `dns` (null), `creation`, `ip`, `subnet`, `port` |
| Objects | `/api/v1/object/device/{ip}/modules` | 200 | lista (3–82 itens) | `hw_ver`, `model`, `serial`, `sw_ver`, `creation`, `ip`, `type`, `description`, `index` (int), `parent` (int), `class`, `name`, `fw_ver`, `last_discover`, `fru` (int), `pos` (int) |
| Objects | `/api/v1/object/device/{ip}/neighbors` | 200 | objeto | `centernode`, `data`, `newnodes` (int), `numsizes` (int) |
| Objects | `/api/v1/object/device/{ip}/nodes` | 200 | lista (0–186 itens) | `vlan`, `time_first`, `time_last`, `mac`, `switch`, `port`, `time_recent`, `active` (int) |
| Objects | `/api/v1/object/device/{ip}/port/{port}` | 200 | objeto | `creation`, `custom_fields`, `descr`, `duplex` (null), `duplex_admin` (null), `first_seen`, `has_subinterfaces` (int), `ip`, `is_master` (int), `is_uplink` (int), `lastchange` (int), `mac`, `manual_topo` (int), `mtu` (int), `name`, `port`, `pvid` (int), `remote_id`, `remote_ip`, `remote_port`, `remote_type`, `slave_of` (null), `speed`, `speed_admin` (null), `stp`, `tags`, `type`, `up`, `up_admin`, `vlan` |
| Objects | `/api/v1/object/device/{ip}/port/{port}/active_nodes` | 200 | lista (0–1 itens) | `vlan`, `time_first`, `mac`, `time_last`, `active` (int), `switch`, `port`, `time_recent` |
| Objects | `/api/v1/object/device/{ip}/port/{port}/active_nodes_with_age` | 200 | lista (0–1 itens) | `active` (int), `port`, `switch`, `time_last_age`, `time_recent`, `vlan`, `time_last`, `mac`, `time_first` |
| Objects | `/api/v1/object/device/{ip}/port/{port}/agg_master` | 200/404 | objeto | `creation`, `custom_fields`, `descr`, `duplex` (null), `duplex_admin` (null), `first_seen`, `has_subinterfaces` (int), `ip`, `is_master` (int), `is_uplink` (null), `lastchange` (int), `mac`, `manual_topo` (int), `mtu` (int), `name`, `port`, `pvid` (int), `remote_id` (null), `remote_ip` (null), `remote_port` (null), `remote_type` (null), `slave_of` (null), `speed`, `speed_admin` (null), `stp` (null), `tags`, `type`, `up`, `up_admin`, `vlan` |
| Objects | `/api/v1/object/device/{ip}/port/{port}/last_node` | 200/404 | objeto | `active` (int), `mac`, `oui`, `port`, `switch`, `time_first`, `time_last`, `time_recent`, `vlan` |
| Objects | `/api/v1/object/device/{ip}/port/{port}/logs` | 200 | lista (0 itens) |  |
| Objects | `/api/v1/object/device/{ip}/port/{port}/neighbor` | 404 | - | sem dado na amostra |
| Objects | `/api/v1/object/device/{ip}/port/{port}/nodes` | 200 | lista (0–1 itens) | `active` (int), `time_recent`, `switch`, `port`, `time_first`, `mac`, `time_last`, `vlan` |
| Objects | `/api/v1/object/device/{ip}/port/{port}/nodes_with_age` | 200 | lista (0–1 itens) | `active` (int), `time_recent`, `port`, `time_last_age`, `switch`, `mac`, `time_last`, `time_first`, `vlan` |
| Objects | `/api/v1/object/device/{ip}/port/{port}/port_vlans` | 200 | lista (0–1 itens) | `vlan` (int), `vlantype` (null), `native` (int), `egress_tag` (int), `last_discover`, `port`, `creation`, `ip` |
| Objects | `/api/v1/object/device/{ip}/port/{port}/power` | 404 | - | sem dado na amostra |
| Objects | `/api/v1/object/device/{ip}/port/{port}/properties` | 200 | objeto | `error_disable_cause` (null), `faststart` (int), `ifindex` (int), `ip`, `pae_authconfig_port_control` (null), `pae_authconfig_port_status` (null), `pae_authconfig_state` (null), `pae_authsess_mab` (null), `pae_authsess_user` (null), `pae_is_authenticator` (null), `pae_is_supplicant` (null), `pae_last_eapol_frame_source` (null), `port`, `raw_speed` (int), `remote_dns` (null), `remote_is_discoverable` (int), `remote_is_phone` (int), `remote_is_wap` (int), `remote_model` (null), `remote_os_ver` (null), `remote_serial` (null), `remote_vendor` (null) |
| Objects | `/api/v1/object/device/{ip}/port/{port}/ssid` | 200 | lista (0 itens) |  |
| Objects | `/api/v1/object/device/{ip}/port/{port}/vlans` | 200 | lista (0–1 itens) | `last_discover`, `vlan` (int), `description`, `ip`, `creation` |
| Objects | `/api/v1/object/device/{ip}/port/{port}/wireless` | 404 | - | sem dado na amostra |
| Objects | `/api/v1/object/device/{ip}/port_vlans` | 200 | lista (0–204 itens) | `egress_tag` (int), `native` (int), `vlantype` (null), `vlan` (int), `ip`, `creation`, `port`, `last_discover` |
| Objects | `/api/v1/object/device/{ip}/ports` | 200 | lista (23–128 itens) | `remote_id`, `custom_fields`, `mac`, `duplex` (null), `up_admin`, `ip`, `mtu` (int), `stp`, `is_master` (int), `manual_topo` (int), `remote_port`, `descr`, `remote_ip`, `type`, `speed`, `is_uplink` (int), `tags`, `pvid` (int), `name`, `first_seen`, `remote_type`, `speed_admin` (null), `up`, `vlan`, `creation`, `port`, `slave_of` (null), `has_subinterfaces` (int), `duplex_admin` (null), `lastchange` (int) |
| Objects | `/api/v1/object/device/{ip}/power_modules` | 200 | lista (0 itens) |  |
| Objects | `/api/v1/object/device/{ip}/powered_ports` | 200 | lista (0–1 itens) | `class` (null), `port`, `admin`, `status`, `ip`, `power` (int), `module` (int) |
| Objects | `/api/v1/object/device/{ip}/ssids` | 200 | lista (0 itens) |  |
| Objects | `/api/v1/object/device/{ip}/vlans` | 200 | lista (1–145 itens) | `vlan` (int), `last_discover`, `description`, `creation`, `ip` |
| Objects | `/api/v1/object/device/{ip}/wireless_ports` | 200 | lista (0 itens) |  |
| Objects | `/api/v1/object/vlan/{vlan}/nodes` | 200/pulada | lista (0 itens) |  |
| Queue | `/api/v1/queue/backends` | 200 | lista (1 itens) | `str` |
| Queue | `/api/v1/queue/jobs` | 200 | lista (5 itens) | `duration`, `action`, `started`, `finished_stamp`, `entered`, `subaction` (null), `job` (int), `device_key` (null), `debug` (null), `started_stamp`, `userip` (null), `entered_stamp`, `device`, `backend`, `port` (null), `status`, `username` (null), `finished`, `log` |
| Queue | `/api/v1/queue/status` | 200 | objeto | `done` (int), `failed` (int), `queued` (int), `running` (int), `since` |
| Reports | `/api/v1/report/device/deviceaddrnodns` | 200 | lista (38 itens) | `ip`, `contact`, `dns` (null), `alias`, `location`, `name` |
| Reports | `/api/v1/report/device/devicebylocation` | 200 | lista (6 itens) | `dns` (null), `location`, `name`, `ip`, `model`, `vendor` |
| Reports | `/api/v1/report/device/devicednsmismatch` | 200 | lista (6 itens) | `contact`, `ip`, `name`, `location`, `dns` (null) |
| Reports | `/api/v1/report/device/deviceinventory` | 200 | lista (8 itens) | `device_details`, `ip`, `version`, `serial`, `vendor`, `model`, `os`, `location`, `device_name` |
| Reports | `/api/v1/report/device/devicemultipleaddresses` | 200 | lista (4 itens) | `count` (int), `ip`, `contact`, `devname`, `location` |
| Reports | `/api/v1/report/device/devicepoestatus` | 200 | lista (0 itens) |  |
| Reports | `/api/v1/report/device/devicesharedaddresses` | 200 | lista (0 itens) |  |
| Reports | `/api/v1/report/device/devicesmissingmodeloros` | 200 | lista (5 itens) | `ip`, `device_details`, `version`, `snmp_class`, `serial`, `vendor`, `os` (null), `model`, `location`, `device_name` |
| Reports | `/api/v1/report/device/portutilization` | 200 | lista (6 itens) | `ip`, `ports_in_use` (int), `port_count` (int), `dns` (null), `ports_shutdown` (int), `ports_free` (int) |
| Reports | `/api/v1/report/device/recentlyaddeddevices` | 200 | lista (6 itens) | `serial`, `os_ver`, `ip`, `creation`, `location`, `os`, `contact`, `model`, `devname`, `vendor` |
| Reports | `/api/v1/report/ip/duplicateprivatenetworks` | 200 | lista (6 itens) | `count` (int), `seen`, `subnet` |
| Reports | `/api/v1/report/ip/ipinventory` | 200 | lista (2 itens) | `dns` (null), `active` (int), `node` (int), `ip`, `time_last`, `nbname` (null), `mac`, `time_first`, `vendor`, `age` |
| Reports | `/api/v1/report/ip/subnets` | 200 | lista (3 itens) | `active` (int), `subnet_size` (int), `subnet`, `percent` (int) |
| Reports | `/api/v1/report/node/nodemultiips` | 200 | lista (1 itens) | `name`, `ip_count` (int), `dns` (null), `port`, `switch`, `mac`, `vendor` |
| Reports | `/api/v1/report/node/nodesdiscovered` | 200 | lista (10 itens) | `remote_ip`, `remote_type`, `remote_id`, `remote_port`, `dns` (null), `name`, `ip`, `port` |
| Reports | `/api/v1/report/port/duplexmismatch` | 200 | lista (0 itens) |  |
| Reports | `/api/v1/report/port/halfduplex` | 200 | lista (0 itens) |  |
| Reports | `/api/v1/report/port/portadmindown` | 200 | lista (19 itens) | `name`, `up_admin`, `dns` (null), `description`, `port`, `ip` |
| Reports | `/api/v1/report/port/portblocking` | 200 | lista (0 itens) |  |
| Reports | `/api/v1/report/port/portmultinodes` | 200 | lista (3 itens) | `port`, `ip`, `name`, `dns` (null), `description`, `mac_count` (int) |
| Reports | `/api/v1/report/port/portserrordisabled` | 200 | lista (0 itens) |  |
| Reports | `/api/v1/report/port/portssid` | 200 | lista (0 itens) |  |
| Reports | `/api/v1/report/port/portswithmostvlans` | 200 | lista (14 itens) | `port`, `vlans` (int), `ip` |
| Reports | `/api/v1/report/port/portvlanmismatch` | 200 | lista (0 itens) |  |
| Reports | `/api/v1/report/vlan/devicevlancount` | 200 | lista (4 itens) | `vlans` (int), `ip` |
| Reports | `/api/v1/report/vlan/vlaninventory` | 200 | lista (123 itens) | `pcount` (int), `description`, `dcount` (int), `vlan` (int) |
| Reports | `/api/v1/report/vlan/vlanmultiplenames` | 200 | lista (1 itens) | `pcount` (int), `vlan` (int), `dcount` (int), `description` |
| Reports | `/api/v1/report/vlan/vlansneverconfigured` | 200 | lista (2 itens) | `vlans`, `ip` |
| Reports | `/api/v1/report/vlan/vlansonlyuplinks` | 200 | lista (1 itens) | `vlans`, `ip` |
| Reports | `/api/v1/report/vlan/vlansunused` | 200 | lista (1 itens) | `ip`, `vlans` |
| Reports | `/api/v1/report/wireless/apchanneldist` | 200 | lista (0 itens) |  |
| Reports | `/api/v1/report/wireless/apclients` | 200 | lista (0 itens) |  |
| Reports | `/api/v1/report/wireless/apradiochannelpower` | 200 | lista (0 itens) |  |
| Reports | `/api/v1/report/wireless/ssidinventory` | 200 | lista (0 itens) |  |
| Search | `/api/v1/search/device` | 200 | lista (6 itens) | `vendor`, `last_discover_stamp`, `chassis_id` (null), `last_arpnip_stamp`, `module_serials`, `last_macsuck_stamp`, `since_last_macsuck`, `uptime_age`, `since_last_arpnip`, `os`, `model`, `since_last_discover`, `ip`, `first_seen_stamp`, `serial` (null), `since_first_seen` |
| Search | `/api/v1/search/node` | 200 | lista (0 itens) |  |
| Search | `/api/v1/search/port` | 200 | lista (0 itens) |  |
| Search | `/api/v1/search/vlan` | 200 | lista (4 itens) | `dns` (null), `ip`, `model`, `pcount` (int), `vlans`, `os`, `vendor` |
| User | `/api/v1/users` | 200 | lista (1 itens) | `token_permanent` (bool), `token_auth_only` (bool), `note` (null), `ldap` (bool), `last_on`, `admin` (bool), `token_hint`, `tacacs` (bool), `fullname` (null), `token_acl`, `radius` (bool), `username`, `port_control` (bool) |
