# INET Palantir — Documento de desenvolvimento

Nov 6, 2026 · @Jota

> Concepção: docs/concepcao.md (pendente de exportação). Roadmap de versões: docs/roadmap.md.

## 1. Como usar este documento

Este documento transforma o documento de concepção do INET Palantir (fora do repositório) em especificação para código. A concepção diz **o que** o sistema faz e por quê; este diz **como** construir, em marcos pequenos, cada um com critério de aceite claro para revisão.

### 1.1 Preparação do repositório

1. Criar o repositório `inet-palantir` (Git interno ou GitHub privado).
2. Copiar o guia do repositório da seção 10 para `CONTRIBUTING.md` na raiz: é onde ficam as regras que nenhuma mudança pode quebrar.
3. Exportar este documento e o de concepção em Markdown para `docs/` (`docs/concepcao.md` e `docs/desenvolvimento.md`).
4. Baixar os contratos de API das instâncias de laboratório para `docs/apis/`: o schema OpenAPI do NetBox (`/api/schema/`), o Swagger do Netdisco e a documentação de API do LibreNMS da versão instalada. O código é escrito contra a API real, não contra suposições.
5. Coletar saídas reais dos equipamentos de teste (seção 8.2) para `testdata/`, anonimizando senhas e comunidades.

### 1.2 Fluxo de trabalho por tarefa

1. **Uma tarefa por branch e por PR.** Cada tarefa da seção 9 tem escopo e critério de aceite; a branch leva o ID (`m2.3-import-apply`).
2. **Plano antes do código.** Toda tarefa começa por um plano curto e pela lista de testes. Em parsers e regras de reconciliação, os testes vêm antes do código.
3. **Teste local antes do laboratório.** `make check` precisa passar, e o fluxo é exercitado no ambiente Docker local (seção 3.6) antes de ir para o laboratório.
4. **Nunca contra produção durante o desenvolvimento.** Configurações de laboratório, local e produção são separadas; só as credenciais de laboratório ficam disponíveis no ambiente de desenvolvimento.
5. **Documentação no mesmo PR.** Mudou um comportamento, muda o `docs/` junto.

Checklist de todo PR:

- [ ] Tarefa e critério de aceite citados na descrição
- [ ] Testes novos ou ajustados, incluindo regras R afetadas
- [ ] `make check` verde
- [ ] Exercitado no ambiente Docker local
- [ ] `docs/` atualizado quando o comportamento mudou

## 2. Stack e decisões técnicas

| Camada | Escolha | Motivo |
| --- | --- | --- |
| Linguagem | Go (última versão estável) | Binário único, concorrência simples para coletar muitos equipamentos, boa base de bibliotecas de rede |
| HTTP | Gin | Já definido no projeto; webhook, API interna e portal |
| Fila e agendamento | River | Usa o próprio PostgreSQL como fila; jobs periódicos, retentativas e unicidade sem Redis |
| Banco | PostgreSQL 16 com `pgx/v5` | Mesmo motor do NetBox e do Netdisco, que a equipe já opera |
| Consultas | `sqlc` | SQL escrito à mão, código Go gerado e tipado; fácil de revisar |
| Migrações | `goose` | Arquivos SQL numerados em `migrations/` |
| Cliente NetBox | Gerado com `oapi-codegen` a partir do schema da instância (`docs/apis/netbox/openapi.json`), filtrado às rotas usadas | Bate exatamente com a versão instalada; o schema completo tem 322 rotas |
| Cliente Netdisco | Escrito à mão, só com os endpoints usados, contra `docs/apis/netdisco/` | O Swagger da instância não descreve nenhuma resposta; os campos vêm de `respostas.md` |
| Cliente LibreNMS | Escrito à mão, só com os endpoints da API v0 usados, contra `docs/apis/librenms/` | A API não publica OpenAPI; os campos vêm de `respostas.md` |
| RouterOS | `go-routeros/routeros` (API-SSL) e `net/http` (REST v7) | Cobre v6 e v7 |
| SSH (Huawei, ZTE) | `golang.org/x/crypto/ssh` com um executor de comandos em lista permitida | Controle total do que é enviado ao equipamento |
| Portal | `html/template` + htmx; topologia com Cytoscape.js servido localmente; identidade visual INET (Poppins embutida, temas claro e anoitecer em CSS puro) | Sem build de frontend; funciona na rede de gerência sem internet |
| Exportação de mapas | Graphviz (`dot`) para SVG | Mapas estáticos para documentação e draw.io |
| Notificação | Bot API do Telegram via HTTP | Sem dependência extra |
| Logs | `log/slog` em JSON | Padrão da biblioteca, fácil de filtrar |
| Testes | `go test`, `testify`, `testcontainers-go` | Banco real nos testes de integração |
| Qualidade | `golangci-lint`, `govulncheck`, `gosec`, `opengrep` | Rodam no CI; os três primeiros também no `make check` |
| Entrega | Binário + systemd em LXC do Proxmox; imagem Docker apenas para testes locais | Simples de operar e de reverter |

### 2.1 Decisões de arquitetura

- **Monólito modular.** Um binário com subcomandos (`palantir serve`, `palantir import`, `palantir reconcile`, `palantir collect`), módulos internos com fronteiras claras. Migrações, templates e assets do portal ficam embutidos no binário (`embed`), então o deploy é um único arquivo.
- **Produção em LXC, testes em Docker.** Em produção o Palantir roda direto no LXC do Proxmox, com systemd e PostgreSQL local. A imagem Docker existe só para o ambiente de testes na máquina do desenvolvedor (seção 3.6) e não é usada em produção.
- **Coleta direta opcional e desligada por padrão.** Acesso por API RouterOS ou SSH a um equipamento só acontece se estiver habilitado na configuração global **e** no próprio device no NetBox (seção 3.7). Sem isso, o Palantir trabalha só com o que Netdisco e LibreNMS já coletam por SNMP.
- **Somente leitura na rede, garantido pelo código.** Coletores só expõem métodos de leitura; o executor SSH recusa qualquer comando fora da lista permitida; não existe código que envie configuração a equipamento.
- **Simulação como padrão.** Toda ação que grava no NetBox, LibreNMS ou Netdisco roda em modo simulação, a não ser que receba `--apply` (CLI) ou que o modo `apply` esteja habilitado na configuração para aquele fluxo.
- **Idempotência em tudo.** Rodar de novo a importação, a reconciliação ou um provisionamento nunca duplica nem apaga dados.
- **Fontes atrás de interfaces.** Cada ferramenta e cada coletor implementa uma interface Go (seção 4), o que permite testar o núcleo com fakes e trocar implementações sem mexer na lógica.

## 3. Estrutura do repositório e configuração

### 3.1 Estrutura

```
inet-palantir/
├── CONTRIBUTING.md                 regras do repositório (seção 10)
├── Makefile                        build, testes, deploy no LXC e ambiente Docker (seção 3.4)
├── Dockerfile                      imagem só para testes locais
├── cmd/palantir/                   main e subcomandos (serve, import, reconcile, collect, provision, fakeserver)
├── internal/
│   ├── config/                     leitura de config.yaml e secrets.yaml
│   ├── model/                      tipos normalizados: Device, Interface, Link, VLAN, IP
│   ├── sources/
│   │   ├── netbox/                 cliente gerado + adaptador (leitura e escrita)
│   │   ├── netdisco/               cliente + adaptador (leitura, jobs de discover)
│   │   └── librenms/               cliente + adaptador (leitura, cadastro de device)
│   ├── collectors/                 coleta direta, opcional (seção 3.7)
│   │   ├── routeros/               API-SSL e REST, v6 e v7
│   │   ├── huawei/                 SSH + parsers de display
│   │   ├── zte/                    SSH + parsers ZXAN e TITAN
│   │   └── sshexec/                executor SSH com lista de comandos permitidos
│   ├── normalize/                  nomes de interface, VLANs, mescla de fontes
│   ├── importer/                   importação inicial (simulação e gravação)
│   ├── reconcile/                  comparação observado x NetBox e pendências
│   ├── provision/                  NetBox -> LibreNMS e Netdisco
│   ├── vlanpath/                   cálculo de caminhos de VLAN e inconsistências
│   ├── portal/                     handlers, templates e assets (embutidos)
│   ├── notify/                     Telegram e notificador de log (ambiente local)
│   ├── fakes/                      servidor falso de Netdisco, LibreNMS e RouterOS para testes locais
│   ├── jobs/                       definições River (args, workers, periódicos)
│   ├── api/                        webhook NetBox e API interna
│   └── store/                      queries sqlc e acesso ao banco
├── migrations/                     SQL goose (embutido no binário)
├── queries/                        SQL de entrada do sqlc
├── testdata/                       saídas reais anonimizadas, por fabricante
├── docs/                           concepção, desenvolvimento, APIs, ADRs
└── deploy/
    ├── lxc/                        unit systemd, proxy reverso, scripts de instalação e backup
    └── docker/                     docker-compose.yml, configs locais e carga inicial do NetBox
```

