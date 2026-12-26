# Portal

> Especificação: desenvolvimento.md, seções 6.3 e 2. Código: `internal/portal/`, `internal/api/auth.go`, `cmd/palantir/portal.go`.

O portal é servido pelo próprio `palantir serve`: páginas HTML montadas a cada acesso (`html/template`) com o htmx 2.0.11 (licença 0BSD), o Cytoscape.js 3.35.0 (licença MIT, só nas páginas com mapa) e a fonte Poppins (SIL Open Font License, `static/fonts/`) embutidos no binário (`internal/portal/static/`, com as licenças ao lado), sem CDN: a rede de gerência não tem internet. É feito para poucos usuários do NOC: funcional e leve, sem build de front-end. Tudo vem do banco do Palantir (o reconcile o mantém em dia a cada poucos minutos); nenhuma página consulta o NetBox ou as ferramentas a cada acesso, exceto o botão de teste de conexão da gerência.

## Identidade visual e tema

O portal segue o manual da marca INET: a paleta institucional (`#03256C`, `#003F99`, `#0062EC`, `#007200`, `#38B000`, `#70E000`) e a Poppins, fonte livre sugerida pelo manual no lugar da Univia Pro. Todas as cores ficam em variáveis CSS em `static/palantir.css`; não há estilo solto nos templates. O cabeçalho traz a assinatura INET desenhada em SVG (provisória, até haver o arquivo oficial da marca), o menu com a página atual destacada, o usuário com o papel e o botão de tema.

Há dois temas: **claro** e **anoitecer** (azul-marinho com detalhes em verde-limão). Sem escolha, vale o tema do sistema operacional; o botão grava a escolha no navegador (`localStorage`, chave `palantir-tema`) e vale para todas as páginas. `static/tema.js` aplica o tema no `<head>`, antes do corpo, para a página não piscar, e avisa os mapas (evento `palantir:tema`), que redesenham com as cores do tema. Nenhuma página tem script inline: o mapa e o caminho de VLAN ficam em `static/mapa.js` e `static/vlan.js`.

## Autenticação e papéis

`portal.auth.mode` escolhe quem pede a senha:

| Modo | Quem autentica | Uso |
| --- | --- | --- |
| `proxy` (padrão) | o proxy reverso (basic auth do Caddy, `deploy/lxc/Caddyfile.example`), que repassa o usuário | produção completa: TLS e restrição no proxy, `listen: 127.0.0.1:8080` |
| `basic` | o próprio Palantir (login HTTP Basic, contra `portal_users`) | acesso direto pelo IP, sem proxy, com `listen: 0.0.0.0:8080` |

Voltar para o proxy é só trocar `mode` para `proxy` (e o `listen` para `127.0.0.1:8080`).

### Modo `basic`

1. Origem fora de `portal.sources`: `403`, como no modo proxy. Sem proxy, a origem é o IP da conexão. Com `portal.sources` vazio, o serviço avisa no log ao subir.
2. Sem login, `401` com `WWW-Authenticate: Basic`: o navegador mostra a janela de usuário e senha.
3. A senha é conferida contra o hash bcrypt do usuário em `portal_users`; usuário inexistente gasta o mesmo tempo que senha errada. O cabeçalho `X-Forwarded-User` e o `dev_user` são ignorados: ninguém se passa por outro usuário.
4. 5 senhas erradas de um IP em 5 minutos bloqueiam esse IP por 5 minutos (`429`, com `Retry-After`), mesmo com a senha certa. Um login certo zera as tentativas do IP.
5. Um login conferido fica 5 minutos num cache em memória (HMAC com chave aleatória do processo, nunca a senha), para as requisições do htmx não refazerem o bcrypt. Trocar a senha exige reiniciar o serviço.
6. Os papéis seguem `portal.auth.approver_users`; nesse modo, cada nome precisa existir em `portal_users` (a config recusa o contrário).
7. `/healthz`, `/readyz` e o webhook ficam fora do login e de `portal.sources`: com `listen: 0.0.0.0:8080`, limite a porta no firewall.

Limitações do HTTP Basic: sem TLS, a senha trafega sem criptografia (limite a rede com `portal.sources`); não há botão de sair, o navegador guarda o login até ser fechado. Em produção completa, use o modo `proxy` com HTTPS.

### Modo `proxy`

O Palantir:

