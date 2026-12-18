# Fixtures

Respostas reais das APIs e saídas de equipamentos, **anonimizadas**, usadas pelos testes. Nenhum arquivo aqui contém IP, MAC, nome de equipamento, serial, descrição livre ou credencial reais (CLAUDE.md, seção 3; R10).

## `netdisco/` e `librenms/`

Gerados por `make fixtures` (`tools/anonymize`) a partir das respostas brutas coletadas só com GET nas instâncias de produção (Netdisco 2.117000 e LibreNMS 26.10.2, em 2026-11-09 e 2026-11-10). As respostas brutas ficam fora do Git, em `deploy/docker/.local/netdisco-raw/` e `librenms-raw/`. Os modelos de cada resposta estão em `docs/apis/*/respostas.md`.

| Pasta | Equipamento da amostra | Rotas |
| --- | --- | --- |
| `netdisco/` | — | `devices.json` (`search/device`), `statistics.json` |
| `netdisco/rb-mikrotik/` | MikroTik RB3011 (RouterOS 7) | `device`, `ports`, `port_vlans`, `vlans`, `device_ips`, `modules` |
| `netdisco/sw-huawei/` | Huawei S6720 (VRP) | idem |
| `netdisco/olt-zte/` | OLT ZTE | idem |
| `librenms/` | — | `devices.json` (`list_devices`), `links.json` (`list_links`), `ping.json` |
| `librenms/olt-zte/` | OLT ZTE (`zxa10`) | `device`, `ports` (`columns` completas, `with=vlans`), `vlans`, `links`, `inventory`, `ip`, `port_stack`, `transceivers` |
| `librenms/sw-datacom/` | Datacom DM4370 (`datacom-dmos`) | idem |
| `librenms/sw-huawei/` | Huawei (VRP) | idem |

No Netdisco, as portas da OLT ZTE são identificadas pelo `ifIndex` (`port` numérico), não pelo nome.

Respostas de erro foram mantidas como vieram (ex.: `404 {"status": "error", ...}` em `links.json` de device sem enlace), porque o cliente precisa tratá-las.

### Como a anonimização funciona

A mesma instância do anonimizador processa todos os arquivos, então o mesmo valor real vira sempre o mesmo valor fictício, nas duas fontes:

| Dado | Vira |
| --- | --- |
| IPv4 | Mesma posição numa /24 fictícia: `192.0.2.0/24`, `198.51.100.0/24`, `203.0.113.0/24` e depois `198.18.0.0/15`. IPs da mesma /24 real continuam na mesma /24 |
| IPv6 | `2001:db8::/32` |
| MAC | `02:00:00:xx:xx:xx`, na mesma notação do original |
| Nome de device e DNS | `DEV-NN` (domínio vira `exemplo.net`); comparado sem caixa e sem domínio, como no Palantir |
| Serial | `SN` + 8 dígitos |
| Descrição, localização, contato, descrição LLDP do vizinho | `texto-N`; descrição igual a um nome de interface é mantida |
| Nome de VLAN | `vlan-N`; `default` e `VLAN 10` são mantidos |
| Comunidade SNMP, credenciais SNMPv3, `snmpEngineID` | `[REDIGIDO]` |
| Latitude e longitude | `null` |
| Nome de interface fora do padrão do fabricante (tipo + numeração, ex.: `GigabitEthernet0/0/1`, `gpon_1/2/1`, `ether1`) | `if-N`; nomes livres podem trazer nome de cliente ou de local |
| Nomes de interface no padrão, textos de fabricante, versões | Mantidos, com nomes e seriais trocados também dentro deles |

Nada é gravado se um valor real sobreviver. Os valores nunca são impressos; com `-leaks`, a lista vai para um arquivo em `deploy/docker/.local/`. Termos que nunca podem aparecer (ex.: o nome da empresa) ficam em `deploy/docker/.local/anonymize-deny.txt`, um por linha.

Os testes de `tools/anonymize` conferem os fixtures versionados a cada `make test`: IPs só nas faixas fictícias, MACs só com prefixo `02:00:00`, credenciais redigidas, seriais fictícios e sem coordenadas.

### Regenerar

```bash
make fixtures       # depois revise o git diff de testdata/
```

Para incluir um equipamento ou rota, colete a resposta bruta (só GET) em `deploy/docker/.local/*-raw/` e acrescente a entrada no manifesto de `tools/anonymize/main.go`, com as regras de cada campo.

## `netdisco-deployment/`

Arquivos `deployment.yml` do Netdisco escritos à mão para os testes do bloco do Palantir no `device_auth` (M4.18, ADR 0011): sem `device_auth`, com entradas manuais, com o bloco, lista sem recuo e os casos recusados (marcador sem par ou repetido, `device_auth` em linha, YAML inválido). As communities são fictícias. Os `*.golden.yml` são o resultado esperado; atualize com `go test ./internal/netdiscoauth -update` e revise o diff. Fica fora de `netdisco/` para o `make fixtures` não os tocar.