### 3.2 Configuração (`/etc/inet-palantir/config.yaml`)

```yaml
env: prod                     # prod | lab | local
listen: "127.0.0.1:8080"       # atrás de proxy reverso com TLS
database_url: "postgres://palantir@localhost/palantir"
config_storage: file          # file | database (ADR 0009, M4.10): com database, os grupos
                              # sem segredo vêm da tabela settings e os segredos, cifrados, de secrets

netbox:
  url: "https://netbox.inet.local"
  service_username: "palantir"  # usado para ignorar webhooks gerados pelo próprio Palantir
netdisco:
  url: "https://netdisco.inet.local"
librenms:
  url: "https://librenms.inet.local"

modes:                        # simulação por padrão
  import: dry-run             # dry-run | apply
  provision: dry-run
  approve_pending: apply      # aprovação manual no portal grava no NetBox

provision:
  retry_max: 6h               # teto do intervalo entre novas tentativas (5m, 15m, 1h, ... até aqui; M4.11)

collectors:                   # coleta direta: tudo desligado por padrão (seção 3.7)
  enabled: false              # chave geral; false = apenas SNMP via Netdisco e LibreNMS
  routeros_api: false
  ssh: false
  allowed_sites: []           # opcional: restringe a coleta direta a POPs específicos

schedules:
  reconcile: "1h"
  collect_routeros: "1h"
  collect_huawei: "1h"
  collect_zte: "6h"
  daily_summary: "08:00"

concurrency:
  collectors: 8               # equipamentos coletados em paralelo
  per_device_timeout: "60s"

telegram:
  mode: send                  # send | log (log só registra, usado no ambiente local)
  chat_id: "-100xxxxxxxxxx"

portal:
  base_url: "https://palantir.inet.local"
  output_dir: "/var/lib/inet-palantir/portal"
```

### 3.3 Segredos (`/etc/inet-palantir/secrets.yaml`, permissão 600)

```yaml
netbox_token: "..."
netbox_webhook_secret: "..."
netdisco_token: "..."
librenms_token: "..."
telegram_bot_token: "..."
credential_profiles:          # referenciados pelo custom field credential_profile
  padrao-rb:
    snmp: { version: v2c, community: "..." }
    routeros: { user: palantir, password: "...", transport: api-ssl }
  padrao-huawei:
    snmp: { version: v2c, community: "..." }
    ssh: { user: palantir, password: "..." }
  padrao-zte:
    snmp: { version: v2c, community: "..." }
    ssh: { user: palantir, password: "..." }
```

Com `config_storage: database` (ADR 0009, M4.10), o conteúdo deste arquivo vai para a tabela `secrets` do PostgreSQL na primeira carga, cifrado com a chave mestra (`/etc/inet-palantir/master.key`, 0600, fora do banco); depois disso o arquivo não é mais lido. O arquivo de segredos nunca entra no Git; o repositório tem apenas `deploy/secrets.example.yaml` com valores fictícios. O `secrets.yaml` precisa ter permissão 0600, e a senha do banco não fica em nenhum dos dois arquivos: `database_url` é recusada se tiver senha, que vem de `PGPASSWORD`, `~/.pgpass` ou autenticação `peer` (detalhes em `docs/tecnico/configuracao.md`). Logs nunca imprimem segredos (o tipo `Secret` do pacote `config` redige o valor ao ser formatado).

### 3.4 Makefile

| Alvo | O que faz |
| --- | --- |
| `make build` | Binário estático `linux/amd64` (`CGO_ENABLED=0`) em `bin/palantir`, com versão e commit embutidos |
| `make generate` | Gera os clientes de API e o código `sqlc` |
| `make test` | Testes unitários |
| `make test-integration` | Testes contra o laboratório (exige `config.lab.yaml`) |
| `make check` | `gofmt`, `golangci-lint`, `govulncheck`, `gosec` e testes |
| `make package` | `dist/inet-palantir-<versão>.tar.gz` com binário, unit systemd e configs de exemplo |
| `make deploy HOST=<lxc>` | Copia o pacote para o LXC, guarda o binário anterior, roda `palantir migrate`, reinicia o serviço e confere `/readyz`; se falhar, volta sozinho para a versão anterior |
| `make rollback HOST=<lxc>` | Restaura o binário anterior e reinicia |
| `make docker-build` | Gera a imagem local `inet-palantir:dev` |
| `make docker-up` | Sobe o ambiente local completo (seção 3.6) e cria no NetBox local o cadastro base e o token do usuário `palantir` |
| `make docker-seed` | Carrega no NetBox local site e devices de exemplo |
| `make docker-secret KEY=<chave>` | Troca um segredo local com `palantir secret set` e reinicia o Palantir |
| `make docker-palantir ARGS="..."` | Roda um subcomando no contêiner do Palantir |
| `make docker-test` | Roda o roteiro de ponta a ponta no ambiente local |
| `make docker-down` | Derruba o ambiente local e apaga os volumes |

### 3.5 Deploy no LXC do Proxmox

LXC não privilegiado com Debian 12, 2 vCPU, 4 GB de RAM e 20 GB de disco, na VLAN de gerência.

- Pacotes: PostgreSQL (16 pelo repositório oficial PGDG, ou o 15 do Debian), Graphviz e o proxy reverso (Caddy ou Nginx) com TLS e autenticação.
- Usuário de sistema `palantir`; configuração em `/etc/inet-palantir/` (segredos com permissão 600); dados em `/var/lib/inet-palantir/` (portal gerado e histórico Git).
- Logs no journald (`journalctl -u inet-palantir`).
- Primeira instalação por `deploy/lxc/install.sh` (cria usuário, diretórios, banco e unit); atualizações sempre por `make deploy`.

Unit systemd (`deploy/lxc/inet-palantir.service`):

```ini
[Unit]
Description=INET Palantir
After=network-online.target postgresql.service
Wants=network-online.target

[Service]
User=palantir
Group=palantir
ExecStart=/usr/local/bin/palantir serve --config /etc/inet-palantir/config.yaml
Restart=on-failure
RestartSec=5
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
ReadWritePaths=/var/lib/inet-palantir

[Install]
WantedBy=multi-user.target
```

Algumas opções de isolamento do systemd podem não funcionar em LXC não privilegiado; validar na primeira instalação e remover só a que falhar.

### 3.6 Ambiente Docker para testes locais

Roda o sistema inteiro na máquina do desenvolvedor, sem tocar na rede nem nas ferramentas de produção. Definido em `deploy/docker/docker-compose.yml`:

| Serviço | Imagem | Papel |
| --- | --- | --- |
| `palantir` | `inet-palantir:dev` (Dockerfile do repositório) | O sistema, com `env: local` |
| `palantir-db` | `postgres:16` | Banco do Palantir |
| `netbox`, `netbox-worker`, `netbox-db`, `netbox-redis` | `netboxcommunity/netbox` na **mesma versão** do NetBox de produção, `postgres` e `redis` | NetBox local, com webhook apontando para o `palantir` |
| `fakes` | `inet-palantir:dev` com `palantir fakeserver` | Simula as APIs do Netdisco, do LibreNMS e do RouterOS a partir de `testdata/` |

No ambiente local:

