# Módulos

> Especificação: desenvolvimento.md, seções 3.1 e 4. Este arquivo descreve o que está implementado; os pacotes ainda vazios trazem só a responsabilidade e a versão em que entram.

## Binário (`cmd/palantir`)

| Arquivo | Responsabilidade |
| --- | --- |
| `main.go` | Despacho de subcomandos, `--help`, `--version` (versão e commit via `-ldflags`), códigos de saída |
| `common.go` | Opções `--config` e `--secrets`, logger JSON (`log/slog`) |
| `migrate.go` | `palantir migrate` |
| `serve.go` | `palantir serve`: pool do banco, cliente River, API HTTP e desligamento gracioso |
| `fakeserver.go` | `palantir fakeserver` (só ambiente local) |

## Pacotes implementados

### `internal/config`

Lê `config.yaml` e `secrets.yaml` em modo estrito, aplica padrões seguros e valida tudo de uma vez ([configuracao.md](configuracao.md)).

- `Load(configPath, secretsPath) (*Config, error)`, `Defaults()`, `(*Config).Validate()`.
- `Secret`: valor sensível que nunca é revelado em `fmt`, `slog`, JSON ou YAML; acesso só por `Reveal()` (R10).
- `Collectors.Allows(método, site)`: parte de configuração da dupla habilitação da coleta direta (R13).
- Depende de: `internal/model` (`Mode`).

### `internal/model`

Tipos normalizados compartilhados. Na 0.1: `Mode` (`dry-run`, `apply`), recebido por toda função que grava fora do Palantir (R2). Os tipos `Device`, `Interface`, `Link`, `VLAN` e `Observation` entram na 0.2.

### `internal/store`

Acesso ao banco ([banco.md](banco.md)).

- `Open` (pool sem exigir o banco de pé), `Connect` (com ping), `Migrate` (River e goose, sob um lock consultivo), `SchemaChecker` (migrações esperadas x aplicadas, só leitura com `SELECT` simples, cache de 30 s do resultado positivo).
- Código gerado pelo sqlc (`*.gen.go`): `Queries`, `Querier`, `UpsertIDMap`, `GetIDMap`, `TableExists`, `GooseAppliedVersions`, `RiverAppliedVersions`, `AcquireMigrationLock` e os modelos das tabelas.
- `storetest`: PostgreSQL 16 descartável (testcontainers) para testes.
- Depende de: `migrations` (SQL embutido).

### `internal/api`

API HTTP em Gin ([api-interna.md](api-interna.md)).

- `NewRouter(log)`: roteador com recuperação de pânico e log de requisições.
- `RegisterHealth(r, checks)`: `/healthz` e `/readyz`.
- `Checker`: interface das verificações; `DBChecker` (ping e migrações pendentes), `FuncChecker` (adapta o `Ping` autenticado de cada cliente) e `CachedChecker` (reaproveita o resultado por um TTL; não guarda erro de cancelamento de quem perguntou).
- Depende de: `internal/store`.

### `internal/jobs`

Cliente River ([jobs.md](jobs.md)).

- `NewClient(pool, concurrency, log)`: filas `default`, `observe` e `collect` (esta com `concurrency.collectors`, R12).
- `Start`/`Stop`. Sem workers registrados (caso da 0.1), o cliente só insere jobs.
- Depende de: `internal/config`.

### `internal/fakes`

Simuladores do Netdisco e do LibreNMS para os testes e o ambiente local: `NewNetdisco(fixtures fs.FS)` e `NewLibreNMS(fixtures fs.FS)` servem os fixtures anonimizados de `testdata/` nas rotas reais (docs/apis/), exigem o cabeçalho `Authorization` como as APIs reais (o Netdisco falso também emite chave em `POST /login` com qualquer usuário e senha), devolvem 404 com o corpo de erro de cada ferramenta e respondem 405 a método não simulado. As gravações do provisionamento são simuladas em memória: no LibreNMS, `add_device` (device novo com `device_id` a partir de 9001), `update_device_field` e `del_device`, além de `get_device` por id, hostname ou IP e `list_devices` com `type=ipv4|ipv6&query=`; no Netdisco, `POST` e `GET /api/v1/queue/jobs` (o job fica `queued`; o fake não descobre). Cada gravação fica em `GET /_fake/writes`, sem a community. No contêiner `fakes`, os fixtures ficam em `/usr/share/inet-palantir/fixtures` (`palantir fakeserver --fixtures`).

