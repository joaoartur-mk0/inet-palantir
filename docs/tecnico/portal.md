# Portal

> Especificação: desenvolvimento.md, seções 6.3 e 2. Código: `internal/portal/`, `internal/api/auth.go`, `cmd/palantir/portal.go`.

O portal é servido pelo próprio `palantir serve`: páginas HTML montadas a cada acesso (`html/template`) com o htmx 2.0.11 (licença 0BSD) e o Cytoscape.js 3.35.0 (licença MIT, só na página do mapa) embutidos no binário (`internal/portal/static/`, com as licenças ao lado), sem CDN: a rede de gerência não tem internet. É feito para poucos usuários do NOC: funcional e leve, sem build de front-end. Tudo vem do banco do Palantir (o reconcile o mantém em dia a cada poucos minutos); nenhuma página consulta o NetBox ou as ferramentas a cada acesso, exceto o botão de teste de conexão da gerência.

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
| `/equipamento?nome=` | Vínculos em `id_map`, provisionamento recente e pendências do equipamento | viewer |
| `/mapa?site=` | Mapa físico de um POP (abaixo) | viewer |
| `/gerencia` | Área de gerência (abaixo) | approver |

As listas têm limite de 500 itens e cada consulta, de 10 s. Todo texto vindo das fontes (descrições de porta, nomes) é escapado pelo `html/template`.

## Mapa físico

Cada ciclo completo de importação ou reconcile (também em dry-run) grava, depois da gravação no NetBox, a foto da topologia em `observed_snapshots` (`source = topologia`, só a mais recente): devices do NetBox, cabos instalados (com os criados no próprio ciclo), enlaces observados (LLDP, CDP, MNDP) e o estado das portas desses enlaces. O ciclo de um device só (aprovação, `--device`) e o ciclo com uma fonte fora não substituem a foto: ela fica com a data do último ciclo completo com todas as fontes, mostrada na página. A página só lê essa foto; nada vai ao NetBox nem às ferramentas a cada acesso (R4).

O mapa de um POP mostra os devices dele e, esmaecidos, os de outros POPs ligados a eles. Cada enlace tem um estado:

| Estado | Quando | Desenho |
| --- | --- | --- |
| `ok` | cabo no NetBox e enlace visto pelas duas pontas | verde |
| `sem-enlace` | cabo no NetBox, nenhuma fonte vê o enlace | cinza tracejado |
| `porta-down` | uma das portas está down (estado do LibreNMS ou do Netdisco) | vermelho |
| `sem-cabo` | enlace visto pelas duas pontas sem cabo no NetBox (por exemplo, cabo divergente ou interface que não aceita cabo) | laranja tracejado |
| `duvida` | enlace visto por um lado só | roxo pontilhado |
| `retirado` | conexão em `decommissioning` no NetBox (M4.7) | cinza pontilhado fino |

Wireless links aparecem com traço longo, sobre a cor do estado.

Clicar num enlace mostra as portas, a origem e o cabo do NetBox; clicar num device abre `/equipamento`. O layout é o `cose` do próprio Cytoscape, sem extensões; o mapa mostra devices e enlaces, não cada porta.

## Gerência

Só approver. Todo `POST` exige o token CSRF do usuário (HMAC com uma chave aleatória a cada início do `serve`), enviado pelo htmx no cabeçalho `X-CSRF-Token`.

- **Testar conexão:** a mesma leitura autenticada leve do `palantir check` e do `/readyz` no NetBox, Netdisco e LibreNMS, em paralelo, com prazo de 30 s.
- **Rodar reconcile agora:** põe na fila um job `reconcile` com gatilho `reconcile-manual`. Se já há um reconcile na fila ou rodando, avisa e não enfileira outro (um por vez).
- **Credenciais:** mostra quais chaves do `secrets.yaml` estão definidas (nunca o valor) e troca uma delas com a mesma edição e validação do `palantir secret set`: a linha da chave muda, comentários e perfis ficam, e nada é gravado se a configuração inteira não validar. Gravado o valor, o `serve` desliga com erro e o systemd (`Restart=on-failure`) o sobe de novo, já com a credencial nova. O valor nunca vai para log, resposta ou banco (R10); o log registra quem trocou qual chave (`credencial trocada pelo portal`).

No LXC o `secrets.yaml` fica em `/var/lib/inet-palantir/secrets/` (symlink em `/etc/inet-palantir/`), o único lugar gravável pelo serviço (`ProtectSystem=strict`); o `config.yaml` continua só de leitura para ele. No ambiente Docker o arquivo é montado só para leitura: use `make docker-secret`.

## Decisões sobre pendências

Só approver, com o token CSRF. Toda decisão grava quem decidiu e quando (`decided_by`, `decided_at`) e vai para o log (`pendência marcada como exceção`, `pendência reaberta`, `pendência aprovada e device criado`, `provisionamento repetido pelo portal`).

| Pendência | Ações |
| --- | --- |
| `import_sem_site`, `import_sem_role` (device novo) | **Aprovar** e **Exceção** |
| `provision_failed` | **Tentar de novo** e **Exceção** |
| Qualquer outra aberta (cabo divergente, duplicado, site ou role inexistente, IP sem interface, IP em outro objeto, device bloqueado pela R7, órfão no LibreNMS, falha de remoção ou desativação) | **Exceção**: a correção é feita no NetBox e o reconcile fecha a pendência |
| Exceção | **Reabrir** |

- **Aprovar:** o approver escolhe o site e a role na lista do NetBox (só o que faltava é obrigatório; o resto vem das regras). O Palantir roda um ciclo da importação só daquele device, no modo `modes.approve_pending`, esperando até 60 s se outro ciclo estiver rodando:
  - em `apply`, o device é criado com o usuário de serviço (aparece assim no changelog do NetBox) e ganha no journal "Aprovado por <usuário> no Palantir (pendência #N): site …, role ….". As pendências de site e de role do device ficam `applied` e a escolha fica registrada em `import_overrides` (só depois de o device existir: uma aprovação que não chega ao fim não é aplicada depois por outro ciclo sem o journal);
  - em `dry-run` (padrão), nada é gravado, nem a escolha (R2): a resposta diz o que seria criado.
  - Se o device ainda não pode ser criado (falta a role, site da escolha inexistente), a resposta diz por quê e a pendência continua aberta. Uma pendência aprovada por outra pessoa enquanto o ciclo esperava a trava responde `409`.
- **Exceção:** a pendência fica `exception`; o reconcile não a fecha nem a reabre.
- **Tentar de novo:** põe o `provision_device` do device na fila agora, inclusive antecipando o que estava adiado de hora em hora; respeita `modes.provision`. A pendência fecha quando o provisionamento der certo. Falhas de remoção e de desativação já são repetidas pelo job `remove_device`.