1. recusa com `403` a origem fora de `portal.sources` (a rede do NOC; vazio aceita qualquer origem, com aviso no log). A origem é o IP do cliente que o proxy confiável informa;
2. lê o usuário do cabeçalho `portal.auth.user_header` (padrão `X-Forwarded-User`) **só** numa conexão vinda de `trusted_proxies`; de qualquer outro endereço o cabeçalho é ignorado, e um cliente não se passa por outro usuário;
3. sem usuário, responde `401`. Usuário longo demais ou com quebra de linha também é recusado;
4. usuários de `portal.auth.approver_users` (com a mesma caixa do usuário do proxy) têm o papel **approver**; os demais, **viewer**.

`portal.auth.dev_user` dispensa o proxy, só com `env: local` (ambiente Docker de desenvolvimento).

`/healthz`, `/readyz` e o webhook do NetBox ficam fora desta autenticação.

## Páginas

| Rota | Conteúdo | Papel |
| --- | --- | --- |
| `/` | Último job de cada tipo (estado e último erro) e as execuções recentes | viewer |
| `/execucoes` | Últimas 100 execuções da importação e do reconcile, com o resumo | viewer |
| `/execucoes/{id}` | Linhas de uma execução, com filtro por planilha, ação e objeto (htmx em `/execucoes/{id}/linhas`). Uma execução automática sem mudança mostra as linhas da execução de onde vieram | viewer |
| `/pendencias?status=` | Pendências (`open`, `exception`, `resolved` ou `todas`) e findings abertos. As decisões (abaixo) aparecem só para approver | viewer |
| `/mudancas` | Linhas da última execução | viewer |
| `/equipamento?nome=` | Vínculos em `id_map`, provisionamento recente, pendências e VLANs do equipamento (papel em cada caminho: origem, no caminho, não verificado, não alcançado) | viewer |
| `/mapa?site=&vlan=` | Mapa físico de um POP ou de todos (`*`), com destaque de uma VLAN (abaixo) | viewer |
| `/vlans?status=&q=` | Caminhos de VLAN do último ciclo completo, com filtro por status e busca por VID ou nome (abaixo) | viewer |
| `/vlans/{id}` | Caminho de uma VLAN: origens, mapa do caminho, saltos, não alcançados, motivos e findings abertos | viewer |
| `/export/topologia.{dot,drawio}?site=` e `/export/vlan/{id}.{dot,drawio}` | Download da topologia ou do caminho de uma VLAN em Graphviz ou draw.io (abaixo) | viewer |
| `/provisionamento?estado=` | Inventário de provisionamento: situação de cada device do NetBox no LibreNMS e no Netdisco (abaixo); "Tentar agora" só para approver | viewer |
| `/sincronizacao` | Matriz de sincronização: cada device do cadastro no Palantir, no NetBox, no LibreNMS e no Netdisco, com o motivo de cada diferença (abaixo) | viewer |
| `/cadastro` | Devices cadastrados pelo portal (abaixo); o formulário e as ações só para approver | viewer |
| `/gerencia` | Área de gerência (abaixo) | approver |

As listas têm limite de 500 itens e cada consulta, de 10 s. Todo texto vindo das fontes (descrições de porta, nomes) é escapado pelo `html/template`.

## Mapa físico

Cada ciclo completo de importação ou reconcile (também em dry-run) grava, depois da gravação no NetBox, a foto da topologia em `observed_snapshots` (`source = topologia`, só a mais recente): devices do NetBox, cabos instalados (com os criados no próprio ciclo), enlaces observados entre portas físicas (LLDP, CDP, MNDP; os de VLAN, VPLS e túnel ficam fora) e o estado, o modo e as VLANs das portas desses enlaces. O ciclo de um device só (aprovação, `--device`) e o ciclo com uma fonte fora não substituem a foto: ela fica com a data do último ciclo completo com todas as fontes, mostrada na página. A página só lê essa foto; nada vai ao NetBox nem às ferramentas a cada acesso (R4).

O mapa de um POP mostra os devices dele e, esmaecidos, os de outros POPs ligados a eles. Cada enlace tem um estado:

| Estado | Quando | Desenho |
| --- | --- | --- |
| `ok` | cabo no NetBox e enlace visto por pelo menos uma ponta (o cabo documentado confirma o lado que não anuncia LLDP, como as OLTs) | verde |
| `sem-enlace` | cabo no NetBox, nenhuma fonte vê o enlace | cinza tracejado |
| `porta-down` | uma das portas está down (estado do LibreNMS ou do Netdisco) | vermelho |
| `sem-cabo` | enlace visto pelas duas pontas sem cabo no NetBox (por exemplo, cabo divergente ou interface que não aceita cabo) | laranja tracejado |
| `duvida` | enlace visto por um lado só, sem cabo no NetBox | roxo pontilhado |
| `retirado` | conexão em `decommissioning` no NetBox (M4.7) | cinza pontilhado fino |

Wireless links aparecem com traço longo, sobre a cor do estado.

A tela de topologia tem:

- **Barra:** título, selo com o POP e as contagens de devices e enlaces, horário da foto, seletor de POP, destaque de VLAN e exportação (Graphviz e draw.io).
- **Filtros:** pílulas por role do NetBox e por estado do enlace, com a contagem de cada uma, e busca por nome, IP, role, platform ou POP (Enter enquadra os resultados). O que não casa fica esmaecido; um enlace aparece quando uma das pontas casa com a role ou a busca.
- **Agrupar por role:** os devices do POP ficam em caixas por role do NetBox (devices sem role em "sem role"; os de outros POPs ficam fora das caixas, tracejados). Clicar numa caixa filtra a role. A opção pode ser desligada e a escolha fica no navegador (`palantir-mapa-agrupar`).
- **Caixas dos devices:** o nome e, embaixo, o IP de gerência (o primário do NetBox ou, sem ele, o observado).
- **Tela:** fundo pontilhado, zoom (+, −, ajustar à tela e o percentual) e arrastar para mover.
- **Painel de inspeção:** sem seleção, o resumo do POP e a legenda dos enlaces com a contagem por estado; num device, IP, MAC do chassi (só o Netdisco informa), fabricante, role, modelo, POP, platform, as VLANs do device (cada uma leva a `/vlans/N`), a tabela de interfaces (nome, descrição, estado, velocidade, modo e VLANs; com mais de 12, um filtro), os vizinhos com as portas (clicar abre o enlace) e o botão para `/equipamento`. O detalhe vem de `GET /api/v1/map/device`, da mesma foto do mapa (se um ciclo trocar a foto, o painel pede para recarregar a página); o que nenhuma fonte informa aparece como "—"; num enlace, as portas das duas pontas, o estado, a origem, as VLANs (e se a VLAN destacada passa) e o cabo ou wireless link do NetBox.

As cores dos estados e das roles mudam com o tema. O layout é o `cose` do próprio Cytoscape, sem extensões; o mapa mostra devices e enlaces, não cada porta. Nomes vindos das fontes entram no painel só como texto (`textContent`).

Topologia L2 (M6.3): o seletor de POP tem a opção "todos os POPs" (`site=*`), sem devices esmaecidos. Com `vlan=N`, o mapa destaca os enlaces por onde a VLAN passa (azul; tracejado quando só uma ponta informa VLANs), esmaece o resto e mostra em cinza os enlaces sem dado de VLAN; `vlan` sem `site` mostra todos os POPs. As VLANs de cada enlace vêm da foto, com as regras do cálculo de caminhos: passa a VLAN que as duas portas carregam (tagged ou nativa; tagged-all carrega todas); a que só uma carrega aparece tracejada quando a outra não informa as VLANs (porta só com a PVID carrega a nativa e não diz o resto); e quando uma ponta informa as VLANs e a VLAN não está nela, o enlace fica esmaecido como fora da VLAN.

## Caminhos de VLAN

`/vlans` lista os caminhos gravados em `vlan_paths` pelo último ciclo completo (M6.1), com contagem por status (completo, parcial, quebrado, várias origens, sem origem), origens, número de saltos e de devices não alcançados. `/vlans/{id}` mostra o caminho de uma VLAN: origens, um mapa (Cytoscape, `breadthfirst` a partir das origens; tracejado onde o outro lado não informa VLANs), a tabela de saltos, os devices não alcançados, os motivos do status e os findings de VLAN abertos (M6.2). Tem links para o mapa físico com a VLAN em destaque e para a exportação. A página só lê o banco do Palantir.

## Exportação