### `internal/sources`

Interfaces das fontes (desenvolvimento.md, 4.3): `Observer` e `Scope` (devices por nome ou IP; vazio = todos).

- `httpapi`: cliente HTTP comum. Autenticação por uma função que recebe a requisição (cabeçalho e contexto), sem o valor em erro ou log (R10); requisições simultâneas e timeout por requisição vindos de `<ferramenta>.concurrency` e `<ferramenta>.timeout` (R12); corpo de até 64 MiB; `Get` para leitura e `Send` para gravação em JSON (o corpo enviado nunca vai para o erro); `StatusError` e `IsNotFound` (404 é "sem dado" no Netdisco e no LibreNMS). Tipos `Int`, `Bool` e `Str` aceitam número ou texto, como as duas APIs devolvem.
- `netdisco`: `Client` (leitura: `search/device` paginado, detalhe, portas, VLAN por porta, VLANs, IPs, módulos, `statistics` para o `/readyz`; para o provisionamento, `Known`, `QueueJob` com `discover` e `delete`, com `Mode`, e `Jobs` para acompanhar) e `Observer`. `Credentials` escolhe a chave fixa ou o login: com usuário e senha, a chave vem de `POST /login`, fica só em memória e é renovada uma vez quando o Netdisco responde 401 (um login para as requisições simultâneas; senha recusada suspende o login por 5 minutos; outra falha de login, por 30 segundos; chave recusada logo depois de obtida não provoca outro login; quem espera um login desiste no próprio prazo). Vizinhos vêm dos campos `remote_*` das portas; o Netdisco não informa o protocolo, então `Link.Source` fica vazio. Portas das OLTs ZTE chegam com o `ifIndex` no nome.
- `librenms`: `Client` (leitura: `list_devices`, portas com `columns` e `with=vlans`, VLANs, enlaces, IPs, `port_stack`, inventário, `ping` para o `/readyz`; gravação, com `Mode`: `AddDevice`, `SetDisabled`, `DeleteDevice`; `DeviceByID` e `DeviceByIP` para o provisionamento) e `Observer`. Devices desativados no LibreNMS não são lidos (estado parado não vence como especialista). O serial vem do chassi no inventário quando o device não informa. O pai da porta vem do `port_stack`: para agregação, o membro fica sob o Eth-Trunk/bond; para subinterface (`GE0/0/1.100`), a subinterface fica sob a física. Com mais de uma VLAN sem tag na porta, a nativa é a que bate com o PVID (`ifVlan`).

Os observadores já entregam os nomes de interface canônicos (`normalize.CanonicalIfName` com a platform do device) e deixam a descrição vazia quando ela só repete o nome da porta. `sources.ReadDevices` é o laço comum: lê até `<ferramenta>.concurrency` devices ao mesmo tempo, com `concurrency.per_device_timeout` para todas as leituras de cada device (R12). Falha num device vira `Failure` e o ciclo continua (R11); falha ao listar devices é erro da fonte. Endereços de loopback ficam de fora. Testes de arquivo-ouro em `testdata/<fonte>/observation.golden.json` (`go test ./internal/sources/<fonte> -update`).

