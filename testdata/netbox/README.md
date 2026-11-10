# Fixtures do NetBox

Respostas do NetBox **local** (`make docker-up` + `make docker-seed`, NetBox 4.7.4), capturadas com o token do usuário `palantir`. Os dados são os do seed (`deploy/docker/seed/seed.py`): fictícios, com IPs em `192.0.2.0/24`; não vêm da produção.

| Arquivo | Rota |
| --- | --- |
| `status.json` | `GET /api/status/` (hostname trocado por `netbox-local`) |
| `devices.json` | `GET /api/dcim/devices/?limit=1000&offset=0` |
| `interfaces.json` | `GET /api/dcim/interfaces/?limit=1000&offset=0` |
| `cables.json` | `GET /api/dcim/cables/?limit=1000&offset=0` |
| `ip-addresses.json` | `GET /api/ipam/ip-addresses/?limit=1000&offset=0` |
| `vlans.json` | `GET /api/ipam/vlans/?limit=1000&offset=0` |
| `intended.golden.json` | Saída de `IntendedStore.Snapshot` (`go test ./internal/sources/netbox -update`) |

Para recapturar depois de mudar o seed: suba o ambiente local, rode `make docker-seed` e repita os GET acima com o token de `deploy/docker/.local/secrets.yaml`, sem imprimir o token.
