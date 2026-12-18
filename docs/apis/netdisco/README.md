# Contrato da API do Netdisco

> Fonte: `swagger.json` desta pasta, exportado da instância de produção da INET (App::Netdisco **2.117000**, Swagger 2.0) em 2026-11-09. É o contrato contra o qual o código é escrito: nada fora dele é usado sem confirmação.

O Netdisco é o especialista em topologia L2 e VLAN por porta (R9). O Palantir lê dele devices, portas, VLANs e vizinhos (0.2) e pede descoberta de devices novos (0.4).

## Particularidades do contrato

- **Respostas sem schema.** Todas as rotas declaram `"responses": {"default": {}}`. O modelo de resposta de cada uma das 72 rotas GET, observado na instância de produção em 2026-11-09, está em **[respostas.md](respostas.md)** (campos aninhados, tipos e nulabilidade; nenhum valor real). Os fixtures anonimizados para testes ficam em `testdata/netdisco/`.
- **404 como "sem dado".** As rotas de entrada relacionada a uma porta (`.../port/{port}/neighbor`, `agg_master`, `last_node`, `power`, `wireless`) respondem `404 {"error": "Bad Device or Port"}` quando a porta não tem aquela entrada, mesmo com device e porta válidos.
- **`search/device` sempre devolve campos de data** (`first_seen_stamp`, `last_discover_stamp`, `since_last_discover`, `uptime_age` e semelhantes) além dos pedidos em `fields`; `name` e `dns` só voltam se pedidos.
- **Esquema declarado só `http`.** A instância pode estar atrás de proxy com HTTPS; vale a URL de `netdisco.url` da configuração.
- **`required` como inteiro** (`1`/`0`) em vez de booleano, e defaults como texto (`"true"`, `"50"`). O swagger não serve para gerar cliente com `oapi-codegen`: o cliente do Netdisco é escrito à mão, só com as rotas abaixo.
- **Exemplos de `api_key`** nas respostas de `/login` e `/api/v1/user` foram trocados por `<api_key>` ao salvar o arquivo (R10).
- **Device é identificado pelo IP canônico** (`{ip}` nas rotas); porta pelo nome (`{port}`), que deve ser codificado na URL (nomes como `GigabitEthernet0/0/1` têm `/`).

## Autenticação

| Forma | Como |
| --- | --- |
| Chave de API (padrão) | Cabeçalho `Authorization: <api_key>` (segurança `APIKeyHeader`), sem prefixo `Bearer` |
| Obter chave por login | `POST /login` com HTTP Basic (usuário e senha) devolve `{"api_key": "..."}`; a chave expira |
| Conta de serviço | `POST /api/v1/user` com `{"username": "palantir", "permanent": true}` cria o usuário só com token (sem senha) e emite a chave; idempotente. `permanent` exige `allow_permanent_tokens` na configuração do Netdisco; `token_acl` restringe as origens que podem usar o token |
| Encerrar | `GET /logout` invalida a chave e a sessão |

Para o Palantir, duas opções (`netdisco.auth`, ver `docs/tecnico/configuracao.md`):

- `token`: **conta de serviço `palantir` com token permanente**, criada uma vez pelo administrador do Netdisco (não pelo Palantir). O token vai em `secrets.yaml` (`netdisco_token`). Exige `allow_permanent_tokens`.
- `login`: usuário **sem admin** com senha (`netdisco_username` e `netdisco_password`). O Palantir chama `POST /login` e, quando a chave expira (401 `invalid or expired token`), faz login de novo uma vez. Nunca chama `GET /logout`. Útil quando não é possível ligar `allow_permanent_tokens`; a senha vale mais que um token (também entra na interface web), por isso o usuário precisa ser só de leitura.

> **A confirmar (login):** se cada `POST /login` gera uma chave nova e invalida a anterior do mesmo usuário. Se sim, dois processos do Palantir com o mesmo `netdisco_username` (o `serve` com jobs, a partir da 0.4, e um `palantir import`, `collect` ou `check` manual) derrubam a chave um do outro; cada um renova no máximo a cada 30 segundos, e leituras nesse meio-tempo falham. Na 0.3 o `serve` só lê o Netdisco no `/readyz?strict=1`. Conferir com o usuário de leitura real antes da 0.4; se confirmar, usar token permanente ou um usuário por processo.

> **A confirmar:** quais rotas um usuário sem papel de administrador pode chamar. Os testes de 2026-11-09 usaram uma chave temporária de usuário **administrador**; a conta de serviço `palantir` deve ser criada sem `admin` e a leitura conferida com ela. `POST /api/v1/queue/jobs` (0.4) pode exigir `admin` ou `port_control` (campos de `GET /api/v1/users`).

## Rotas usadas pelo Palantir

### Leitura — `Observer` (0.2)

