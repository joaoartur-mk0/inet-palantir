# Changelog

Todas as mudanças relevantes do INET Palantir ficam registradas aqui.

O formato segue o [Keep a Changelog](https://keepachangelog.com/pt-BR/1.1.0/) e o
projeto usa [Versionamento Semântico](https://semver.org/lang/pt-BR/). O roadmap
de versões está em [docs/roadmap.md](docs/roadmap.md).

Categorias, conforme o tipo do commit:

- **Funcionalidades** (`feat`)
- **Correções** (`fix`)
- **Refatorações** (`refactor`)
- **Outros** (`docs`, `build`, `test`, `chore`), quando relevante

Cada entrada cita a tarefa da seção 9 de `docs/desenvolvimento.md` (ex.: `M1.4`).

## [Não lançado]

### Novidades

- `device_auth` do Netdisco mantido pelo Palantir (M4.18, ADR 0011): com
  `netdisco.device_auth`, o job `netdisco_auth` grava por SSH, num bloco
  delimitado do `deployment.yml`, a community SNMP de cada device do cadastro
  e reinicia o backend (só quando muda, com intervalo mínimo e `Mode`); o
  discover espera a entrada valer, e a Sincronização mostra a situação.
  Migração 00017. Exceção da R10 para o arquivo do Netdisco (0600).

- Credenciais por device (M4.13, ADR 0010): migração 00016 com a origem e a
  exclusão do cadastro e a tabela `device_credentials`, cada tipo cifrado com
  a chave mestra e o device e o tipo como dado autenticado; segredo em branco
  mantém o guardado; cópia única dos perfis para os devices que os usam; a
  rotação da chave mestra recifra também as credenciais.
- Provisionamento com a credencial do próprio device (M4.14): o LibreNMS
  recebe a SNMP do cadastro do device, e não mais a do perfil; sem ela, o
  device fica bloqueado no LibreNMS com o motivo. A chave mestra passa a ser
  obrigatória para o `serve` (o ambiente local a gera em `.local/`).
- O ciclo só cria no NetBox device do cadastro do Palantir (M4.15, R0): o
  que só o LibreNMS ou o Netdisco veem vira a pendência
  `import_device_descoberto`, e a aprovação no portal o põe no cadastro.
- O cadastro acompanha o NetBox a cada ciclo completo (M4.15, R0, R8):
  device criado direto no NetBox é adotado (origem `netbox`, Monitorar pela
  tag `monitorar`); o declarado é ligado ao device de mesmo IP; o do
  cadastro apagado fora do portal volta a ser declarado e é recriado, sem
  remoção no LibreNMS nem no Netdisco. Sem IP primário ou com IP de outro
  cadastro vira pendência; uma leitura que some com muitos devices de uma
  vez não desliga nada.
- Campos do portal valem sobre o NetBox (M4.15, ADR 0010, R5): nome, IP de
  gerência, platform, site, role, modelo, descrição, status e a tag
  `monitorar` de um device do cadastro voltam ao valor do cadastro quando
  editados direto no NetBox, com journal; o cadastro toma os valores do
  NetBox como ponto de partida uma vez (`owned_at`), e o observado deixa de
  trocar platform, modelo e IP primário desses devices. O snapshot do
  NetBox passa a ler a descrição do device.
- Exclusão de device pelo portal, em cascata (M4.16, ADR 0010, R4): com o
  nome do device digitado, o Palantir o tira na hora do LibreNMS e do
  Netdisco e depois o apaga do NetBox (a única exclusão que ele faz), com
  as credenciais; o que falhar o reconcile termina, e enquanto isso o
  device não volta a ser provisionado nem adotado.
- Cadastro com credenciais por device e edição completa (M4.16, ADR 0010):
  o formulário traz SNMP, SSH, Telnet e RouterOS do próprio device, no lugar
  do perfil, e a lista mostra o que cada um tem guardado, sem segredo; com
  Monitorar, a SNMP é obrigatória (R7). Num device já criado, todo campo do
  portal muda pelo cadastro e vai na hora ao NetBox, com journal, e o
  provisionamento entra na fila. A aprovação de um descoberto pede a
  comunidade SNMP dele (portal e `snmp_community` na API).
- Matriz de sincronização (M4.17, R0): a página `/sincronizacao` e
  `GET /api/v1/sync-matrix` mostram cada device do cadastro no Palantir, no
  NetBox, no LibreNMS e no Netdisco, com o motivo de cada diferença, e os
  devices do NetBox fora do cadastro.
- Credencial SNMP trocada no cadastro recadastra o device no LibreNMS
  (remove e cadastra de novo com a nova, só quando o valor muda de fato).

### Correções

- Formação dos enlaces e mapa da topologia (M4.4, M4.7): a porta remota vazia
  ou com nome que o vizinho não tem é completada pelo outro lado, e os dois
  relatos do mesmo cabo viram um enlace só (antes ficavam dois em "dúvida" e
  nunca viravam cabo); esse lado também confirma o cabo existente, que não é
  mais retirado por ausência; cada porta física fica com um enlace (o
  confirmado pelos dois lados, ou divergência na planilha); cabo do NetBox
  visto por um lado só fica `ok`; enlaces de VLAN, VPLS e túnel saem do mapa.

- Verificação severa do Netdisco (M4.12, ADR 0010): a presença nas
  ferramentas vem da listagem completa, e não só dos devices lidos no ciclo;
  um IP que o Netdisco conhece como alias grava o IP canônico como
  `netdisco_ip` em vez de pedir `discover` sem fim; alias de outro device do
  NetBox (`provision_netdisco_ip_de_outro_device`) e device descoberto sem
  portas (`provision_netdisco_sem_portas`) ficam `bloqueado` com pendência.

### Outros

- ADR 0010: o Palantir passa a ser a gerência principal, com a regra
  primária R0 (Palantir, NetBox, LibreNMS e Netdisco sempre sincronizados) e
  R4, R5, R7, R8 e R10 reescritas.
- Sai a tela de perfis de credencial da gerência (M4.16, ADR 0010): as
  credenciais são de cada device, no cadastro. Os perfis que ainda estão no
  `secrets.yaml` continuam sendo copiados uma vez para os devices que os
  usam.
- README reescrito para quem chega ao projeto (problema, telas, decisões e
  limites), com versão em inglês; o resumo de cada versão fica só aqui.
  Documentação alinhada à ADR 0010: regras R0 a R13, papel do NetBox,
  permissão `delete` em device para a exclusão pelo portal e pacotes
  `internal/reconcile` e `internal/collectors` como reservados.
- R8 esclarecida: o device retirado pelo portal mantém a carência
  (`provision.removal_grace`) antes de sair do LibreNMS e do Netdisco; a
  exclusão remove na hora. O comportamento não muda.

## [0.5.5] - 2026-12-14

Configurações no banco, provisionamento garantido, Sincronizar, caminhos de
VLAN e identidade visual do portal.

### Funcionalidades

- Configurações no banco (M4.10, ADR 0009): com `config_storage: database`
  (o padrão segue `file`; o `palantir setup` de produção grava `database`),
  os grupos sem segredo ficam na tabela `settings`, com histórico, e valem no
  ciclo seguinte; os segredos ficam em `secrets`, cifrados em AES-256-GCM com
  a chave mestra fora do banco (R10). Gerência → Configurações edita os
  grupos, e `GET`/`PUT /api/v1/settings` fazem o mesmo pela API.
- Provisionamento garantido (M4.11): o inventário `device_inventory` guarda o
  estado de cada device do NetBox no LibreNMS e no Netdisco; o que falhou ou
  ficou aguardando é tentado de novo sozinho (5 min, 15 min, 1 h, até
  `provision.retry_max`), o Netdisco é conferido de verdade (discover que
  termina sem conhecer o device vira pendência) e a troca para ou de
  `falhou`/`bloqueado` avisa no Telegram. O cadastro pelo portal exige a
  platform e declara Monitorar (migração 00015); a página Provisionamento
  mostra o inventário e tem "Tentar agora" para o approver.

- Sincronizar (M4.9): todo ciclo do reconcile leva ao LibreNMS e ao Netdisco
  os devices do NetBox prontos (R7) que faltam numa das ferramentas e os que
  o próprio ciclo criou, cujo webhook é ignorado (R6) e que antes nunca eram
  provisionados. Botão Sincronizar no portal (início e gerência, approver)
  roda o ciclo na hora e tenta de novo também os devices com pendência de
  provisionamento. O resumo da execução mostra o que faltava e o que entrou
  na fila.

- Caminhos de VLAN a partir dos dados SNMP (`internal/vlanpath`): origem pelo
  IP em interface de VLAN ou declarada em `vlanpath.origins`, saltos pelos
  links que carregam a VLAN e status `complete`, `partial`, `broken`,
  `multi_origin` ou `no_origin`. Todo ciclo completo grava os caminhos em
  `vlan_paths` (migração 00011) e o comando `palantir vlanpath` os imprime
  (M6.1).
- Findings de VLAN detectáveis por SNMP: VLAN não permitida do outro lado do
  enlace e nativa diferente nas duas pontas (warning), VLAN sem origem (info),
  múltiplas origens (warning) e laço (info). Abertos e fechados a cada ciclo
  completo, aparecem nas pendências do portal e no resumo diário (M6.2).
- Portal de VLANs: `/vlans` com filtro por status e busca, `/vlans/{id}` com
  origens, mapa do caminho, saltos e findings, VLANs na página do equipamento
  e API `GET /api/v1/vlans` e `/api/v1/vlans/{group}/{id}/path`. O mapa físico
  ganha "todos os POPs" e o destaque de uma VLAN (`/mapa?vlan=N`), com as
  VLANs de cada enlace na foto da topologia. Exportação da topologia e do
  caminho de uma VLAN em DOT (Graphviz) e draw.io, pelo portal
  (`/export/...`) e pelo novo comando `palantir export` (M6.3).
- Identidade visual do portal pelo manual da marca INET: paleta institucional,
  fonte Poppins embutida, cabeçalho com a assinatura INET e temas claro e
  anoitecer (segue o sistema; a escolha fica no navegador). A tela de
  topologia ganha filtros por role e por estado, busca, devices agrupados pela
  role do NetBox, zoom flutuante e painel de inspeção de devices e enlaces;
  as demais páginas ganham cartões, indicadores e selos de estado (M6.3).
- Mapa: cada caixa mostra o nome e o IP de gerência do device, e a busca
  também acha pelo IP. O painel de inspeção do device ganha IP, MAC do chassi
  (do Netdisco), fabricante, role, modelo, as VLANs (com link para o caminho)
  e a tabela de interfaces, servidos pela nova rota
  `GET /api/v1/map/device`. A foto da topologia passa a guardar esses dados
  (M6.3).

### Correções

- Enlaces: o vizinho LLDP passa a ser achado também pelo IP (de gerência ou
  de interface) e pelo MAC do chassi anunciados, e não só pelo nome: resolve
  OLTs que anunciam o sysName padrão. O vizinho que mesmo assim não leva a
  nenhum device, ou cuja porta anunciada não existe, vira pendência
  (`import_vizinho_desconhecido`, `import_porta_do_vizinho_inexistente`) em
  vez de sumir do mapa e da planilha sem aviso (M2.3, M4.4).
- Toolchain fixado em go1.26.12 e `golang.org/x/net` em v0.64.0 (correção
  da GO-2026-7037, GO-2026-7039, GO-2026-7049, GO-2026-7051 e GO-2026-7052).

### Outros

- Escopo até a 1.0 só com SNMP (ADR 0008): a 0.6 passa a ser "Topologia e
  VLANs (SNMP)" (M6.1–M6.4) e a coleta direta (M5.1–M5.5: API RouterOS, SSH,
  Telnet) fica para depois da 1.0.

## [0.5.4] - 2026-12-07

IP de gerência sempre como primário.

### Correções

- IP de gerência sem interface (M4.8): o IP do SNMP é sempre o primário.
  Quando nenhuma fonte o informa numa interface (OLT com gerência fora de
  banda, IP público), ele vai para a interface do device onde o NetBox já o
  tem ou para a interface virtual `mgmt`, em vez de virar o não resolvido
  `import_ip_gerencia_sem_interface`. Continua não resolvido só quando o
  IP é de outro device (R5, R9).

## [0.5.3] - 2026-12-07

Cadastro de devices e de perfis de credencial pelo portal.

### Funcionalidades

- Perfis de credencial pelo portal (M4.8): a gerência lista os perfis
  (sem segredo) e cria ou edita um perfil, com validação da configuração
  inteira antes de gravar e reinício do serviço; perfis ganham o bloco
  `telnet` (guardado para a coleta da 0.6).
- Cadastro de devices pelo portal (M4.8): `/cadastro` registra devices
  que nenhuma fonte vê (IP, perfil e, opcionais, nome, platform, site,
  role, modelo e descrição; migração 00010). O device nasce no NetBox
  pelo ciclo da importação, com o perfil, a tag `monitorar` e o IP como
  primário; depois de criado, só perfil, platform e descrição mudam pelo
  portal, e retirar o passa a `decommissioning` (R4, R5). Em dry-run
  nada é gravado (R2).

## [0.5.2] - 2026-12-02

Conexões entre os devices no NetBox: wireless links, cable bundles e
retirada das conexões que somem.

### Funcionalidades

- Conexões no NetBox (M4.7): enlace sem fio visto pelos dois lados vira
  wireless link; os cabos entre o mesmo par de devices entram num cable
  bundle "A ↔ B"; uma conexão (cabo ou wireless link) não vista além de
  `reconcile.link_absence_grace` (padrão 24 h) passa para
  `decommissioning`, e volta para `connected` quando reaparece. Nada é
  apagado (R4); só conta ausência em ciclo completo, com todas as fontes
  e devices lidos sem falha que informam vizinhos (R11). Sem permissão do
  token em wireless link ou cable bundle, o ciclo segue sem eles. Mapa
  físico mostra wireless links e conexões retiradas.

## [0.5.1] - 2026-12-02

Login próprio do portal, opcional, para acessar o portal direto pelo IP
enquanto o proxy reverso não estiver em produção.

### Funcionalidades

- Login próprio do portal, opcional (M4.2): com `portal.auth.mode: basic`
  o Palantir pede usuário e senha (HTTP Basic) contra o hash bcrypt de
  `portal_users` no `secrets.yaml`, para acesso direto pelo IP sem proxy;
  `palantir secret set-user <nome>` cria ou troca o usuário. Cabeçalho do
  proxy ignorado nesse modo, `portal.sources` mantido e bloqueio de 5
  minutos depois de 5 senhas erradas por IP. O modo `proxy` continua o
  padrão (R10, R12).

## [0.5.0] - 2026-12-01

Reconciliação e portal: o ciclo observado x NetBox roda sozinho a cada 2
minutos e depois de cada evento, com as divergências no PostgreSQL. O
portal, atrás do proxy do NOC, mostra execuções, pendências, mudanças,
equipamentos e o mapa físico de cada POP; o approver aprova devices novos,
marca exceções, repete provisionamentos, testa as fontes e troca
credenciais. Um resumo diário vai ao Telegram.

### Funcionalidades

- Mapa físico (M4.4): cada ciclo completo grava a foto da topologia
  (cabos do NetBox, enlaces observados e estado das portas), e a página
  `/mapa` e o `GET /api/v1/map` mostram cada POP com o estado de cada
  enlace (ok, sem enlace observado, porta down, enlace sem cabo, visto por
  um lado só) e os vizinhos de outros POPs. Cytoscape.js 3.35.0 (MIT)
  embutido, sem CDN (R4).
- Resumo diário (M4.5): o job `daily_summary` manda todo dia, no horário
  de `schedules.daily_summary` (fuso do LXC), as pendências novas das
  últimas 24 horas, as decisões, o provisionamento, as mudanças por gatilho
  e modo e os findings abertos, com o link do portal. Único por dia; o
  envio segue `telegram.mode`. `palantir summary [--send]` mostra e envia
  o mesmo resumo (R3, R10).
- Decisões sobre pendências no portal (M4.3): approver aprova um device
  novo sem site ou sem role escolhendo os dois da lista do NetBox, e o
  Palantir o cria na hora em `modes.approve_pending` (padrão dry-run), com
  registro no journal do device de quem aprovou; a escolha fica em
  `import_overrides` e vale só na criação (R5). Qualquer pendência aberta
  vira exceção e pode ser reaberta; `provision_failed` pode ser repetido.
  Também por `POST /api/v1/pending/{id}/approve|exception|reopen|retry`
  (R2, R3, R4, R10).
- Portal (M4.2): páginas servidas pelo `serve` (html/template e htmx
  embutido) com o estado dos jobs, execuções e linhas, pendências, mudanças
  e consulta por equipamento, mais `GET /api/v1/status` e
  `GET /api/v1/pending`. Autenticação pelo proxy reverso: usuário em
  `portal.auth.user_header`, aceito só de `trusted_proxies`, origem limitada
  a `portal.sources` e papel approver para `portal.auth.approver_users`.
  Área de gerência (approver, com token CSRF): teste de conexão com as
  fontes, reconcile manual (também `POST /api/v1/run/reconcile`) e troca de
  credenciais do `secrets.yaml` com a validação do `palantir secret set` e
  reinício automático; o valor nunca vai para log nem resposta (R10). No
  LXC, o `secrets.yaml` passa para `/var/lib/inet-palantir/secrets/`, com
  symlink em `/etc/inet-palantir/`.
- Execuções da importação no PostgreSQL (ADR 0007): cada `palantir import`,
  também em dry-run, grava a execução em `import_runs` e as linhas das
  planilhas em `import_rows`, numa transação; os CSVs continuam e
  `palantir import report [--run N]` os refaz do banco, iguais byte a byte;
  ficam as últimas `import.retention_runs` execuções (padrão 30) (M4.6, R2,
  R9).
- Reconcile (M4.1): `palantir reconcile` e o job `reconcile` do `serve`, a
  cada `schedules.reconcile` (padrão 2 min) e 2 minutos depois de cada evento
  do NetBox, rodam o ciclo da importação no modo `modes.reconcile` (padrão
  `dry-run`), um por vez (trava compartilhada com o `import`), com prazo
  `reconcile.job_timeout` e o gatilho gravado em `import_runs.trigger`;
  execuções automáticas repetidas não gravam as linhas de novo, a retenção
  conta por gatilho e um evento durante um ciclo ganha acompanhamento
  (M4.1, R2, R3, R5, R12).

### Outros

- Testes de banco tentam de novo quando o reaper do testcontainers do pacote
  anterior ainda está saindo (M4.6).

## [0.4.0] - 2026-11-30

Provisionamento: o NetBox passa a comandar o LibreNMS e o Netdisco. Cada
evento de device recebido pelo webhook do NetBox cadastra, desativa ou
remove o device nas duas ferramentas pela tabela 3.3, com carência antes de
remover (R8), conferência 30 minutos depois do cadastro e pendências para o
que não fecha sozinho. Entra também o CI completo, com versões fixas.
Tarefas M3.1–M3.5 e M0.1.

### Funcionalidades

- Webhook do NetBox em `POST /api/v1/webhooks/netbox`: origem em
  `netbox.webhook_sources`, assinatura HMAC-SHA512, deduplicação por evento
  e enfileiramento de `netbox_event` na mesma transação do registro; eventos
  do usuário de serviço ficam registrados e não são enfileirados (M3.1, R6).
- `trusted_proxies`: só o proxy reverso local define a origem pelo
  `X-Forwarded-For` (M3.1).
- Tabela 3.3 em `provision.Decide` e jobs `netbox_event`, `provision_device`
  (espera de 30 s que junta eventos do mesmo device) e `remove_device`
  (após `provision.removal_grace`, padrão 7 dias); device sem os
  pré-requisitos vira a pendência `provision_blocked`; toda ação vai para
  `provisioning_log`, também em dry-run (M3.2, R7, R8).
- `MonitorRegistry` do LibreNMS: acha o device pelo `librenms_id` ou pelo
  IP, cadastra (`add_device` sem `force_add`, com o nome do NetBox e o site
  como localização), desativa, reativa e remove; a community nunca aparece
  em erro (M3.3, R2, R10).
- `TopologyRegistry` do Netdisco: `discover` e `delete` pela fila de jobs,
  com a mesma renovação de chave da leitura; enlaces manuais ficam só no
  NetBox, porque a API do Netdisco não tem rota para eles (M3.4, R2).
- O `serve` liga o provisionamento com `modes.provision`; com o banco fora,
  sobe assim mesmo e inicia os jobs quando o banco voltar (M3.2).
- `netdisco_cli_username` e `netdisco_cli_password`: usuário de login dos
  comandos manuais, para não derrubar a chave do `serve` (M3.4).
- `post_provision_check`, 30 minutos depois do cadastro: interfaces no
  LibreNMS e no Netdisco, status do `discover` e divergências entre as
  fontes, no journal do device e no Telegram (M3.5).
- Notificador do Telegram pela Bot API, com o token fora de qualquer erro,
  e modo `log`, padrão; recebe o `Mode` e não envia em dry-run (M3.5, R2,
  R10).
- Carência pelo marco de saída (`decommission`, `restore`, `removed` em
  `provisioning_log`, por modo): um device que volta e sai de novo espera
  a carência inteira; a remoção do Netdisco é conferida 30 minutos depois
  (M3.2, R8).
- Conferência de dono antes de desativar ou remover: um device do
  LibreNMS ou um IP que já é de outro device do NetBox não é tocado; um
  `librenms_id` conhecido nunca cai para a busca pelo IP (M3.2, M3.3).
- Pendências do provisionamento: `provision_blocked`, `provision_ip_changed`,
  `provision_disable_failed`, `provision_remove_failed`,
  `provision_librenms_orphan` e `provision_failed`; nada resolvido em
  silêncio (M3.2, R9).
- Fila `provision` com `provision.concurrency` e `provision.job_timeout`;
  um job por device ao mesmo tempo (trava consultiva); remoção e
  provisionamento nunca descartados ao fim das tentativas (M3.2, R12).
- Evento de IP no IPAM provisiona o device dono do IP; device sem nome no
  NetBox não é provisionado (M3.1, M3.2).
- Troca de IP pendente é conferida de novo de hora em hora, sem esperar
  outro evento do NetBox, até a pendência fechar (M3.2, R9, R12).

### Outros

- CI fundido com a seção 8.4: gofmt, golangci-lint, govulncheck, gosec,
  testes com PostgreSQL 16 (falham sem Docker no CI, em vez de pulados),
  código gerado em dia, build e opengrep, todos com versão fixa; `make
  check` ganha o `gosec`, e os falsos positivos dele são justificados com
  `#nosec` (M0.1).
- `Dockerfile` com as imagens base fixadas por digest; achados do opengrep
  que não procedem justificados com `nosemgrep` (M0.1).
- ADR 0007: as divergências da importação vão para o PostgreSQL na 0.5
  (tarefa M4.6); nada muda no comportamento da 0.4.
- Seed local e permissões do LXC: `add` em journal entry para o usuário
  `palantir` (M3.5).
- Ambiente local: `make docker-base` cria o webhook e a event rule do
  Palantir no NetBox local (`netbox-webhook.sh`); os fakes simulam as
  gravações do LibreNMS e do Netdisco (`/_fake/writes`); `make docker-test`
  exercita webhook → `provision_device` → `provisioning_log` pelo NetBox
  real, em dry-run ou, contra os fakes, em apply. Com `env: local`,
  `modes.provision: apply` só é aceito contra os fakes (M3.2).
- Migração 00003: `webhook_events` deduplica por `(request_id, model,
  object_id, event)`, pois o `request_id` do NetBox é da requisição (M3.1).
- Migração 00004: índice `provisioning_log (netbox_id, target, id)` (M3.2).
- `id_map` com a mesma chave na importação e no provisionamento
  (`store.DeviceIDMapKey`): segue o `netbox_id`, e um nome repetido ganha
  chave própria (M2.4, M3.2).
- Caddy de exemplo deixa o webhook fora da autenticação básica; passo
  manual do webhook e da event rule em `docs/operacao/deploy-lxc.md` (M3.1).

## [0.3.0] - 2026-11-23

Importação inicial: o Palantir lê o Netdisco e o LibreNMS, resolve os
conflitos e cadastra no NetBox sozinho, sem revisão manual (ADR 0006), com
planilhas de divergências para afinar as regras. Primeira versão que vale
instalar: pacote, deploy e rollback no LXC, instalador e comandos de
gerência. Tarefas M2.1–M2.5 e M0.5.

### Funcionalidades

- `palantir import`: lê o Netdisco e o LibreNMS, resolve os conflitos (R9) e
  cadastra no NetBox, sem revisão manual, devices, interfaces, VLANs nas
  portas, IPs, IP primário e cabos; dry-run por padrão, gravação com
  `--apply` (ADR 0006; M2.1, M2.3).
- Regras de site e role em `import.sites` e `import.roles`; device sem regra
  não é criado e vai para a planilha de não resolvidos (M2.1).
- Device type mínimo, fabricante e platform criados sob demanda; tipo de
  interface deduzido do IF-MIB, do nome e da velocidade (M2.1).
- VLAN global, uma por VID, N:N com devices pelas portas; VLAN que some da
  porta sai da porta, e o objeto fica (R4) (M2.3).
- Tag `porta-inativa` pelo estado operacional da porta, a única tag que o
  Palantir altera; `enabled` pelo estado administrativo (M2.3).
- Planilhas CSV de divergências por tipo de objeto, com o valor de cada fonte,
  o do NetBox, o escolhido e a regra (M2.2).
- `id_map`, `pending_items` (itens não resolvidos, fechados quando somem) e
  finding `collect_failed` gravados pelo `import --apply` (M2.4, R11).
- `IntendedStore.Apply` grava um `model.Plan` com criação e atualização em
  ordem de dependência, isolando falhas por objeto; só POST e PATCH (R4).
- `palantir setup`: instalador interativo com perfil de produção ou de testes;
  tokens sem eco ou por variável de ambiente; configuração validada antes de
  ser gravada (M0.5).
- `palantir secret list` e `palantir secret set <chave>`: troca um segredo
  pedido sem eco, valida e grava mantendo comentários, dono e permissão;
  nunca exibe valores (M0.5, R10).
- `palantir netbox-init`: cria no NetBox o cadastro base da importação
  (custom fields, tags, fabricantes, platforms e as roles de `import.roles`)
  com um token de administrador informado na hora (também na simulação)
  e nunca gravado; só
  cria, e sites e o usuário `palantir` continuam manuais (M2.5, emenda ao
  ADR 0006).
- `palantir check`: leitura autenticada leve no NetBox, no Netdisco e no
  LibreNMS, com o motivo de cada falha (credencial recusada, URL, rede) (M0.5).
- Netdisco com `netdisco.auth: login`: usuário e senha de leitura; a chave é
  obtida em `POST /login`, guardada só em memória e renovada uma vez quando
  expira; senha recusada não é tentada de novo (M0.5, R10, R12).
- `palantir import` mostra a causa de cada objeto recusado pelo NetBox,
  inclusive erros de validação aninhados, e resume as falhas em cascata
  numa contagem por objeto de origem (M2.3).
- `import.sites[].subnets` aceita IP sozinho (vale `/32`), e a mensagem de
  sub-rede inválida diz o formato esperado (M2.1).
- `make package`, `make deploy HOST=` e `make rollback HOST=`, com
  `deploy/lxc/` (unit systemd, `install.sh`, `update.sh` com volta
  automática se o `/readyz` falhar, `rollback.sh` e exemplo do Caddy) (M0.5).

### Outros

- ADR 0006: documentação automática; a R5 passa a ser a lista de campos
  protegidos (nome, tags e agrupamentos) e o observado vence no resto.
- Referência de todos os alvos do `make` e comandos do `palantir` em
  `docs/operacao/comandos.md`; deploy no LXC em `docs/operacao/deploy-lxc.md`.
- Seed do NetBox local: permissão de criar e alterar (sem excluir) para o
  usuário `palantir` e a tag `porta-inativa`; `make docker-test` exercita a
  importação (dry-run, apply e reaplicação sem mudanças).
- Ambiente local: `make docker-up` já cria o cadastro base e o token do
  usuário `palantir` no NetBox local (`seed/base.py`, alvo `docker-base`);
  `docker-seed` fica só com os exemplos. O cadastro base local é criado
  pelo próprio `palantir netbox-init`, com um token de administrador de uso
  único; `seed/base.py` cria só o usuário `palantir` e as permissões.
  Novos alvos `docker-secret KEY=` e `docker-palantir ARGS=`: trocar token
  ou importar device novo sem reset.

## [0.2.0] - 2026-11-11

Visão observada: leitura do Netdisco, do LibreNMS e do NetBox, mesclada num
modelo único com a origem de cada dado e as divergências (R9). Só leitura:
nada é gravado nas ferramentas. Tarefas M1.1–M1.5.

### Funcionalidades

- Tipos normalizados em `internal/model` (device, interface, enlace, VLAN,
  IP, observação, estado pretendido e visão mesclada) (M1.4).
- `normalize.CanonicalIfName` por platform (Huawei, RouterOS, ZTE ZXAN e
  TITAN, Datacom DmOS), `normalize.DeviceKey` e `normalize.Platform`, que
  deduz a platform do NetBox pelo que a fonte informa (M1.4).
- `normalize.Merge`: mescla as observações com desempate R9 por campo,
  origem de cada dado e registro de toda divergência. A identidade do device
  é o IP de gerência (mesmo IP em qualquer fonte é o mesmo device); portas do
  Netdisco identificadas só pelo `ifIndex` são casadas pelo número (M1.4, R9).
- Cliente e `Observer` do Netdisco: devices, portas, vizinhos, VLAN por porta,
  VLANs, IPs e módulos, só leitura (M1.2).
- Cliente e `Observer` do LibreNMS: devices, portas com estado e VLANs,
  enlaces LLDP/CDP, IPs, hierarquia de portas e inventário, só leitura (M1.3).
- Concorrência e timeout por ferramenta (`netbox`, `netdisco` e `librenms`:
  `concurrency` e `timeout`) e prazo por device nos observadores; falha num
  device vira `Failure` sem interromper a leitura dos demais (R11, R12).
- `/readyz` confere o NetBox, o Netdisco e o LibreNMS com leitura autenticada
  (`/api/status/`, `/api/v1/statistics` e `/api/v0/ping`), com cache de 10 s.
  As ferramentas são informativas (`optional`): só banco e migrações deixam o
  serviço não pronto, para o deploy não reverter por ferramenta fora;
  `?strict=1` exige tudo.
- Fakes do Netdisco e do LibreNMS servem os fixtures nas rotas reais, só
  leitura, nos testes e no ambiente local.
- Cliente do NetBox gerado com `oapi-codegen`, filtrado para as rotas usadas;
  `IntendedStore.Snapshot` lê devices, interfaces, cabos, IPs e VLANs, e
  `Apply` grava só os campos automáticos, um PATCH por device, nada em
  dry-run e nunca DELETE ou PUT (M1.1, R2, R3, R4, R5). A versão de firmware
  vai para o custom field `firmware_version` do device.
- `palantir collect`: observação normalizada do Netdisco, do LibreNMS (cada
  um ou mesclados, com divergências) ou do estado pretendido do NetBox, em
  texto ou JSON, por device; só leitura (M1.5).
- Migração 00002: `findings` e `pending_items` guardam histórico; só um item
  aberto por `(kind, object_key)` (R3).

### Outros

- Fixtures anonimizados do Netdisco e do LibreNMS em `testdata/`, gerados por
  `make fixtures` (`tools/anonymize`) e conferidos a cada `make test` (R10).
- Perfil `make docker-up-lab`, que lê o Netdisco e o LibreNMS de
  `.local/config.lab.yaml` (fora do Git), mantendo o `config.yaml` versionado
  apontado para os fakes.
- `make docker-seed` cria o token v2 do usuário `palantir` no NetBox local e a
  permissão de leitura dele; seed com fabricante Datacom, platform
  `datacom-dmos`, o device `SW-CENTRO-02`, VLANs, um cabo e o custom field
  `firmware_version`.
- Toolchain fixado em go1.26.11 (correção da GO-2026-6859 no `net/http`).
- `make test` roda um pacote por vez, sem os timeouts do Podman rootless.
- `palantir migrate` lê só o `database_url`; erro de uso sai com código 2; um
  segundo documento YAML na configuração é erro.

### Correções

- Anonimizador: nomes de interface livres, OIDs, IPv6 e MACs com hífen ou
  ponto em texto livre.

## [0.1.0] - 2026-11-09

Fundação: binário, configuração, banco, `serve` e ambiente local. Tarefas
M0.1–M0.4 e M0.6; CI adiado para versão futura.

### Funcionalidades

- Binário `palantir` com subcomandos, `--help` e `--version` com versão e
  commit embutidos no build (M0.1).
- Leitura e validação de `config.yaml` e `secrets.yaml` com padrões seguros
  (simulação em todos os fluxos, coleta direta desligada, Telegram no log),
  campos desconhecidos recusados e `secrets.yaml` exigindo permissão 0600 (M0.2).
- Tipo `config.Secret`, que nunca revela o valor em `fmt`, `slog`, JSON, YAML
  ou mensagens de erro (M0.2, R10).
- `palantir migrate`: migrações do River e do Palantir (goose, embutidas no
  binário) com lock consultivo, idempotentes; esquema inicial da seção 5 e
  consultas sqlc de `id_map` (M0.3, R3).
- `palantir serve` com Gin, `/healthz`, `/readyz` (banco, migrações pendentes,
  NetBox, Netdisco e LibreNMS), cliente River com as filas da seção 6.1, logs
  JSON e desligamento gracioso (M0.4).
- `/readyz` só leitura: confere migrações do Palantir e do River pelas tabelas
  de controle, detecta lacunas e aceita banco mais novo que o binário
  (rollback); lock de `migrate` cobre River e goose (M0.3, M0.4).
- `palantir fakeserver`: Netdisco e LibreNMS falsos para o ambiente local (M0.6).

### Outros

- Esqueleto dos pacotes de `internal/`, Makefile (`build`, `test`, `check`,
  `generate`), golangci-lint v2 e govulncheck fixados no repositório (M0.1).
- Testes de banco com PostgreSQL 16 em testcontainers, compatíveis com Docker e
  Podman rootless; sqlc fixado em `bin/tools` (M0.3).
- Ambiente Docker local: Dockerfile, compose com NetBox v4.7.4, banco do
  Palantir e fakes; credenciais locais geradas fora do Git; `make docker-up`,
  `docker-seed` (cadastro mínimo idempotente), `docker-test` e `docker-down`
  (M0.6).
- Estrutura inicial do repositório: `docs/`, `VERSION`, `CHANGELOG.md`,
  `CONTRIBUTING.md` e roadmap de versões 0.1 → 1.0.

[Não lançado]: https://github.com/joaoartur-mk0/inet-palantir/compare/v0.4.0...HEAD
[0.4.0]: https://github.com/joaoartur-mk0/inet-palantir/compare/v0.3.0...v0.4.0
[0.3.0]: https://github.com/joaoartur-mk0/inet-palantir/compare/v0.2.0...v0.3.0
[0.2.0]: https://github.com/joaoartur-mk0/inet-palantir/compare/v0.1.0...v0.2.0
[0.1.0]: https://github.com/joaoartur-mk0/inet-palantir/releases/tag/v0.1.0