- `netboxinit`: o cadastro base do `palantir netbox-init` (choice sets, custom fields, tags, fabricantes, platforms de `model.PlatformVendors` e roles padrão mais as de `import.roles`). `Build` compara com o `netbox.BaseState` e devolve o que criar, os objetos diferentes do esperado e os sites ausentes; `Apply` cria na ordem de dependência, resolvendo os ids de choice set e fabricante, e isola falhas. Só cria. O ambiente local usa o mesmo comando (`deploy/docker/netbox-init.sh`); `TestBasePyNaoDuplicaOCadastro` impede o `base.py` de voltar a criar o catálogo.
- `netbox`: `Store` (`IntendedStore`). `Snapshot`/`SnapshotScope` leem devices, interfaces, cabos, IPs e VLANs com os ids do NetBox, as tags das interfaces, se a interface tem cabo, a VRF e a atribuição dos IPs, e se a VLAN está restrita a um escopo (site ou grupo com escopo). `SnapshotForImport` é o snapshot completo mais o cadastro base (sites, roles, fabricantes, device types, platforms, tags), lidos ao mesmo tempo. `Apply(ctx, model.Plan, mode)` grava o plano: valida o lote inteiro antes (campo protegido de objeto existente é `ErrProtectedField`, R5), cria e atualiza em ordem de dependência (cadastro base, VLANs, devices, interfaces pela profundidade da cadeia de pais, IPs, IP primário num PATCH próprio, cabos), resolve as referências por chave natural, inclusive aos objetos criados na mesma gravação, e isola falhas: o que dependia de um objeto que falhou também falha, o resto segue (R11). Com o prazo estourado ou cancelamento, para e marca o resto como não tentado. Antes de gravar `porta-inativa`, relê as tags da interface (`GET /api/dcim/interfaces/{id}/`), para não desfazer tag posta durante a importação. `BaseState` e `CreateBase` servem o `netbox-init` (só POST). `Apply` só faz POST e PATCH; campo do portal num device do cadastro (origem `portal`) passa pela lista da R5 (ADR 0010). A única rota de exclusão do cliente gerado é a do device, usada só por `DeleteDevice` na exclusão pelo portal (`TestR4_ClienteSoApagaDevice`). Em dry-run, nenhuma requisição (R2).

### `internal/provision`

NetBox → LibreNMS e Netdisco ([provisionamento.md](provisionamento.md)). `Decide` e `DecideRemoval` são a tabela 3.3, puras; `Prerequisites` lista o que falta para a R7. `Service.Provision` lê o device no NetBox (`netbox.Store.Device`) e a situação nas ferramentas (`MonitorRegistry.Lookup`, `TopologyRegistry.Known`), decide, executa com `modes.provision`, grava `provisioning_log`, a pendência `provision_blocked`, os custom fields de vínculo (`netbox.Store.SetDeviceIDs`) e o `id_map`. `Service.Remove` é a remoção após a carência (R8). `StoreRecorder` grava no banco. `LibreNMSRegistry` e `NetdiscoRegistry` ligam o serviço aos clientes das ferramentas. `PostCheck` é o `post_provision_check`: `Report` monta a mensagem a partir de uma `Inspection` (interfaces em cada fonte, divergências, status do `discover`), escrita no journal (`netbox.Store.Journal`) e enviada pelo `notify.Notifier`.

### `internal/notify`

`Notifier.Send` recebe o `Mode` (em dry-run, o Telegram não é chamado), com dois modos por `telegram.mode`: `Log` só registra; `Telegram` manda pela Bot API (`POST /bot<token>/sendMessage`, texto até 4096 caracteres). O token vai no caminho da URL, por isso nenhum erro devolvido tem a URL e o token é tirado de qualquer mensagem (R10).

### `internal/importer`

Importação automática (ADR 0006). `Build(view, intended, rules)` é função pura (`BuildPartial` para `--device`: o NetBox vem inteiro e o que está fora do escopo não entra como não observado): compara a visão mesclada com o NetBox e devolve o `model.Plan`, as linhas das planilhas e os itens não resolvidos.