- O Telegram fica em `mode: log` (mensagens só aparecem no log).
- Os coletores SSH apontam para um servidor SSH falso que responde com os fixtures de Huawei e ZTE, para testar parsers e a lista de comandos permitidos sem equipamento real.
- `make docker-up` cria no NetBox local o usuário `palantir`, as permissões e o token, e o cadastro base com o próprio `palantir netbox-init`; `make docker-seed` acrescenta site e devices de exemplo, para exercitar importação, provisionamento e reconciliação. Trocar um token ou importar um device novo não exige derrubar o ambiente.
- Um perfil opcional `lab` troca os fakes pelas instâncias reais de laboratório (Netdisco e LibreNMS), mantendo o NetBox local.

O `Dockerfile` usa build em duas etapas (compilação Go e imagem final Debian slim com Graphviz). A imagem não é publicada nem usada em produção.

### 3.7 Coleta direta opcional

Nem todo equipamento terá API ou SSH liberado para o Palantir. Por isso a coleta direta é **desligada por padrão** e só acontece quando as três condições abaixo são verdadeiras:

1. `collectors.enabled: true` na configuração (chave geral).
2. O método está habilitado na configuração: `collectors.routeros_api` para RouterOS ou `collectors.ssh` para Huawei e ZTE.
3. O device no NetBox tem o custom field `palantir_collect` com o método correspondente: `off` (padrão), `api` ou `ssh`. Se `collectors.allowed_sites` estiver preenchido, o site do device também precisa estar na lista.

O que acontece quando a coleta direta está desligada para um device:

| Platform | O Palantir usa | O que fica faltando |
| --- | --- | --- |
| `routeros-v6`, `routeros-v7` | Interfaces e LLDP via Netdisco e LibreNMS | VLANs de bridge, vizinhos MNDP/CDP e PPPoE server como origem de VLAN; origens podem ser declaradas manualmente |
| `huawei-vrp` | Portas, VLAN por porta e LLDP via Netdisco | LLDP dos modelos que só usam MIB proprietária; ligações vêm da descrição ou de cabos manuais |
| `zte-zxan`, `zte-titan` | Portas e sinal óptico via LibreNMS; dados básicos via Netdisco | VLANs de uplink e service-ports por PON; o caminho de VLAN termina no uplink da OLT com status `partial` |
| `datacom-dmos` | Portas, VLAN por porta e LLDP via Netdisco; estado via LibreNMS | Sem coletor direto previsto; VLANs e ligações vêm só das fontes SNMP |

O portal mostra em cada equipamento o nível de cobertura (`snmp` ou `snmp + api`/`snmp + ssh`), e o resumo diário lista os equipamentos com coleta direta desligada, para que fique visível o que cada liberação de acesso acrescentaria.

## 4. Módulos e interfaces

### 4.1 Fluxo interno

1. **Observar:** Netdisco, LibreNMS e coletores produzem `Observation`.
2. **Normalizar e mesclar:** `normalize` padroniza nomes e junta as observações numa visão única, com a origem de cada dado.
3. **Comparar:** `reconcile` compara a visão observada com o `Intended` (NetBox) e gera `Change` para tudo que diverge, menos os campos protegidos (R5, ADR 0006). O que não consegue resolver (device sem regra de site, conflito sem desempate) vira `PendingItem` e entra no registro de divergências (planilhas CSV e `import_rows`, ADR 0007).
4. **Aplicar:** as mudanças vão para o NetBox sem revisão manual, respeitando o modo (`dry-run` ou `apply`).
5. **Provisionar:** `provision` leva ao LibreNMS e ao Netdisco o que o NetBox diz que deve ser monitorado.
6. **Calcular e publicar:** `vlanpath` calcula caminhos; `portal` regenera páginas e mapas; `notify` envia o resumo.

### 4.2 Modelo normalizado (`internal/model`)

```go
type Device struct {
    Name     string // nome padronizado, ex.: RB-CENTRO-01
    Site     string
    Role     string // RB, SW, OLT, PTP
    Platform string // routeros-v7, huawei-vrp, zte-titan, datacom-dmos...
    MgmtIP   netip.Addr
    Serial   string
    Version  string
    Origin   Origin // de onde veio o dado (netbox, netdisco, librenms, collector:<nome>)
}

type Interface struct {
    Device      string
    Name        string // nome canônico (normalize.CanonicalIfName)
    IfIndex     int    // casa portas que uma fonte identifica só pelo ifIndex
    Description string
    AdminUp     *bool  // nil quando a fonte não informa
    OperUp      *bool
    SpeedMbps   int64
    Mode        PortMode // access, tagged, tagged-all, pon, uplink
    NativeVLAN  *uint16
    TaggedVLANs []uint16
    Parent      string // bond/Eth-Trunk ou interface pai de VLAN
    Origin      Origin
}

type Link struct {
    A, B      IfRef
    Source    LinkSource // lldp, cdp, mndp, descricao, manual
    BothSides bool
    LastSeen  time.Time
}

type VLANOrigin struct {
    VLAN      uint16
    Device    string
    Interface string
    Kind      OriginKind // gateway, pppoe, dhcp, declarada
}

type Observation struct {
    Source     string
    At         time.Time
    Devices    []Device
    Interfaces []Interface
    Links      []Link
    VLANs      []VLAN
    Origins    []VLANOrigin
    IPs        []IPAddr
    Failures   []Failure // devices que falharam no ciclo (R11)
}
```

O código (`internal/model/types.go`) acrescenta campos que as fontes já trazem: `Model`, `Vendor`, os vínculos `IDs` (NetBox, LibreNMS, Netdisco) e, no NetBox, `Status`, `Tags`, `CredentialProfile` e `Collect`; na interface, `Type`, `MTU` e `MAC`. `normalize.Merge` produz uma `View`: a visão mesclada, com `FieldOrigins` (origem de cada campo) em devices e interfaces e a lista de `Divergence`.

### 4.3 Interfaces das fontes

```go
// Netdisco, LibreNMS e cada coletor
type Observer interface {
    Name() string
    Observe(ctx context.Context, scope Scope) (*model.Observation, error)
}

// Coletores diretos; escolhidos pela platform do device no NetBox e
// usados apenas quando a coleta direta estiver habilitada (seção 3.7)
type Collector interface {
    Platforms() []string
    Collect(ctx context.Context, d model.Device, p config.CredentialProfile) (*model.Observation, error)
}

// NetBox: estado pretendido
type IntendedStore interface {
    Snapshot(ctx context.Context) (*model.Intended, error)
    Apply(ctx context.Context, changes []Change, mode Mode) (ApplyResult, error)
    Journal(ctx context.Context, deviceID int, kind, msg string) error
}

// LibreNMS: monitoramento (internal/provision)
type MonitorRegistry interface {
    Lookup(ctx context.Context, id int, ip netip.Addr) (state LibreNMSState, foundID int, err error) // pelo IP só sem id
    Ensure(ctx context.Context, d model.Device, snmp config.SNMPCredential, mode Mode) (id int, err error)
    Enable(ctx context.Context, id int, mode Mode) error
    Disable(ctx context.Context, id int, mode Mode) error
    Remove(ctx context.Context, id int, mode Mode) error
    Address(ctx context.Context, id int) (addr netip.Addr, exists bool, err error) // IP que o LibreNMS consulta
}

// Netdisco: topologia. Enlaces manuais ficam só no NetBox: a API do
// Netdisco não tem rota para gravá-los (decisão de 2026-11-23).
type TopologyRegistry interface {
    Known(ctx context.Context, ip netip.Addr) (bool, error)
    EnsureDiscovered(ctx context.Context, ip netip.Addr, mode Mode) error
    Remove(ctx context.Context, ip netip.Addr, mode Mode) error
    RemovePending(ctx context.Context, ip netip.Addr) (bool, error) // delete ainda na fila
}

type Notifier interface {
    Send(ctx context.Context, m Message, mode Mode) error // em dry-run não envia ao Telegram
}
```

Toda função que grava fora do Palantir recebe `Mode`. Em `dry-run` ela registra o que faria e retorna sem chamar a API.

### 4.4 Normalização de nomes

O ponto mais sensível da mescla é casar a mesma interface vinda de fontes diferentes. `normalize.CanonicalIfName(platform, name)` resolve, por fabricante, casos como:

