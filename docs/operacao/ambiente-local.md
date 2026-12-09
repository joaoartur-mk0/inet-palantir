# Ambiente local

> Especificação: desenvolvimento.md, seção 3.6. Arquivos: `Dockerfile`, `deploy/docker/`.

Roda o sistema inteiro na máquina do desenvolvedor, sem tocar na rede nem nas ferramentas de produção. Funciona com Docker ou com Podman rootless (via `docker` apontando para o socket do Podman).

## Pré-requisitos

- Docker (ou Podman) com `docker compose`.
- `curl`.
- Portas livres em `127.0.0.1`: `8080` (Palantir) e `8000` (NetBox).

## Uso

```bash
make docker-up     # gera a imagem, cria credenciais locais, sobe tudo, espera o /readyz,
                   # cria o cadastro base e o token do usuário palantir no NetBox local
make docker-seed   # site e devices de exemplo (os dos fixtures), para testar com os fakes
make docker-test   # roteiro de ponta a ponta
make docker-down   # derruba e apaga os volumes (só para recomeçar do zero)
```

### Operação do dia a dia, sem reset

```bash
make docker-palantir ARGS="check"            # NetBox, Netdisco e LibreNMS respondem com as credenciais atuais?
make docker-palantir ARGS="secret list"      # quais segredos estão definidos (nunca o valor)
make docker-secret KEY=netdisco_token        # troca um segredo (pede sem eco) e reinicia o Palantir
make docker-palantir ARGS="import"           # device novo nas fontes: simula
make docker-palantir ARGS="import --apply"   # e grava no NetBox local
```

Com `docker-up-lab`, passe também `PALANTIR_CONFIG=./.local/config.lab.yaml` ao `make docker-secret`, para validar o valor novo contra a configuração em uso.

### Perfil de laboratório (`make docker-up-lab`)

Igual ao `docker-up`, mas o Palantir lê o Netdisco e o LibreNMS reais em vez dos fakes (exceção registrada no `CLAUDE.md`, seção 3: só leitura, com tokens somente leitura).

1. Copie `deploy/docker/palantir/config.lab.example.yaml` para `deploy/docker/.local/config.lab.yaml` e troque as URLs.
2. `make docker-up-lab`.
3. Ponha as credenciais de leitura com `make docker-secret KEY=librenms_token PALANTIR_CONFIG=./.local/config.lab.yaml` (idem para `netdisco_token`) e confira com `make docker-palantir ARGS="check"`. Para o Netdisco, prefira login com um usuário de leitura: a chave temporária do Netdisco expira, e com login o Palantir pede outra sozinho. Grave os dois valores juntos com `make docker-secret KEY="netdisco_username netdisco_password" PALANTIR_CONFIG=./.local/config.lab.yaml`, troque `netdisco.auth` para `login` no `config.lab.yaml` e rode `make docker-up-lab` de novo (ou reinicie o Palantir). Para voltar aos fakes, `make docker-up`; o Compose recria os contêineres do Palantir com a configuração versionada.

O arquivo versionado `deploy/docker/palantir/config.yaml` sempre aponta para os fakes; nunca o edite para apontar para outra instância. A troca é feita pela variável `PALANTIR_CONFIG` do Compose.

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

O portal fica em `http://127.0.0.1:8080/`. Sem o Caddy, o usuário vai no cabeçalho `X-Forwarded-User` (a configuração local trata as redes privadas, onde ficam o gateway e os contêineres do compose, como proxy confiável: qualquer contêiner do ambiente pode se passar por um usuário, o que só é aceitável na máquina do desenvolvedor; a produção confia só no Caddy local): `noc-chefe` é approver, qualquer outro nome é viewer. Uma extensão do navegador que acrescente o cabeçalho serve para navegar. A troca de credenciais pelo portal não grava no ambiente local, onde o `secrets.yaml` é montado só para leitura: use `make docker-secret`.