- Device casa pelo IP de gerência; pelo nome só quando um dos lados não tem IP. Existente: o nome do NetBox vale (protegido). Novo: site e role pelas regras de `import.sites` e `import.roles`; sem regra, não é criado e vira item não resolvido. Fabricante pela platform, device type mínimo pelo modelo (`<fabricante>-generico` quando a fonte não informa ou devolve OID), platform criada se faltar. Se a platform observada é de outro fabricante que o device type cadastrado, o device type muda junto (o NetBox recusa a combinação); se só o modelo mudou, o novo tipo fica no fabricante já cadastrado. Modelos são comparados pela forma do slug (`CCR1036 8G 2S+` = `CCR1036-8G-2S+`); slug já usado por outro modelo ganha sufixo (`huawei-s5720-2`).
- Interfaces: tipo deduzido do IF-MIB, do nome e da velocidade (`ifType`; `other` quando não dá); estado administrativo em `enabled`; tag `porta-inativa` pelo estado operacional, mantendo as outras tags; VLAN nativa e tagged só quando a fonte informa o modo da porta, e a VLAN que sumiu sai da porta; LAG em `lag` (o pai é LAG pelo próprio tipo ou nome: Eth-Trunk, bond, smartgroup; a porta existente que é LAG mas está cadastrada com outro tipo vira `lag`), interface pai de VLAN ou subinterface em `parent` (também quando o pai é um LAG, como `bond1.100`); porta física com pai que não é LAG fica sem relação, porque a pilha de interfaces das fontes pode vir invertida.
- VLAN global, uma por VID, criada só quando uma porta passa a usá-la; a existente sem site e fora de grupo com escopo é reaproveitada (VLAN de site, ou de grupo restrito a site ou região, não serve a devices de outros lugares). Os grupos de VLAN vêm de `GET /api/ipam/vlan-groups/`.
- IP: criado na interface ou reatribuído; o de gerência vira primário (num PATCH próprio, e só se o IP for cadastrado). IP que no NetBox está em outro device, em VM ou grupo FHRP, só numa VRF ou repetido na tabela global vira item não resolvido, sem mexer no existente (as fontes não informam a VRF). O IP de gerência (o do SNMP) é sempre o primário: se nenhuma fonte o informa numa interface do device, ele vai para a interface do mesmo device onde o NetBox já o tem ou, senão, para a interface virtual `mgmt` (criada com a descrição "IP de gerência (SNMP), sem interface informada pelas fontes"). Só fica como item não resolvido quando o IP aparece numa interface de outro device, na visão ou no NetBox. Se depois uma fonte passar a informar o IP numa porta, ele não sai da `mgmt` sozinho: vira item não resolvido para uma pessoa mover. Cabo só para enlace visto pelos dois lados, entre interfaces que aceitam cabo (não virtual, LAG, bridge nem sem fio: estes ficam na planilha como "sem cabo") e sem outro cabo nas pontas, de qualquer status ou para patch panel (senão, item não resolvido: o Palantir não apaga cabo, R4).
- Conexões (M4.7): enlace visto pelos dois lados entre interfaces sem fio vira wireless link; conexão em `decommissioning` vista de novo (por qualquer lado) volta para `connected`; os cabos sem bundle entre o mesmo par de devices, quando há dois ou mais, entram no bundle "A ↔ B" (criado se faltar; cabo já em outro bundle não muda, R5). `Result.Presence` traz as conexões ativas que a leitura podia ver: os dois devices observados e lidos sem falha, e pelo menos um deles informando algum vizinho. O cabo conta como visto quando um lado vê o vizinho na porta do cabo, mesmo sem identificar a porta dele (vazia ou com nome que o device não tem); porta do vizinho identificada e diferente não confirma o cabo. O ciclo completo (todas as fontes) conta a ausência em `link_absences`, e `RetireLinks` põe no plano a passagem para `decommissioning` das que passaram de `reconcile.link_absence_grace`. Sem permissão do token em wireless links ou cable bundles (`Intended.Unreadable`), nada disso é criado.
- Enlace com uma ponta que não leva a nenhum device (nem do NetBox, nem das fontes) vira o item não resolvido `import_vizinho_desconhecido`, com o nome, a porta e os outros identificadores anunciados (IP, MAC do chassi); enlace entre devices conhecidos com uma porta que não existe no device, `import_porta_do_vizinho_inexistente`. Nenhum dos dois vira cabo nem entra no mapa. Não geram pendência: vizinho que é um device observado com pendência própria (sem site, por exemplo) ou um device do NetBox que nenhuma fonte observa; porta que o vizinho não anunciou ou que está cadastrada no NetBox, só não observada; e a importação parcial (`--device`, aprovação), que só vê os devices do escopo. O mesmo vizinho desconhecido anunciado com nomes diferentes por duas fontes gera uma pendência para cada nome.
- O que o NetBox tem e ninguém observou vai para a planilha como "não observado", sem mudança (R4).