| Fabricante | Exemplos de variação | Nome canônico |
| --- | --- | --- |
| Huawei | `GE0/0/1`, `GigabitEthernet0/0/1` | `GigabitEthernet0/0/1` |
| Huawei | `Eth-Trunk1`, `Eth-Trunk 1` | `Eth-Trunk1` |
| MikroTik | `sfp-sfpplus1`, `sfp-sfpplus1 (comentário)` | `sfp-sfpplus1` |
| ZTE ZXAN | `gpon-olt_1/2/1`, `gpon_1/2/1` | `gpon-olt_1/2/1` |
| ZTE TITAN | `gpon_olt-1/1/1` | `gpon_olt-1/1/1` |
| Huawei | `XGE0/0/1`, `Vlanif 100`, `Loopback0` | `XGigabitEthernet0/0/1`, `Vlanif100`, `LoopBack0` |
| Datacom DmOS | `gigabit-ethernet 1/1/8`, `Ten-Gigabit-Ethernet-1/1/3` | `gigabit-ethernet-1/1/8`, `ten-gigabit-ethernet-1/1/3` |

A tabela completa vive em `internal/normalize/ifnames.go` e cresce com casos reais dos fixtures. Nome de device é comparado em maiúsculas e sem domínio (`normalize.DeviceKey`). **A identidade do device é o IP de gerência** (decisão de 2026-11-11): o mesmo IP, em qualquer fonte, é o mesmo device; IPs diferentes são devices diferentes, mesmo com o mesmo nome. O nome só junta registros em que um dos lados não tem IP, e nunca dois devices da mesma fonte. Nomes repetidos ganham o IP no nome (`MikroTik@192-0-2-10`) ou, sem IP, um número (`@n2`).

O Netdisco identifica as portas das OLTs ZTE pelo `ifIndex` (nome numérico); a mescla casa essas portas com a de mesmo `ifIndex` em outra fonte.

A platform é deduzida do que a fonte informa (`normalize.Platform`): `os` do LibreNMS ou do Netdisco (`routeros`, `vrp`, `zxa10`, `datacom-dmos`), versão (RouterOS 6 ou 7), fabricante (no Netdisco a Datacom aparece pela razão social, Teracom Telematica) e modelo (ZTE C3xx é ZXAN; C6xx é TITAN). Sem informação suficiente, a platform fica vazia, nunca adivinhada.

### 4.5 Mescla e desempate (R9)

`normalize.Merge` decide cada campo separadamente, na ordem da R9: leitura direta (`collector:*`) vence; depois o especialista do assunto; depois o dado mais recente; empate total vai para a ordem alfabética da fonte, para o resultado não depender da ordem de entrada. Campo que uma fonte não informa não conta como divergência.

| Assunto | Especialista | Campos |
| --- | --- | --- |
| Topologia | Netdisco | vizinho de cada porta, origem do enlace (`lldp`, `cdp`...), interface pai |
| VLAN | Netdisco | modo da porta, VLAN nativa, VLANs tagged, nome da VLAN |
| Estado | LibreNMS | admin/oper, velocidade, MTU, MAC, tipo, descrição, serial, versão, modelo, fabricante |
| Identidade | nenhum (vale o mais recente; fontes lidas no mesmo ciclo, com menos de 1 minuto de diferença, desempatam pela ordem alfabética da fonte) | nome, site, role, platform, IP de gerência, ids nas ferramentas, `ifIndex`, prefixo e interface de um IP |

Quando as fontes discordam, o valor escolhido entra na visão e a divergência é registrada (`Divergence`: campo, candidatos de cada fonte, escolhido e motivo). Vizinho divergente numa porta: fica o enlace da fonte vencedora, e o outro só aparece na divergência.

O vizinho anunciado numa porta é procurado pelo nome e, se não houver device com esse nome, pelos outros identificadores que a fonte informa (o Netdisco dá o IP, o MAC do chassi e o DNS anunciados pelo LLDP): IP de gerência, MAC do chassi, IP de interface e MAC de interface, nessa ordem. Identificador que aparece em mais de um device (VRRP, IP padrão repetido) não decide nada. Vizinho que não leva a nenhum device vira a pendência `import_vizinho_desconhecido`, e porta anunciada que não existe no device, `import_porta_do_vizinho_inexistente`; nenhum dos dois some em silêncio (R9).

## 5. Modelo de dados do Palantir

O modelo da rede fica no NetBox. O banco do Palantir guarda observações, vínculos entre ferramentas, pendências e resultados de cálculo. As tabelas do River são criadas pelo próprio River (`river migrate-up`); as abaixo ficam em `migrations/`.

```sql
-- Fotografia de cada ciclo de observação (uma linha por fonte por ciclo)
CREATE TABLE observed_snapshots (
    id           bigserial PRIMARY KEY,
    source       text        NOT NULL,          -- netdisco, librenms, collector:routeros...
    taken_at     timestamptz NOT NULL DEFAULT now(),
    payload      jsonb       NOT NULL,          -- model.Observation serializada
    device_count int         NOT NULL,
    error        text
);
CREATE INDEX ON observed_snapshots (source, taken_at DESC);

-- Mesmo objeto nas três ferramentas
CREATE TABLE id_map (
    id             bigserial PRIMARY KEY,
    kind           text   NOT NULL,             -- device, interface
    canonical_key  text   NOT NULL,             -- ex.: RB-CENTRO-01 ou RB-CENTRO-01|sfp-sfpplus1
    netbox_id      int,
    librenms_id    int,
    netdisco_key   text,
    updated_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (kind, canonical_key)
);

-- Pendências: o que o Palantir não conseguiu resolver sozinho (ADR 0006)
CREATE TABLE pending_items (
    id             bigserial PRIMARY KEY,
    kind           text   NOT NULL,             -- device_not_in_netbox, cable_missing, vlan_mismatch...
    object_key     text   NOT NULL,
    netbox_value   jsonb,
    observed_value jsonb,
    suggested      jsonb,                       -- o que será gravado se aprovado
    source         text   NOT NULL,
    status         text   NOT NULL DEFAULT 'open', -- open, approved, applied, exception, resolved
    first_seen     timestamptz NOT NULL DEFAULT now(),
    last_seen      timestamptz NOT NULL DEFAULT now(),
    decided_by     text,
    decided_at     timestamptz,
    UNIQUE (kind, object_key)
);
CREATE INDEX ON pending_items (status);

-- Caminhos de VLAN calculados
CREATE TABLE vlan_paths (
    vlan_id      int    NOT NULL,
    vlan_group   text   NOT NULL DEFAULT 'global',
    status       text   NOT NULL,               -- complete, partial, broken, no_origin, multi_origin
    hops         jsonb  NOT NULL,               -- [{device, in_if, out_if, tagged}]
    computed_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (vlan_group, vlan_id)
);

-- Cada ação de provisionamento
CREATE TABLE provisioning_log (
    id           bigserial PRIMARY KEY,
    netbox_id    int    NOT NULL,
    target       text   NOT NULL,               -- librenms, netdisco
    action       text   NOT NULL,               -- ensure, disable, remove, manual_link
    mode         text   NOT NULL,               -- dry-run, apply
    result       text   NOT NULL,               -- ok, error, skipped
    detail       jsonb,
    created_at   timestamptz NOT NULL DEFAULT now()
);

-- Inconsistências técnicas (seção 6.4 da concepção)
CREATE TABLE findings (
    id           bigserial PRIMARY KEY,
    kind         text   NOT NULL,
    severity     text   NOT NULL,               -- info, warning, critical
    object_key   text   NOT NULL,
    detail       jsonb,
    first_seen   timestamptz NOT NULL DEFAULT now(),
    last_seen    timestamptz NOT NULL DEFAULT now(),
    resolved_at  timestamptz,
    UNIQUE (kind, object_key)
);

-- Webhooks recebidos (deduplicação e auditoria)
CREATE TABLE webhook_events (
    request_id   text NOT NULL,                 -- request_id do payload do NetBox (da requisição, não do objeto)
    received_at  timestamptz NOT NULL DEFAULT now(),
    model        text NOT NULL,
    event        text NOT NULL,
    object_id    int  NOT NULL,
    username     text NOT NULL,
    ignored      boolean NOT NULL DEFAULT false, -- true quando o autor é o próprio Palantir
    PRIMARY KEY (request_id, model, object_id, event) -- migração 00003
);
```