Os fakes servem os fixtures anonimizados de `testdata/netdisco` e `testdata/librenms` nas rotas reais das APIs (três devices de cada fonte; [testdata/README.md](../../testdata/README.md)), exigem o cabeçalho `Authorization` e só aceitam GET. O RouterOS falso entra com o coletor direto (0.6).

## Configuração e credenciais

- `deploy/docker/palantir/config.yaml`: configuração do Palantir local (versionada, sem segredos).
- `deploy/docker/.local/` (fora do Git, criado por `deploy/docker/init-local.sh` na primeira subida):
  - `netbox.env`, `netbox-db.env`, `netbox-redis.env`, `netbox-redis-cache.env`: senhas e chaves aleatórias do NetBox local.
  - `secrets.yaml`: cópia de `deploy/secrets.example.yaml` (valores fictícios), com permissão 0600. O `netbox_token` é trocado pelo token v2 do usuário `palantir` no `make docker-up` (alvo `docker-base`); os outros valores, com `make docker-secret`.
  - `config.lab.yaml`: configuração do perfil de laboratório (opcional).
- Os contêineres do Palantir rodam como root **só no ambiente local**, para ler o `secrets.yaml` 0600 montado do host. A imagem roda como usuário `palantir` por padrão.
- Para gerar credenciais novas do NetBox local: `make docker-down` e depois apague `deploy/docker/.local/` (guarde antes os tokens do perfil de laboratório). Para trocar um token das ferramentas, basta `make docker-secret`.

## Seed

`make docker-base` (que o `docker-up` já roda) faz, na ordem, o que em produção é manual e depois o que é do `palantir netbox-init`. Tudo idempotente:

1. `deploy/docker/seed/base.py` (no `manage.py nbshell`): o usuário de serviço `palantir` (R6), com a permissão `palantir-leitura` (`view` em devices, interfaces, cabos, IPs, VLANs, prefixos, cadastro base, custom fields, tags e journal), a `palantir-importacao` (`add` e `change` nos objetos que a importação grava, nunca exclusão, R4) e a `palantir-journal` (`add` em journal entry, para o `post_provision_check`).
2. `deploy/docker/netbox-token.sh`: o token v2 do `palantir` (abaixo).
3. `deploy/docker/netbox-init.sh`: cria um token de administrador de uso único (`seed/admin_token.py`), roda `palantir netbox-init --apply` no contêiner do Palantir com ele pelo ambiente e o apaga no fim, mesmo se o comando falhar. É o mesmo comando da produção, então o ambiente local não tem cópia do cadastro base ([cli.md](../tecnico/cli.md#netbox-init)).
4. `deploy/docker/netbox-webhook.sh`: o webhook `palantir` (para `http://palantir:8080/api/v1/webhooks/netbox`, com o `netbox_webhook_secret` do `secrets.yaml` local, passado pelo ambiente) e a event rule `palantir-device` (device e IP address criados, alterados e excluídos), por `seed/webhook.py`. Em produção, os dois são criados à mão ([deploy-lxc.md](deploy-lxc.md#webhook-no-netbox-manual)). O `config.yaml` local aceita o webhook das redes privadas do compose (`netbox.webhook_sources`).

Com isso o NetBox está pronto para o `palantir import` trazer a rede das fontes (perfil de laboratório). `make docker-seed` roda `deploy/docker/seed/seed.py` (depois do `docker-up`), com site e devices de exemplo, os mesmos dos fixtures dos fakes.

Exemplos (`seed.py`):

- Site `POP-CENTRO` e um device type de exemplo por fabricante.
- Devices `RB-CENTRO-01`, `SW-CENTRO-01`, `OLT-CENTRO-01` e `SW-CENTRO-02` (Datacom), ativos, com tag `monitorar`, interface de gerência e IP primário em `192.0.2.0/24`.
- VLANs 100 (`gerencia`) e 200 (`clientes`); cabo `link_source: lldp` entre `SW-CENTRO-01 GigabitEthernet0/0/1` (tagged, nativa 100, tagged 200) e `RB-CENTRO-01 sfp-sfpplus1`.

O `deploy/docker/netbox-token.sh` (também disponível como `make docker-token`) cria um token v2 do `palantir`, grava em `.local/secrets.yaml` sem exibir o valor e reinicia o Palantir. É idempotente: se o token atual autentica em `/api/status/`, não faz nada.

É um seed mínimo; o cadastro base completo da concepção (seção 9.1) entra quando a concepção estiver em `docs/concepcao.md`.

## Roteiro de testes (`make docker-test`)

| Verificação | Esperado |
| --- | --- |
| `/healthz` | 200 |
| `/readyz` | `database`, `netbox`, `netdisco` e `librenms` com `ok: true` (Netdisco e LibreNMS com leitura autenticada) |
| `palantir migrate` de novo | nada aplicado (`atualizado: true`) |
| `palantir --version` no contêiner | versão de `VERSION` |
| Seed | quatro devices com `monitorar` e IP primário; sete custom fields; tags `monitorar`, `importado-v1` e `porta-inativa` |
| `palantir collect` duas vezes | mesma saída, sem falhas por device (fakes) |
| `palantir collect --source netbox` | pelo menos os quatro devices do seed |
| `palantir import` (dry-run) | resumo com "Dry-run: nada foi gravado"; o NetBox continua com o mesmo número de devices (R2) |
| `palantir import --apply` | "Não gravadas: 0"; o número de devices não cai (R4) |
| `palantir import --apply` de novo | "nada a mudar" (R3) |
| Webhooks do usuário `palantir` | todos com `ignored` em `webhook_events` (R6) |
| Device de teste `SW-PROV-01` (`seed/provision_device.py`, pelo ORM, sem evento) e um PATCH pela API com token de administrador de uso único | o webhook chega e é registrado; em até 90 s o `provision_device` conclui |
| `provisioning_log` do device de teste | com `modes.provision: dry-run` (padrão): `ensure` e `discover` com `skipped`, nada gravado (R2). Com `apply` contra os fakes: `ok` e o `librenms_id` do fake no device |
| Mapa físico (`/mapa`, `/api/v1/map?site=POP-CENTRO`) | página, Cytoscape.js, `mapa.js`, `tema.js`, `palantir.css` e a fonte Poppins servidos; o cabo RB-CENTRO-01 ↔ SW-CENTRO-01 do seed aparece como `sem-enlace` (nenhum fake vê esse enlace) |
| `palantir summary --send` | resumo com pendências e ciclos; com `telegram.mode: log`, só no log; sem segredo (R10) |
| Portal sem `X-Forwarded-User` | 401 |
| Portal como `noc` (viewer) | página inicial com "noc (viewer)"; `/gerencia` e `POST /api/v1/run/reconcile` com 403 |
| Decisões sobre a primeira pendência aberta | exceção por `noc-chefe` (e 409 se repetida), reabertura, aprovar e tentar de novo recusados (409) para o tipo dela, viewer recusado (403), formulário de aprovação com os sites do NetBox local. A aprovação que cria device fica nos testes: o cenário dos fakes não tem device sem site |
| Portal como `noc-chefe` (approver) | gerência com as chaves do `secrets.yaml`, sem valores; reconcile enfileirado (ou já na fila); `/api/v1/status` com o job `reconcile` |

`modes.provision: apply` com `env: local` só é aceito com `netdisco.url` e `librenms.url` nos fakes (`http://fakes:...`): o `config.Validate` recusa provisionar de fato a partir do desenvolvimento em qualquer outra instância (decisão de 2026-11-09: o ambiente local só lê o Netdisco e o LibreNMS reais). O perfil de laboratório (`docker-up-lab`), que lê o Netdisco e o LibreNMS reais, fica sempre em dry-run.

## Podman rootless

- O `make test` define `TESTCONTAINERS_RYUK_CONTAINER_PRIVILEGED=true` para os testes de banco (testcontainers).
- Os volumes usam o sufixo `:z` para funcionar com SELinux.