`WriteCSV(dir, result)` grava `devices.csv`, `interfaces.csv`, `vlans.csv`, `ips.csv`, `enlaces.csv` e `nao_resolvidos.csv` (colunas `objeto, campo, netbox, netdisco, librenms, escolhido, regra, acao`), sempre com cabeçalho e na mesma ordem; valores que uma planilha executaria como fórmula ganham `'` na frente. Arquivo-ouro do plano em `internal/importer/testdata/plan.golden.json` (`go test ./internal/importer -update`). As mesmas linhas, na mesma ordem, vão para `import_rows` (ADR 0007), e o `palantir import report` refaz os CSVs a partir delas com o mesmo `WriteCSV`.

### `internal/normalize`

`CanonicalIfName`, `DeviceKey`, `Platform` e `Merge` (mescla com desempate R9 e divergências; desenvolvimento.md, 4.4 e 4.5). O vizinho de um enlace é achado pelo nome ou, se não der, por `Link.RemoteIDs` (IP de gerência ou de interface, MAC do chassi ou de interface), só quando o identificador é de um device só. A porta remota que a fonte não informou (vazia) ou informou com um nome que o vizinho não tem (descrição ou MAC da porta no LLDP) é completada pelo que outra fonte diz da mesma porta local ou pelo relato do outro lado, quando uma única porta do vizinho aponta para ela; assim os dois lados do mesmo cabo viram um enlace só. Porta vazia não conta como divergência contra a porta informada por outra fonte. Cada porta física fica com um enlace: com mais de um vizinho na porta, fica o único confirmado pelos dois lados e os outros saem; sem um único confirmado (switch não gerenciado no meio, MNDP atravessando a rede), todos ficam, nenhum vira cabo, e a porta vai para a planilha de enlaces (divergência `neighbors`, R9). Interface lógica (`VirtualInterface`: VLAN, VPLS, túnel, bridge, loopback, subinterface; LAG não) e sem fio (`WirelessInterface`: a base de um rádio ponto-multiponto vê várias estações) veem vários vizinhos por natureza e ficam fora dessa regra.

## Demais pacotes

Os adaptadores de `internal/sources/` são escritos contra os contratos de [docs/apis/](../apis/README.md): rotas usadas, modelos de resposta e pendências de cada ferramenta.

| Pacote | Responsabilidade | Versão |
| --- | --- | --- |
| `internal/reconcile` | Reservado, sem código: a comparação usa `internal/importer` (`Build`) e o ciclo fica em `cmd/palantir` (`cycle.go`, `reconcilejob.go`) | — |
| `internal/portal` | Páginas, mapas e assets embutidos; páginas de VLAN e exportação (M6.3) | 0.5 |
| `internal/topology` | Foto da topologia (devices, cabos, enlaces entre portas físicas, estado e VLANs das portas dos enlaces) e montagem do mapa de um POP ou de todos (`*`), com as VLANs de cada enlace (M6.3) | 0.5 |
| `internal/export` | Grafo neutro a partir do mapa ou de um caminho de VLAN e escrita em DOT (Graphviz) e `.drawio` (mxfile), em Go puro, determinística, com nomes escapados (M6.3) | 0.6 |
| `internal/collectors` (`routeros`, `huawei`, `zte`, `sshexec`) | Reservado, sem código: coleta direta opcional (R1, R11, R12, R13) | depois da 1.0 (ADR 0008) |
| `internal/vlanpath` | Caminhos de VLAN a partir da visão SNMP (M6.1): origens (gateway = IP numa interface `vlanN`/`Vlanif N`/`<if>.N`, origens das fontes e `vlanpath.origins`), busca em largura pelos links que carregam a VLAN e status `complete`, `partial`, `broken`, `multi_origin` ou `no_origin`; findings de VLAN (M6.2): `vlan_not_allowed` e `vlan_native_mismatch` (warning, por enlace), `vlan_no_origin` (info, só VLAN que passa por enlace), `vlan_multi_origin` (warning; por decisão de 2026-12-08, a VLAN de gerência aparece com várias origens, porque cada switch tem IP em `Vlanif<gerência>`) e `vlan_loop` (info, normal em anel com STP). Determinístico e sem I/O | 0.6 |

## Dependências entre pacotes (0.1)

```
cmd/palantir ─┬─> internal/config ─> internal/model
              ├─> internal/store ──> migrations
              ├─> internal/api ────> internal/store
              ├─> internal/jobs ───> internal/config
              └─> internal/fakes
```