`/export/topologia.dot|.drawio?site=` (mesmo `site` do mapa) e `/export/vlan/{id}.dot|.drawio` devolvem o arquivo como download (`Content-Disposition: attachment`, nome só com letras, números, `-` e `_`). DOT é para o Graphviz (`dot -Tsvg arquivo.dot`); `.drawio` abre no diagrams.net com os devices em colunas por papel (RB, switch, OLT, outros, outros POPs) ou, na VLAN, pela distância até a origem. Os rótulos são texto puro (`html=0`), com nomes vindos das fontes escapados. `404` sem foto, para POP fora da foto, VLAN sem caminho ou extensão diferente de `.dot` e `.drawio`. O mesmo arquivo sai pela CLI: `palantir export` ([cli.md](cli.md#export)).

## Gerência

Só approver. Todo `POST` exige o token CSRF do usuário (HMAC com uma chave aleatória a cada início do `serve`), enviado pelo htmx no cabeçalho `X-CSRF-Token`.

- **Testar conexão:** a mesma leitura autenticada leve do `palantir check` e do `/readyz` no NetBox, Netdisco e LibreNMS, em paralelo, com prazo de 30 s.
- **Rodar reconcile agora:** põe na fila um job `reconcile` com gatilho `reconcile-manual`. Se já há um reconcile na fila ou rodando, avisa e não enfileira outro (um por vez).
- **Sincronizar (M4.9):** também no início. Põe na fila o ciclo com gatilho `sincronizar` (`POST /gerencia/sincronizar` ou `POST /api/v1/run/sync`): importa o que o LibreNMS e o Netdisco veem e leva às duas ferramentas os devices do NetBox que estão em só uma delas ou em nenhuma, inclusive os que têm pendência de provisionamento ([jobs.md](jobs.md#reconcile-05)). Segue `modes.reconcile` e `modes.provision`. O resultado aparece em Execuções, no resumo da execução. Um device que só uma fonte vê e que não tem regra de site ou role não entra no NetBox: continua como pendência da importação. O log registra quem pediu (`sincronização pedida pelo portal`).
- **Configurações (M4.10):** com `config_storage: database`, um quadro por grupo guardado no banco (`concurrency`, `import`, `modes`, `provision`, `reconcile`, `schedules`, `telegram`, `vlanpath`), com o trecho YAML, quem gravou e quando. **Gravar** valida a configuração inteira com o grupo novo; recusado, nada é gravado e a mensagem diz o motivo. O que vale no ciclo seguinte (modos, carências, regras de importação, origens de VLAN) é aplicado sem reiniciar; `schedules`, `concurrency` e `telegram` reiniciam o serviço, e `provision.concurrency`, `provision.job_timeout` e `reconcile.job_timeout` valem no próximo reinício (o quadro avisa). Abaixo, o histórico das configurações (com o valor gravado) e o dos segredos (só nome, ação, autor e data, R10). Com `config_storage: file`, a seção manda editar o `config.yaml`. O log registra quem trocou qual grupo (`configuração trocada pelo portal`).
- **Credenciais:** mostra quais chaves do `secrets.yaml` estão definidas (nunca o valor) e troca uma delas com a mesma edição e validação do `palantir secret set`: a linha da chave muda, comentários e perfis ficam, e nada é gravado se a configuração inteira não validar. Gravado o valor, o `serve` desliga com erro e o systemd (`Restart=on-failure`) o sobe de novo, já com a credencial nova. O valor nunca vai para log, resposta ou banco (R10); o log registra quem trocou qual chave (`credencial trocada pelo portal`).

- **Perfis de credencial:** saíram na M4.16 (ADR 0010). Cada device tem as próprias credenciais, editadas em [Cadastro](#cadastro-de-devices). Os perfis que ainda estão em `credential_profiles` do `secrets.yaml` são copiados uma vez para os devices do cadastro que os usam (o provisionamento faz a cópia antes de cada rodada) e não são mais editados pelo portal.

No LXC o `secrets.yaml` fica em `/var/lib/inet-palantir/secrets/` (symlink em `/etc/inet-palantir/`), o único lugar gravável pelo serviço (`ProtectSystem=strict`); o `config.yaml` continua só de leitura para ele. No ambiente Docker o arquivo é montado só para leitura: use `make docker-secret`.

## Decisões sobre pendências

Só approver, com o token CSRF. Toda decisão grava quem decidiu e quando (`decided_by`, `decided_at`) e vai para o log (`pendência marcada como exceção`, `pendência reaberta`, `pendência aprovada e device criado`, `provisionamento repetido pelo portal`).

| Pendência | Ações |
| --- | --- |
| `import_sem_site`, `import_sem_role` (device novo) | **Aprovar** e **Exceção** |
| `import_device_descoberto` (device que só o LibreNMS ou o Netdisco veem, fora do cadastro; ADR 0010) | **Aprovar** (site e role opcionais: sem eles valem as regras) e **Exceção**. Em apply, a aprovação põe o device no cadastro do Palantir (origem `descoberto`, Monitorar ligado) com o IP, a platform e o modelo vistos, e roda o ciclo dele: o NetBox o cria e o provisionamento leva o que falta às ferramentas. Se o NetBox ainda não puder criá-lo (sem site, por exemplo), ele fica no cadastro e o próximo ciclo tenta. Em dry-run, nada é gravado |
| `provision_failed` | **Tentar de novo** e **Exceção** |
| Qualquer outra aberta (cabo divergente, vizinho desconhecido, porta do vizinho inexistente, duplicado, site ou role inexistente, IP sem interface, IP em outro objeto, device bloqueado pela R7, órfão no LibreNMS, falha de remoção ou desativação) | **Exceção**: a correção é feita no NetBox e o reconcile fecha a pendência |
| Exceção | **Reabrir** |

- **Aprovar:** o approver escolhe o site e a role na lista do NetBox (só o que faltava é obrigatório; o resto vem das regras). O Palantir roda um ciclo da importação só daquele device, no modo `modes.approve_pending`, esperando até 60 s se outro ciclo estiver rodando:
  - em `apply`, o device é criado com o usuário de serviço (aparece assim no changelog do NetBox) e ganha no journal "Aprovado por <usuário> no Palantir (pendência #N): site …, role ….". As pendências de site e de role do device ficam `applied` e a escolha fica registrada em `import_overrides` (só depois de o device existir: uma aprovação que não chega ao fim não é aplicada depois por outro ciclo sem o journal);
  - em `dry-run` (padrão), nada é gravado, nem a escolha (R2): a resposta diz o que seria criado.
  - Se o device ainda não pode ser criado (falta a role, site da escolha inexistente), a resposta diz por quê e a pendência continua aberta. Uma pendência aprovada por outra pessoa enquanto o ciclo esperava a trava responde `409`.
- **Exceção:** a pendência fica `exception`; o reconcile não a fecha nem a reabre.
- **Tentar de novo:** põe o `provision_device` do device na fila agora, inclusive antecipando o que estava adiado de hora em hora; respeita `modes.provision`. A pendência fecha quando o provisionamento der certo. Falhas de remoção e de desativação já são repetidas pelo job `remove_device`.

## Provisionamento

`/provisionamento` (M4.11) mostra o inventário de estado (`device_inventory`, [provisionamento.md](provisionamento.md#inventário-de-estado-device_inventory-m411)): uma linha por device do NetBox, os com problema primeiro, com IP primário, platform, estado, motivos, situação no LibreNMS (`ausente`, `ativo`, `desativado`) e no Netdisco (conhecido ou não, e o último discover), modo, tentativas seguidas, próxima tentativa automática e desde quando está no estado. Os filtros mostram quantos há em cada estado.

O approver tem **Tentar agora**: põe na fila um `provision_device` do device, como a nova tentativa automática, no modo `modes.provision` (R2) e com as regras R7. Não aparece para `nao_monitorado`, `inativo` e `excluido`: a mudança é no NetBox (tag `monitorar` ou status). Se já há um provisionamento do device na fila, nada muda. Exige o token CSRF; o log registra quem pediu.

## Sincronização

`/sincronizacao` (M4.17, R0, ADR 0010) mostra, para todo viewer, cada device do cadastro no Palantir, no NetBox, no LibreNMS e no Netdisco, com o motivo de cada diferença, e o total de devices iguais nos quatro. A página não lê as ferramentas a cada acesso: usa o cadastro e o inventário gravado a cada provisionamento e a cada reconcile (a coluna Conferido diz quando).

| Sistema | Em dia quando |
| --- | --- |
| Palantir | o cadastro existe (ativo ou retirado) |
| NetBox | o cadastro está ligado a um device que o inventário vê, com o mesmo nome (se o cadastro tem nome), o IP de gerência como primário e status `active` (`decommissioning` se retirado) |
| LibreNMS | ativo no LibreNMS; sem Monitorar ou retirado, ficar fora está certo |
| Netdisco | conhecido pelo Netdisco; sem Monitorar ou retirado, ficar fora está certo |

Com `netdisco.device_auth` ligado (M4.18, ADR 0011), a página mostra também o quadro **Credenciais no Netdisco** (modo, última conferência, gravação e reinício, última mudança e o erro, se houver), e a célula do Netdisco de cada device ativo e monitorado diz a situação da entrada dele no `device_auth`: em dia, aguardando o reinício, desatualizada ou ausente (as três últimas contam como diferença).

O que falta no NetBox deixa as ferramentas como "depende do NetBox". Nas ferramentas, a célula traz o estado do inventário e os motivos (os mesmos de [Provisionamento](#provisionamento)). Os devices com diferença vêm primeiro; **só com diferença** esconde os demais. Abaixo, os devices do NetBox que nenhum cadastro liga, que o próximo ciclo completo adota. `GET /api/v1/sync-matrix` devolve o mesmo em JSON.

## Cadastro de devices

Para o device que nenhuma fonte enxerga (ou que ainda não está no NetBox), um approver o cadastra pelo portal em `/cadastro` (M4.8). O cadastro é uma fonte a mais do ciclo de importação (`portal_devices`, fonte `portal`); o device nasce no NetBox pelo mesmo caminho dos importados, e não por uma gravação à parte.

| Campo | Regra |
| --- | --- |
| IP de gerência | obrigatório; não pode estar em outro cadastro ativo nem num device do NetBox (R3) |
| Nome | opcional; em branco, `DEV-<IP>` (pontos viram hífens). Não pode ser o nome de um device do NetBox: a importação casaria com ele |
| Credenciais do device | SNMP v2c (comunidade), SSH, Telnet e RouterOS (usuário, senha e, no RouterOS, `api-ssl` ou `rest`), cada uma do próprio device (ADR 0010). Com Monitorar, a SNMP é obrigatória (R7). Guardadas cifradas no banco (R10): a página só mostra o tipo, o usuário e a versão; segredo em branco mantém o guardado; desmarcar um tipo o tira do device. Sem a chave mestra, o cadastro não grava credencial |
| Platform | obrigatória, entre as conhecidas: sem ela o device não seria provisionado (R7) |
| Monitorar | marcado por padrão: o device nasce com a tag `monitorar` e vai para o LibreNMS e o Netdisco (R7). Desmarcado, nasce só com `importado-v1` e fica `nao_monitorado` no inventário. Depois de criado, muda pelo cadastro, como os outros campos do portal |
| Site e role | opcionais, entre os do NetBox; em branco, valem as regras da importação e o que faltar vira pendência (M4.3) |
| Modelo, descrição | opcionais |

- **Cadastrar:** no modo `modes.approve_pending`. Em `apply`, grava o cadastro e roda o ciclo da importação só daquele IP (espera até 60 s por outro ciclo). As credenciais são gravadas antes do ciclo, para o provisionamento já as achar. O device é criado com o site e a role do cadastro, a descrição e as tags `importado-v1` e, com Monitorar, `monitorar`, com interface `mgmt` e o IP como primário, (a tag é criada se faltar), e ganha no journal "Cadastrado por <usuário> no Palantir (cadastro #N do portal)". Se o device ainda não pode ser criado (role sem regra, por exemplo), o cadastro fica pendente, a resposta diz por quê e os próximos ciclos tentam de novo. Em `dry-run` (padrão), o ciclo roda com o cadastro em memória e nada é gravado, nem o cadastro (R2).
- **Vínculo:** todo ciclo em `apply` (o do cadastro, o reconcile agendado, a aprovação de uma pendência) liga cada cadastro pendente ao device do NetBox com o IP dele: o criado naquele ciclo ganha o journal acima; um que já existia só é vinculado. Vinculado, o cadastro sai da fonte `portal` e o device segue o NetBox e o observado (R5).
- **Cadastro x NetBox (M4.15, ADR 0010):** todo ciclo completo do reconcile, antes da importação, acerta o cadastro com o NetBox. Um device criado direto no NetBox entra no cadastro (origem `netbox`, Monitorar pela tag `monitorar`, perfil do custom field, já retirado se estiver em `decommissioning`); sem IP primário ele vira a pendência `import_netbox_sem_ip_para_cadastro` e, com o IP de outro cadastro, `import_netbox_ip_de_outro_cadastro`. Um cadastro cujo device sumiu do NetBox sem passar pelo portal perde o vínculo, volta a ser declarado e o ciclo o recria; o provisionamento não desativa nem remove esse device no LibreNMS e no Netdisco (R8). Se a leitura do NetBox some com mais de 5 vinculados e mais da metade deles de uma vez, nada é desligado.
- **Campos do portal (M4.15, ADR 0010, R5):** nome, IP de gerência, platform, site, role, modelo, descrição, status e a tag `monitorar` de um device do cadastro seguem o cadastro. Na primeira vez que o ciclo vê um cadastro ligado (o que já existia antes da ADR 0010, ou o recém-ligado), o cadastro toma os valores atuais do NetBox como ponto de partida (`owned_at`), para não desfazer edições feitas quando o NetBox era a fonte desses campos; o adotado já nasce assim. Dali em diante, a edição direta no NetBox volta ao valor do cadastro no ciclo seguinte, no mesmo lote da importação e no modo dela (em `dry-run` nada é enviado), com uma entrada de aviso no journal do device. Campo vazio no cadastro não é do portal. O status só volta quanto ao `decommissioning`: cadastro retirado fica em `decommissioning`; device posto em `decommissioning` direto no NetBox volta a `active`. A tag `monitorar` entra ou sai sem mexer nas outras tags. O observado não troca platform, modelo nem IP primário desses devices: a diferença fica na planilha de devices. O que não dá para desfazer vira pendência: `cadastro_valor_fora_do_netbox` (site, role, platform ou modelo do cadastro que o NetBox não tem) e `cadastro_ip_fora_do_netbox` (o IP do cadastro não é um IP do device no NetBox).
- **Fonte que enxerga o device:** se o Netdisco ou o LibreNMS veem o IP, o observado vence (R9): o device vem deles e o cadastro só acrescenta, na criação, site, role e descrição.
- **Editar (M4.16, ADR 0010):** um cadastro pendente muda inteiro e o ciclo roda de novo. Num device já criado, todo campo do portal muda (nome, IP de gerência, platform, site, role, modelo, descrição, Monitorar) e vai na hora ao device do NetBox, com origem `portal`, no modo `modes.approve_pending` e com journal de quem alterou; o cadastro passa a ser o ponto de partida (`owned_at`), e o provisionamento do device entra na fila. Nome ou IP de outro device do NetBox é recusado (R3); site, role, platform ou modelo que o NetBox não tem também. O IP novo vira o primário no ciclo seguinte, quando for um IP do device no NetBox (senão, `cadastro_ip_fora_do_netbox`). As credenciais mudam junto; trocar a comunidade SNMP recadastra o device no LibreNMS (R8). Campo deixado em branco não apaga o valor do NetBox.
- **Excluir (M4.16, ADR 0010, R4):** a única exclusão do Palantir, e só por aqui. O operador digita o nome do device (o IP em forma de nome, `DEV-…`, se não tiver nome); a ação só grava com `modes.approve_pending` e `modes.provision` em apply (em dry-run, a resposta diz o que seria feito). Em ordem: o cadastro é marcado excluído (`deleted_at`, com quem excluiu) e sai da lista, as credenciais do device são apagadas, o device sai do LibreNMS e do Netdisco na hora (sem carência, com o `librenms_id` e o IP que ele tem no NetBox) e por fim é apagado do NetBox. Se uma das ferramentas ou o NetBox falha, o cadastro continua excluído, a pendência `provision_remove_failed` diz o motivo e cada reconcile tenta terminar; enquanto isso o device não é provisionado de novo nem adotado de volta. O IP fica livre para um cadastro novo. Retirado também pode ser excluído.
- **Retirar:** um device já criado passa a `decommissioning` no NetBox, com journal, e assim fica mesmo se continuar observado (a importação não mexe no status de device existente); nada é apagado do NetBox (R4). No LibreNMS ele é desativado na hora, e sai do LibreNMS e do Netdisco depois de `provision.removal_grace` (R8). O cadastro fica no banco, encerrado, com quem retirou.

- **Aprovar um descoberto:** a aprovação da pendência `import_device_descoberto` pede, além de site e role, a comunidade SNMP do device, que entra no cadastro junto com ele (R7).

Todo `POST` exige o token CSRF; as mensagens são escapadas. O log registra quem cadastrou, alterou ou retirou cada device e quais tipos de credencial gravou, nunca o segredo (R10).