Além dessas, a M4.10 e a M4.11 trouxeram `settings` e `settings_history` (grupos de configuração sem segredo, com `config_storage: database`), `secrets` e `secrets_history` (segredos cifrados em AES-256-GCM, R10) e `device_inventory` (estado de provisionamento de cada device do NetBox: `provisionado`, `aguardando`, `dry_run`, `falhou`, `bloqueado`, `nao_monitorado`, `inativo`, `saindo` ou `excluido`, com motivos, tentativas e a próxima tentativa). A M4.13 trouxe `device_credentials` (credenciais de cada device, cifradas, ADR 0010). O esquema completo de cada uma está em [banco.md](tecnico/banco.md) e nas migrações 00012 a 00016.

Retenção: `observed_snapshots` 90 dias, `webhook_events` e `provisioning_log` 180 dias, aplicada por um job diário. Pendências e findings resolvidos ficam como histórico.

## 6. Jobs, webhook e API interna

### 6.1 Jobs (River)

| Job | Disparo | Fila | Unicidade | Faz |
| --- | --- | --- | --- | --- |
| `netbox_event` | Webhook | `default` | `request_id` | Decide o que o evento exige e enfileira os jobs abaixo |
| `provision_device` | `netbox_event` ou reconciliação | `default` | device, enquanto não roda (espera de 30 s junta eventos) | Aplica a tabela 3.3 ([provisionamento.md](tecnico/provisionamento.md)) no LibreNMS e no Netdisco |
| `remove_device` | `provision_device` (decommissioning ou exclusão) | `default` | device, enquanto não roda | Remove do LibreNMS e do Netdisco após `provision.removal_grace`, se o device continua saindo (R8) |
| `post_provision_check` | Agendado 30 min após `provision_device` | `default` | device | Confere a primeira descoberta, grava no journal e avisa no Telegram |
| `provision_retry` | Periódico, 5 min | `provision` | um por vez | Põe na fila o `provision_device` dos devices do inventário cuja próxima tentativa venceu (M4.11) |
| `observe_netdisco` | Periódico, 1 h | `observe` | período | Lê devices, portas, VLANs e topologia |
| `observe_librenms` | Periódico, 1 h | `observe` | período | Lê disponibilidade, inventário e estado das portas |
| `collect_device` | Periódico por platform | `collect` | device, período | Roda o coletor da platform (RouterOS, Huawei, ZTE), só para devices com coleta direta habilitada (3.7) |
| `reconcile` | Periódico, `schedules.reconcile` (2 min, decisão de 2026-11-30), e 2 min após eventos | `default` | um por vez, por rodar ou rodando | Mescla, compara, gera mudanças e pendências: o mesmo ciclo do `palantir import`, no modo `modes.reconcile` |
| `compute_vlan_paths` | Ao fim de `reconcile` | `default` | período | Calcula caminhos e findings de VLAN |
| `render_portal` | Ao fim de `compute_vlan_paths` | `default` | período | Regenera páginas e mapas |
| `daily_summary` | Diário, 08:00 | `default` | dia | Envia o resumo ao Telegram |
| `retention_cleanup` | Diário, 03:00 | `default` | dia | Aplica retenções |

Regras gerais: no máximo 5 tentativas com backoff; a fila `collect` tem concorrência configurável (`concurrency.collectors`) para não sobrecarregar a rede; um equipamento que falha não interrompe o ciclo dos demais e vira finding `collect_failed`.

### 6.2 Webhook do NetBox

`POST /api/v1/webhooks/netbox`

1. Valida o cabeçalho `X-Hook-Signature` (HMAC-SHA512 do corpo com `netbox_webhook_secret`); inválido → `401`.
2. Recusa origem fora de `netbox.webhook_sources` (`403`).
3. Grava em `webhook_events`; o mesmo evento (`request_id`, `model`, `object_id`, `event`) repetido → `200` sem reprocessar.
4. Se `username` do evento for o usuário de serviço do Palantir → marca `ignored = true` e encerra (prevenção de laço).
5. Enfileira `netbox_event` e responde `202` em menos de 100 ms.

### 6.3 API interna e portal

| Método e rota | Uso | Papel exigido |
| --- | --- | --- |
| `GET /healthz` | Processo de pé | — |
| `GET /readyz` | Banco, NetBox, Netdisco e LibreNMS acessíveis | — |
| `GET /api/v1/status` | Última execução de cada job e erros recentes | viewer |
| `GET /api/v1/pending?status=open` | Lista de pendências | viewer |
| `POST /api/v1/pending/{id}/approve` | Aprova device novo sem site ou sem role: cria no NetBox com o site e a role escolhidos | approver |
| `POST /api/v1/pending/{id}/exception` | Marca como exceção | approver |
| `POST /api/v1/pending/{id}/reopen` | Reabre uma exceção | approver |
| `POST /api/v1/pending/{id}/retry` | Repete o provisionamento que falhou | approver |
| `GET /api/v1/vlans/{group}/{id}/path` | Caminho de uma VLAN | viewer |
| `GET /api/v1/provisioning?state=` | Inventário de provisionamento (M4.11) | viewer |
| `POST /api/v1/provisioning/{id}/retry` | Tenta provisionar o device agora | approver |
| `GET /api/v1/settings`, `PUT /api/v1/settings/{key}` | Configurações guardadas no banco (M4.10) | approver |
| `POST /api/v1/run/reconcile` | Dispara reconciliação manual | approver |
| `POST /api/v1/run/collect/{device}` | Coleta um equipamento agora | approver |
| `GET /` e páginas do portal | Equipamento, VLAN, POP, pendências, mudanças, mapas | viewer |

Autenticação: delegada ao proxy reverso (basic auth no Caddy; LDAP ou OIDC se a INET adotar), que repassa o usuário no cabeçalho `portal.auth.user_header`, aceito só a partir de `trusted_proxies`. Acesso só da rede do NOC (`portal.sources`). Usuários de `portal.auth.approver_users` são `approver`; os demais, `viewer`. Opcional: `portal.auth.mode: basic` faz o próprio Palantir pedir usuário e senha (hash bcrypt em `portal_users` do `secrets.yaml`), para acesso direto pelo IP sem proxy. A área de gerência (approver) testa as fontes, dispara o reconcile e troca credenciais do `secrets.yaml`, com token CSRF e sem exibir valores ([portal.md](tecnico/portal.md)).

### 6.4 Linha de comando

```
palantir serve                         API, portal e workers
palantir import                        planilhas de divergências, nada gravado no NetBox (padrão)
palantir import report [--run N]       CSVs de uma execução registrada no banco (ADR 0007)
palantir import --apply                cadastra no NetBox o que as fontes observam (ADR 0006)
palantir setup                         instalador: config.yaml e secrets.yaml (produção ou testes)
palantir secret list | set <chave>     segredos do secrets.yaml, sem exibir valores
palantir check                         testa o acesso ao NetBox, Netdisco e LibreNMS
palantir netbox-init [--apply]         cria no NetBox o cadastro base da importação
palantir reconcile [--apply]           um ciclo completo sob demanda
palantir summary [--send]              resumo das últimas 24 horas (o mesmo do daily_summary)
palantir collect --device RB-CENTRO-01 coleta e imprime a observação normalizada
palantir provision --device OLT-POP3-01 [--apply]
palantir migrate                       migrações do Palantir e do River
```

## 7. Regras de negócio críticas

Estas regras valem para todo o código e são repetidas no guia do repositório (`CONTRIBUTING.md`). Cada uma deve ter pelo menos um teste que a comprove.

