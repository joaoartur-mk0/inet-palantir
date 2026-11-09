# Ambiente local

> Especificação: desenvolvimento.md, seção 3.6. Arquivos: `Dockerfile`, `deploy/docker/`.

Roda o sistema inteiro na máquina do desenvolvedor, sem tocar na rede nem nas ferramentas de produção. Funciona com Docker ou com Podman rootless (via `docker` apontando para o socket do Podman).

## Pré-requisitos

- Docker (ou Podman) com `docker compose`.
- `curl`.
- Portas livres em `127.0.0.1`: `8080` (Palantir) e `8000` (NetBox).

## Uso

```bash
make docker-up     # gera a imagem, cria credenciais locais, sobe tudo e espera o /readyz
make docker-seed   # cadastro base e devices de exemplo no NetBox local
make docker-test   # roteiro de ponta a ponta
make docker-down   # derruba e apaga os volumes
```

A primeira subida baixa as imagens e roda as migrações do NetBox; pode levar alguns minutos.

| Endereço | Serviço |
| --- | --- |
| http://127.0.0.1:8080/readyz | Palantir |
| http://127.0.0.1:8000 | NetBox local (usuário `admin`; senha em `deploy/docker/.local/netbox.env`) |

## Serviços

| Serviço | Imagem | Papel |
| --- | --- | --- |
| `palantir` | `inet-palantir:dev` | `palantir serve` com `env: local` |
| `palantir-migrate` | `inet-palantir:dev` | `palantir migrate`, roda antes do `palantir` e termina |
| `palantir-db` | `postgres:16-alpine` | Banco do Palantir; aceita conexão sem senha (só local) |
| `fakes` | `inet-palantir:dev` | `palantir fakeserver`: Netdisco (`:9000`) e LibreNMS (`:9001`) falsos |
| `netbox`, `netbox-worker` | `netboxcommunity/netbox:v4.7.4-5.1.1` | NetBox local, na mesma versão da produção |
| `netbox-db` | `postgres:18-alpine` | Banco do NetBox |
| `netbox-redis`, `netbox-redis-cache` | `valkey/valkey:9.1-alpine` | Fila e cache do NetBox |

Na 0.1 os fakes só respondem na URL base (o suficiente para o `/readyz`). As respostas da API do Netdisco e do LibreNMS, montadas a partir de `testdata/`, e o RouterOS falso entram com os clientes de cada ferramenta.

## Configuração e credenciais

- `deploy/docker/palantir/config.yaml`: configuração do Palantir local (versionada, sem segredos).
- `deploy/docker/.local/` (fora do Git, criado por `deploy/docker/init-local.sh` na primeira subida):
  - `netbox.env`, `netbox-db.env`, `netbox-redis.env`, `netbox-redis-cache.env`: senhas e chaves aleatórias do NetBox local.
  - `secrets.yaml`: cópia de `deploy/secrets.example.yaml` (valores fictícios), com permissão 0600.
- Os contêineres do Palantir rodam como root **só no ambiente local**, para ler o `secrets.yaml` 0600 montado do host. A imagem roda como usuário `palantir` por padrão.
- Para gerar credenciais novas: `make docker-down` e depois apague `deploy/docker/.local/`.

## Seed

`make docker-seed` roda `deploy/docker/seed/seed.py` dentro do NetBox (`manage.py nbshell`). É idempotente e cria:

- Usuário de serviço `palantir` (R6).
- Tags `monitorar` e `importado-v1`.
- Custom fields de device `palantir_collect` (`off`, `api`, `ssh`; padrão `off`), `credential_profile`, `librenms_id`, `netdisco_ip` e `last_seen`; custom field de cabo `link_source`.
- Site `POP-CENTRO`; fabricantes MikroTik, Huawei e ZTE; roles RB, SW, OLT e PTP; as cinco platforms.
- Devices `RB-CENTRO-01`, `SW-CENTRO-01` e `OLT-CENTRO-01`, ativos, com tag `monitorar`, interface de gerência e IP primário em `192.0.2.0/24`.

É um seed mínimo; o cadastro base completo da concepção (seção 9.1) entra quando a concepção estiver em `docs/concepcao.md`.

## Roteiro de testes (`make docker-test`)

| Verificação | Esperado |
| --- | --- |
| `/healthz` | 200 |
| `/readyz` | `database`, `netbox`, `netdisco` e `librenms` com `ok: true` |
| `palantir migrate` de novo | nada aplicado (`atualizado: true`) |
| `palantir --version` no contêiner | versão de `VERSION` |
| Seed | três devices com `monitorar` e IP primário; seis custom fields |

## Podman rootless

- O `make test` define `TESTCONTAINERS_RYUK_CONTAINER_PRIVILEGED=true` para os testes de banco (testcontainers).
- Os volumes usam o sufixo `:z` para funcionar com SELinux.