| Uso | Rota | Parâmetros relevantes |
| --- | --- | --- |
| Listar todos os devices | `GET /api/v1/search/device` | `limit` e `offset` (obrigatórios juntos quando não há `q` nem filtro, paginação); `fields` (padrão `ip,dns,name,location,model,os_ver,serial,chassis_id`; `all` = todas as colunas exceto `snmp_comm`, que nunca é devolvida) |
| Detalhe do device | `GET /api/v1/object/device/{ip}` | — |
| IPs do device | `GET /api/v1/object/device/{ip}/device_ips` | — |
| Portas | `GET /api/v1/object/device/{ip}/ports` | — |
| Detalhe de uma porta | `GET /api/v1/object/device/{ip}/port/{port}` | — |
| VLAN por porta (todas as portas) | `GET /api/v1/object/device/{ip}/port_vlans` | — |
| VLANs do device | `GET /api/v1/object/device/{ip}/vlans` | — |
| Vizinhos L2 (topologia) | `GET /api/v1/object/device/{ip}/neighbors` | `scope` (`all`, `cloud`, `depth`; padrão `depth`), `hops` (padrão `1`), `vlan`. Resposta em formato de grafo: `{"centernode", "data": {"nodes", "links"}, "newnodes", "numsizes"}` |
| Vizinho de cada porta | campos `remote_ip`, `remote_id`, `remote_port`, `remote_type` de `.../ports` | A rota `.../port/{port}/neighbor` só responde quando o vizinho é um device conhecido pelo Netdisco; o Palantir usa os campos `remote_*` |
| Agregação (Eth-Trunk, bond) | `GET /api/v1/object/device/{ip}/port/{port}/agg_master` | — |
| Módulos (inventário, seriais) | `GET /api/v1/object/device/{ip}/modules` | — |
| Busca por VLAN | `GET /api/v1/search/vlan` | `q` (nome ou número) |
| Devices novos | `GET /api/v1/report/device/recentlyaddeddevices` | `since` |

Para checagem de saúde autenticada no `/readyz` (0.2): `GET /api/v1/statistics` (tag General), que devolve a última linha da tabela de estatísticas.

### Escrita — `TopologyRegistry` (0.4, sempre com `Mode`, R2)

| Uso | Rota | Corpo |
| --- | --- | --- |
| Saber se o device é conhecido (`Known`) | `GET /api/v1/object/device/{ip}` | — (404 = não conhece) |
| Achar o device por um alias (`Canonical`, ADR 0010) | `GET /api/v1/object/device/{ip}`; com 404, `GET /api/v1/search/device` | `ip` (o device com o IP numa interface), `fields=ip,name`. Um device: o IP canônico dele; nenhum: não conhece; mais de um: erro, o Palantir não escolhe |
| Conferir as portas do device descoberto (`PortCount`) | `GET /api/v1/object/device/{ip}/ports` | — (lista vazia: device sem portas) |
| Pedir descoberta de um device (`EnsureDiscovered`) | `POST /api/v1/queue/jobs` | `[{"action": "discover", "device": "<ip>"}]` |
| Remover após a carência (`Remove`, R8) | `POST /api/v1/queue/jobs` | `[{"action": "delete", "device": "<ip>"}]` |
| Acompanhar o job (`post_provision_check` e a conferência da remoção) | `GET /api/v1/queue/jobs` | filtros `device`, `action` (`discover`, `delete`), `limit`. O contrato não diz a ordem da lista: para saber se há um `delete` pendente, o Palantir filtra por `status` (`queued`, `running`); para o status do último `discover`, lê até 50 e usa o de maior `job` |

Com `netdisco.auth: login`, a gravação passa pela mesma renovação de chave da leitura. Uma descoberta pedida para um IP que o Netdisco conhece como alias de outro device não cria device novo.

> **A confirmar antes da 0.4:**
> - **Nomes das ações de job.** O contrato não lista as ações aceitas e avisa que "ações desconhecidas são aceitas, mas falham em silêncio no backend". O Palantir usa `discover` e `delete`, os nomes do `netdisco-do`; a confirmação é no laboratório, e o `post_provision_check` confere pelo `GET /api/v1/queue/jobs` se a descoberta rodou.
> - **Remoção de device com outro IP canônico.** `delete` vai para o `netdisco_ip` do device (o IP primário quando o Palantir o cadastrou). Um device que o Netdisco identifica por outro IP precisa do `netdisco_ip` certo no NetBox.

**Topologia manual: decidido em 2026-11-23.** Não há rota para enlaces manuais neste contrato (a lista de portas só expõe `manual_topo`). Os cabos `manual` ficam só no NetBox; o Palantir os usa no mapa e nos caminhos de VLAN. `SetManualLink` saiu da M3.4.

## Rotas que o Palantir nunca usa

| Rota | Motivo |
| --- | --- |
| `PUT /api/v1/object/device/{ip}/nodes`, `PUT /api/v1/object/device/{ip}/arps` | Injetam dados de nós e ARP no Netdisco; o Palantir não é fonte desses dados |
| `DELETE /api/v1/object/device/{ip}/jobs`, `DELETE /api/v1/queue/jobs` | Apagam jobs e a skiplist de outros usuários |
| `POST /api/v1/user`, `GET /api/v1/users` | Administração de usuários; feita pelo administrador do Netdisco |
| `/api/v1/report/*` (exceto `recentlyaddeddevices`) | Relatórios prontos; os dados equivalentes já vêm das rotas de objeto |

## Lista completa

As 76 rotas, por tag: General (`/login`, `/logout`, `/api/v1/statistics`), User (`/api/v1/user`, `/api/v1/users`), Search (`device`, `node`, `port`, `vlan`), Objects (device, portas, nós, VLANs, vizinhos, PoE, wireless, módulos, jobs do device), Reports (device, IP, nó, porta, VLAN, wireless) e Queue (`backends`, `jobs`, `status`). Ver `swagger.json`.