| # | Regra | Como garantir |
| --- | --- | --- |
| R0 | **Regra primária.** Palantir, NetBox, LibreNMS e Netdisco sempre sincronizados, com o cadastro do Palantir como fonte (ADR 0010) | Todo device do cadastro, ativo e com Monitorar, existe nos três sistemas com os mesmos dados (sem Monitorar: só no NetBox). O ciclo corrige toda diferença; o que não corrigir vira pendência com motivo e alerta. Device que só uma ferramenta vê vira `import_device_descoberto` e só entra no cadastro aprovado pelo portal |
| R1 | Nada é escrito em equipamento de rede | Coletores só leem; executor SSH com lista permitida por platform; sem métodos de escrita na API RouterOS |
| R2 | Toda gravação externa respeita `Mode` | `dry-run` registra a intenção e não chama a API; teste com fake que falha se for chamado em `dry-run` |
| R3 | Idempotência | Chaves naturais (nome + IP, `kind` + `object_key`); rodar duas vezes não muda o resultado |
| R4 | O Palantir só apaga do NetBox um device excluído pelo portal (ADR 0010) | Exclusão em cascata (LibreNMS, Netdisco, NetBox) só pelo portal, com confirmação pelo nome e registro no cadastro. Fora disso nada é apagado: uma conexão que some vai a `decommissioning` (M4.7) |
| R5 | O observado vence no NetBox, exceto nos campos do portal e nas tags (ADR 0006 e 0010) | Num device do cadastro, nome, IP de gerência, platform, site, role, modelo, descrição, status e a tag `monitorar` seguem o portal; edição direta no NetBox é desfeita com journal. Tags só o Palantir gerencia (`porta-inativa`, `monitorar`); o resto segue a visão mesclada. O que não for resolvido vai para o registro de divergências (planilhas CSV e `import_rows`, ADR 0007) |
| R6 | Sem laço de sincronização | Webhook com `username` do Palantir é ignorado; teste de ponta a ponta com fake do NetBox |
| R7 | Só provisiona device do cadastro, ativo, com IP primário, platform, Monitorar e credencial SNMP | Validação antes de chamar LibreNMS ou Netdisco; falha vira pendência, não erro silencioso. A credencial é a do próprio device (ADR 0010); o device bloqueado fica `bloqueado` no inventário com o motivo |
| R8 | Remoção do LibreNMS e do Netdisco só pelo portal | Exclusão: cascata imediata, sem carência. Retirada (`decommissioning`): desativa na hora e remove depois de `provision.removal_grace` (decisão de 2026-12-26). Um device do cadastro ausente numa ferramenta, ou apagado do NetBox fora do portal, é recriado pelo ciclo. Única exceção: credencial SNMP trocada no cadastro remove e recadastra o device no LibreNMS (a API não troca a community; perde o histórico dele lá; decisão de 2026-12-17); se o recadastro for recusado, o device fica fora com pendência e o ciclo tenta de novo |
| R9 | Ordem de desempate entre observadores | Leitura direta > especialista do assunto (Netdisco: topologia e VLAN; LibreNMS: estado) > mais recente |
| R10 | Segredos nunca em log, fixture, teste ou Git; no banco, só cifrados (ADR 0009 e 0010) | Tipo `Secret` redigido; credenciais por device em `device_credentials`, cifradas com o id do device e o tipo como dado autenticado; com `config_storage: database`, AES-256-GCM com a chave mestra fora do banco (`/etc/inet-palantir/master.key`), o nome do segredo como dado autenticado, e o valor nunca volta ao portal nem à API; exceção da ADR 0011: a community de cada device no bloco do Palantir no `deployment.yml` do Netdisco (0600), nunca em log nem diff |
| R11 | Falha parcial não derruba o ciclo | Erro por equipamento vira finding `collect_failed`; o ciclo continua |
| R12 | Carga controlada na rede | Concorrência e timeout por equipamento configuráveis; nenhum coletor roda em laço sem intervalo |
| R13 | Coleta direta só com dupla habilitação | Nenhuma conexão de API RouterOS ou SSH sem `collectors.*` ligado **e** `palantir_collect` no device; padrão é `off` |

### 7.1 Comandos SSH permitidos (R1)

| Platform | Comandos |
| --- | --- |
| `huawei-vrp` | `screen-length 0 temporary`, `display interface brief`, `display port vlan`, `display vlan`, `display lldp neighbor brief`, `display eth-trunk`, `display ip interface brief` |
| `zte-zxan` | `terminal length 0`, `show running-config` |
| `zte-titan` | `terminal length 0`, `show running-config`, `show running-config-interface <interface>` |

O executor compara o comando com a lista antes de enviar; qualquer outro texto é recusado com erro e registrado. Comandos de paginação e sintaxe exata devem ser confirmados no laboratório para cada versão de firmware.

## 8. Testes, laboratório e qualidade

### 8.1 Níveis de teste

| Nível | O que cobre | Como |
| --- | --- | --- |
| Parsers | Saídas de RouterOS, Huawei e ZTE viram `Observation` correta | Testes de arquivo-ouro: entrada em `testdata/<fabricante>/*.txt`, saída esperada em `*.golden.json` |
| Normalização | Nomes de interface, mescla de fontes, desempate (R9) | Tabelas de casos em Go |
| Reconciliação | Mudanças automáticas x campos protegidos (R5), idempotência (R3) | Fakes de `IntendedStore`, `Observer` e registradores |
| Caminho de VLAN | Caminho completo, quebrado, sem origem, múltiplas origens, laço | Grafos pequenos montados no teste |
| Banco | Migrações e queries `sqlc` | `testcontainers-go` com PostgreSQL 16 |
| Integração | Clientes NetBox, Netdisco e LibreNMS | Instâncias de laboratório, ativadas por `make test-integration` |
| Ponta a ponta | Cadastro no NetBox de laboratório → provisionamento → reconciliação → portal | Roteiro automatizado no ambiente Docker local (make docker-test) e manual no laboratório |

Metas: parsers e reconciliação com pelo menos 90% de cobertura; toda regra R1 a R13 com teste nomeado `TestR<n>_...`.

### 8.2 Coleta de fixtures

Rodar nos equipamentos de teste, salvar a saída bruta e anonimizar (senhas, comunidades, nomes de cliente) antes de colocar em `testdata/`:

| Fabricante | Origem do fixture |
| --- | --- |
| MikroTik v6 e v7 | Saída JSON da API para os menus da seção 5.1 da concepção (`/interface`, `/interface/bridge/port`, `/interface/bridge/vlan`, `/interface/vlan`, `/ip/neighbor`, `/ip/address`) |
| Huawei | Saída de cada comando da lista 7.1, de pelo menos um modelo antigo e um com YunShan ou V200R022 |
| ZTE | `show running-config` de uma OLT de cada família em uso, com várias ONUs e service-ports, inclusive tradução `user-vlan → vlan` |
| Netdisco e LibreNMS | Respostas JSON reais dos endpoints usados |

### 8.3 Ambiente de laboratório

- **NetBox de laboratório separado do de produção**, restaurado periodicamente a partir de um backup do de produção. Durante o desenvolvimento, o Palantir só escreve no NetBox de laboratório.
- Netdisco e LibreNMS de produção podem ser lidos, inclusive pelo ambiente Docker local, com tokens somente leitura fora do Git (decisão de 2026-11-09). O provisionamento em desenvolvimento roda em `dry-run` ou aponta para devices de teste ou para instâncias de laboratório.
- RouterOS v6 e v7 em CHR (VMs no Proxmox), mais uma RB, um switch Huawei e uma OLT ZTE reais dedicados a testes, com as credenciais de laboratório.

### 8.4 Qualidade e CI

- `make check` roda `gofmt`, `golangci-lint`, `govulncheck`, `gosec` e `go test ./...`; precisa passar antes de qualquer PR.
- O CI (`.github/workflows/ci.yml`, em push na `main` e em todo PR) roda o mesmo que o `make check`, em jobs separados, e mais: confere que `make generate` não muda nada (código do `sqlc` e do `oapi-codegen` em dia), gera o binário com `make build` e roda o `opengrep` com as regras comunitárias de Go e Dockerfile. Toda ferramenta tem versão fixa (no Makefile ou no workflow): uma versão nova não muda o resultado sem um commit.
- No CI, `PALANTIR_REQUIRE_DOCKER=1` faz a falta de Docker reprovar os testes de banco em vez de pulá-los; na máquina do desenvolvedor, sem Docker, eles continuam pulados com aviso.
- Alerta do `gosec` que não procede é marcado na linha com `// #nosec G<regra> -- <justificativa>`: o `gosec` rodado direto não lê `//nolint`, e o `golangci-lint` também respeita o `#nosec`.
- Achado do `opengrep` que não procede leva, na linha anterior, um comentário com a justificativa e outro só com `nosemgrep: <id-da-regra>` (o fim do ID basta, por exemplo `nosemgrep: pgx-sqli`).
- Todo PR descreve o que mudou, como foi testado e qual regra R foi afetada.
- Atualizações de NetBox, Netdisco ou LibreNMS: baixar o novo schema para `docs/apis/`, regenerar clientes e rodar `make test-integration` no laboratório antes de atualizar produção.

## 9. Marcos e tarefas

&#91;embedded content: marcos de desenvolvimento · alinhados ao roadmap da concepção\]

Cada tarefa abaixo é uma branch e um PR. A coluna de aceite é o que você confere antes do merge. A fase 0 da concepção (padronização de campo) corre em paralelo ao M0 e ao M1.

### M0 · Fundação

| ID | Tarefa | Aceite |
| --- | --- | --- |
| M0.1 | Esqueleto do repositório (estrutura 3.1), CI, `CONTRIBUTING.md`, lint | `make check` verde; `palantir --help` lista os subcomandos |
| M0.2 | Configuração e segredos (3.2 e 3.3), validação na inicialização, tipo `Secret`, chaves `collectors.*` desligadas por padrão | `TestR10_...` prova que segredo não aparece em log nem em erro; config vazia resulta em coleta direta desligada |
| M0.3 | Migrações da seção 5 (embutidas no binário), migração do River, queries `sqlc` iniciais | `palantir migrate` funciona em banco vazio; teste com `testcontainers-go` |
| M0.4 | `palantir serve` com `/healthz`, `/readyz`, River e logs JSON | `/readyz` falha quando o banco ou uma fonte está fora |
| M0.5 | Makefile da seção 3.4 com `build`, `package`, `deploy` e `rollback` para o LXC; `palantir setup`, instalador interativo que pergunta o perfil (produção ou testes) e os endereços do NetBox, Netdisco e LibreNMS e gera `config.yaml` e `secrets.yaml` | `make deploy HOST=<lxc-lab>` instala, migra e reinicia; deploy com falha volta sozinho à versão anterior; `setup` gera configuração que passa no `config.Validate` |
| M0.6 | Ambiente Docker local (3.6): Dockerfile, compose, NetBox local, `fakeserver`, `docker-seed` | `make docker-up && make docker-seed` sobe tudo do zero na máquina do desenvolvedor |

### M1 · Fontes

| ID | Tarefa | Aceite |
| --- | --- | --- |
| M1.1 | Cliente NetBox gerado do schema; `IntendedStore` com `Snapshot` e `Apply` | Snapshot do NetBox de laboratório; `TestR2_...` prova que `dry-run` não chama a API |
| M1.2 | `Observer` do Netdisco: devices, portas, VLAN por porta, topologia | Observação de 3 devices de teste confere com a tela do Netdisco |
| M1.3 | `Observer` do LibreNMS: devices, portas, estado, inventário | Idem, conferido com a tela do LibreNMS |
| M1.4 | `normalize`: `CanonicalIfName` e mescla com desempate R9 | Testes de tabela cobrindo todos os casos da seção 4.4 |
| M1.5 | `palantir collect --source netdisco` (e `--source librenms`) imprime a observação normalizada | Saída legível e estável entre execuções |

### M2 · Importação inicial

| ID | Tarefa | Aceite |
| --- | --- | --- |
| M2.1 | Mapeamento observação → objetos NetBox (tabela 3.2 da concepção), Device Types da `devicetype-library`; regras de site, role e device type em `config.yaml` (ADR 0006) | Testes com fixtures para os três fabricantes; device sem regra não é criado e vai para a planilha |
| M2.2 | Planilhas de divergências em CSV: cada conflito resolvido (valor de cada fonte, valor escolhido, regra usada) e cada item não resolvido | Servem para aprimorar as regras até a resolução ser 100% automática; duas execuções iguais geram CSVs iguais |
| M2.3 | `import --apply` grava sem revisão manual: cria e atualiza o que as fontes informam, sem tocar nos campos protegidos (R5); tag `importado-v1` em objeto criado e `link_source` nos cabos | `TestR3_...`: segunda execução não muda nada; `TestR4_...`: nada é apagado; `TestR5_...`: nome, tags e agrupamentos de objeto existente não mudam |
| M2.4 | `id_map` e custom fields `librenms_id` e `netdisco_ip` preenchidos | Cada device importado aponta para o mesmo equipamento nas três ferramentas |
| M2.5 | `palantir netbox-init`: cria no NetBox o cadastro base da importação (choice sets, custom fields, tags, fabricantes, platforms e as roles de `import.roles`), com token de administrador informado na hora; sites e usuário `palantir` manuais (emenda ao ADR 0006) | Num NetBox só com sites e o usuário `palantir`, `netbox-init --apply` seguido de `import --apply` grava sem `import_role_inexistente` nem recusa por custom field ausente |

### M3 · Provisionamento

| ID | Tarefa | Aceite |
| --- | --- | --- |
| M3.1 | Webhook (6.2): HMAC, origem, deduplicação, filtro do usuário de serviço | `TestR6_...` e testes de assinatura inválida e `request_id` repetido |
| M3.2 | `netbox_event` aplica a tabela 3.3 da concepção | Teste de tabela, um caso por linha da 3.3; `TestR7_...` para pré-requisitos |
| M3.3 | `MonitorRegistry` do LibreNMS: `Ensure`, `Disable`, `Remove` com carência | `TestR8_...`; em laboratório, device criado no NetBox aparece no LibreNMS |
| M3.4 | `TopologyRegistry` do Netdisco: discover e remoção. Enlaces manuais ficam só no NetBox (a API do Netdisco 2.117000 não tem rota para eles; decisão de 2026-11-23) | Em laboratório, device novo é descoberto |
| M3.5 | `post_provision_check`, journal no NetBox e aviso no Telegram | Mensagem com contagem de interfaces e divergências |

### M4 · Reconciliação e portal

| ID | Tarefa | Aceite |
| --- | --- | --- |
| M4.1 | `reconcile`: observado x NetBox, mudanças automáticas (R5) e pendências | `TestR5_...`: nenhum campo protegido muda sozinho |
| M4.2 | Portal: autenticação via proxy, páginas de equipamento, pendências e mudanças | Viewer consulta; só approver vê os botões |
| M4.3 | Aprovar e marcar exceção, com gravação no NetBox e auditoria | Aprovação aparece no changelog do NetBox com o usuário de serviço e o nome de quem aprovou no journal |
| M4.4 | Mapa físico pelos cabos do NetBox com estado observado (Cytoscape.js) | NOC confere o mapa de 2 POPs |
| M4.5 | `daily_summary` no Telegram | Resumo com pendências novas, provisionamentos e mudanças |
| M4.7 | Conexões no NetBox: wireless links entre interfaces sem fio, cable bundles por par de devices, retirada (`decommissioning`) da conexão ausente além de `reconcile.link_absence_grace` e devolução quando volta (0.5.2) | `TestR4_RetirarConexaoNaoApaga`; `TestR3_` (conexão que volta não duplica); `TestR11_` (fonte fora não conta ausência); `TestR2_` (dry-run não grava) |
| M4.8 | Cadastro de devices pelo portal: perfis de credencial (com Telnet) editados na gerência e devices que nenhuma fonte vê cadastrados em `/cadastro`, criados pelo ciclo da importação com perfil e tag `monitorar`, editados (só perfil, platform e descrição depois de criados) e retirados para `decommissioning` (0.5.3) | `TestR2_CadastroPeloPortalEmDryRunNaoGrava`; `TestR3_CadastroRepetidoNaoDuplica`; `TestR4_RetirarDeviceNaoApaga`; `TestR5_EdicaoPeloPortalVaiAoNetBox` e `TestR10_CredencialSemSegredoNaoVolta` (os de perfil saíram na M4.16) |
| M4.9 | Sincronizar: ao fim de cada ciclo completo do reconcile, os devices do NetBox prontos (R7) que faltam no LibreNMS ou no Netdisco, e os que o próprio ciclo criou (cujo webhook é ignorado, R6), ganham o `provision_device`; botão Sincronizar no portal (início e gerência, só approver) que roda o ciclo na hora e inclui os devices com pendência de provisionamento | `TestR2_SyncEmDryRunNaoEnvia`; `TestR3_SyncRepetidoNaoDuplica`; `TestR6_SyncProvisionaDeviceCriadoPeloPalantir`; `TestR7_SyncIgnoraDeviceSemPreRequisito`; `TestR11_SyncComFonteForaNaoProvisiona`; `TestR12_SyncRespeitaConcorrencia`; `TestR12_VarreduraAutomaticaPulaPendenciaEProvisionamentoRecente` |
| M4.6 | Divergências da importação no PostgreSQL (ADR 0007): `import_runs` e `import_rows`, também em dry-run, retenção de 30 execuções, CSV exportado do banco | `TestR3_ReimportarCriaNovaExecucaoSemDuplicar`; `TestR9_` com as divergências no banco; CSV do banco igual ao gravado direto; dry-run não grava no NetBox (`TestR2_`) |
| M4.10 | Configurações no banco (ADR 0009): com `config_storage: database`, os grupos sem segredo em `settings` (com histórico), relidos a cada ciclo, e os segredos em `secrets`, cifrados em AES-256-GCM com a chave mestra fora do banco; tela Gerência → Configurações e `GET`/`PUT /api/v1/settings` | `TestR10_ConfiguracaoESegredosDoBanco`; `TestR10_SemChaveMestraNaoInicia`; `TestR10_GruposDoBancoNaoTemSegredo`; `TestR10_ValorTrocadoEntreLinhasFalha`; `TestR2_ModoMudadoNoBancoValeNoProximoCiclo`; `TestR11_ReleituraComFalhaMantemAUltimaValida` |
| M4.11 | Todo device cadastrado chega ao LibreNMS e ao Netdisco: inventário de estado (`device_inventory`), novas tentativas com intervalo crescente até `provision.retry_max` (`provision_retry`), conferência do discover do Netdisco, aviso no Telegram na troca de estado, cadastro com platform obrigatória e Monitorar, página Provisionamento com "Tentar agora" | `TestR7_CadastroExigePlatform`; `TestR7_InventarioMostraOBloqueado`; `TestR12_TentativaAgendadaComIntervalo`; `TestR12_VarreduraAutomaticaPulaExcecaoETentativaAgendada`; `TestProvisionRetryEnfileiraAsVencidas`; `TestInventarioDeProvisionamento` |
| M4.12 | Verificação severa do Netdisco (ADR 0010): presença pela listagem completa (IP canônico e aliases), alias vira `netdisco_ip`, discover adiado ou com erro e device sem portas viram pendência com o log do job | `TestR0_NetdiscoPresencaPelaListagem`, `TestR0_AliasNaoPedeDiscoverSemFim` |
| M4.13 | Cadastro mestre e credenciais por device: `portal_devices` como fonte (origem, exclusão) e `device_credentials` cifradas; cópia única dos perfis para os devices | `TestR10_CredencialDoDeviceCifrada`, `TestR10_CredencialNaoVoltaAoPortal` |
| M4.14 | Provisionamento com a credencial do device; troca de credencial atualiza o LibreNMS | `TestR7_SemCredencialDoDeviceBloqueia` |
| M4.15 | Importação guiada pelo cadastro: cria no NetBox só device do cadastro, adota o criado direto no NetBox, desfaz edição dos campos do portal, recria o apagado fora do portal; descobertos viram `import_device_descoberto` | `TestR0_DescobertoNaoCriaSozinho`, `TestR5_CampoDoPortalDesfeito`, `TestR8_ApagadoForaDoPortalVolta` |
| M4.16 | CRUD de devices no portal: criar, editar (propaga ao NetBox, LibreNMS e Netdisco), excluir em cascata, aprovar descobertos, credenciais; sai a tela de perfis | `TestR4_ExclusaoSoPeloPortal`, `TestR2_ExclusaoEmDryRunNaoGrava`, `TestR5_EdicaoPeloPortalVaiAoNetBox`, `TestR7_MonitorarExigeCredencialSNMP`, `TestR7_AprovarDescobertoExigeCredencialSNMP`, `TestR10_CredencialSemSegredoNaoVolta` |
| M4.17 | Matriz de sincronização: cada device do cadastro × Palantir, NetBox, LibreNMS e Netdisco, com o motivo de cada falta | NOC vê na tela todos os devices iguais nos quatro sistemas; `TestR0_MatrizMostraCadaSistema`, `TestR0_MatrizRetiradoEDeviceApagado` |
| M4.18 | `device_auth` do Netdisco mantido pelo Palantir (ADR 0011): bloco delimitado no `deployment.yml`, uma entrada por device do cadastro com a community dele, gravado por SSH com a chave do host fixada, reinício do backend com intervalo mínimo, discover só depois da entrada no arquivo | `TestR2_DeviceAuthEmDryRunNaoGrava`, `TestR3_SemMudancaNaoReinicia`, `TestR8_ExclusaoTiraAEntradaDoNetdisco`, `TestR10_ComunidadeNaoVaiAoLogNemAoDiff`, `TestR12_TimeoutDoSSH` |

### M5 · Coletores (depois da 1.0)

Adiadas para depois da 1.0 pela [ADR 0008](adr/0008-escopo-1.0-so-snmp.md): até lá, só o que o Netdisco e o LibreNMS coletam por SNMP.

| ID | Tarefa | Aceite |
| --- | --- | --- |
| M5.1 | Seletor de coleta direta (3.7) e `sshexec` com lista permitida por platform (7.1) | `TestR13_...`: sem a dupla habilitação nenhuma conexão é aberta; `TestR1_...`: comando fora da lista é recusado antes de sair |
| M5.2 | Coletor RouterOS v6 e v7: bridge VLAN, PVID, vizinhos, PPPoE server | Testes de arquivo-ouro com fixtures v6 e v7 |
| M5.3 | Coletor Huawei: parsers da lista 7.1 | Arquivo-ouro de um modelo antigo e um novo |
| M5.4 | Coletor ZTE: parsers ZXAN e TITAN, service-ports por PON e tradução de VLAN | Arquivo-ouro das famílias em uso |
| M5.5 | Concorrência, timeout, falha parcial e indicador de cobertura no portal | `TestR11_...` e `TestR12_...` com coletor lento e coletor com erro; cada device mostra `snmp`, `snmp + api` ou `snmp + ssh` |

### M6 · Caminhos de VLAN e documentação

| ID | Tarefa | Aceite |
| --- | --- | --- |
| M6.1 | `vlanpath` com dados SNMP: origens gateway (interface de VLAN com IP observada) e declarada na configuração (PPPoE, DHCP, upstream), percurso em largura pelos enlaces observados, `partial` com o motivo onde o SNMP não informa a VLAN (ADR 0008) | Grafos de teste: completo, quebrado, sem origem, múltiplas origens, laço |
| M6.2 | Findings de VLAN detectáveis por SNMP: VLAN não permitida do outro lado do enlace, nativa diferente nas duas pontas, VLAN sem origem, múltiplas origens, laço | Um teste por tipo de inconsistência |
| M6.3 | Páginas de VLAN, mapa de VLAN e da topologia L2 (conexões); exportação Graphviz e draw.io | Caminho de uma VLAN conhecida conferido pelo NOC |
| M6.4 | Histórico observado exportado em YAML para repositório Git | Diff entre dois ciclos mostra a mudança de forma legível |
| M6.5 | Endurecimento: retenção, backup, runbook de operação | Runbook revisado; restauração de backup testada |

## 10. Guia do repositório (`CONTRIBUTING.md`)

O guia do repositório vive em `CONTRIBUTING.md`, na raiz. Ele é curto de propósito: regras R0–R13, fluxo de trabalho, versionamento e comandos; o detalhe fica em `docs/`. Mudanças nas regras são feitas nos dois lugares no mesmo commit.

Cada marco concluído deve atualizar a seção correspondente deste documento, para que o `docs/desenvolvimento.md` do repositório e este documento continuem iguais.
