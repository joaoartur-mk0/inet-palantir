# Linha de comando

> Especificação: desenvolvimento.md, seção 6.4. Código: `cmd/palantir/`.

O Palantir é um binário único com subcomandos. Uso geral:

```
palantir <comando> [opções]
palantir --help        # lista os comandos (também: help, -h)
palantir --version     # versão e commit embutidos no build (também: version, -v)
palantir <comando> --help
```

Referência rápida de todos os comandos, com os alvos do `make`, em [comandos.md](../operacao/comandos.md).

## Comandos

| Comando | O que faz | Disponível em |
| --- | --- | --- |
| `serve` | API, portal e workers | 0.1 (disponível) |
| `migrate` | Migrações do Palantir e do River | 0.1 (disponível) |
| `fakeserver` | Simula Netdisco e LibreNMS (só ambiente local); RouterOS falso entra na 0.6 | 0.1 (disponível) |
| `collect` | Coleta e imprime a observação normalizada | 0.2 (disponível) |
| `import` | Cadastra no NetBox o que as fontes observam, sem revisão manual (dry-run por padrão) | 0.3 (disponível) |
| `setup` | Instalador: gera `config.yaml` e `secrets.yaml` (produção ou testes) | 0.3 (disponível) |
| `secret` | Lista e troca os segredos do `secrets.yaml` sem exibir os valores | 0.3 (disponível) |
| `netbox-init` | Cria no NetBox o cadastro base da importação (custom fields, tags, platforms, roles) | 0.3 (disponível) |
| `check` | Testa o acesso ao NetBox, ao Netdisco e ao LibreNMS com a configuração atual | 0.3 (disponível) |
| `provision` | Provisiona um device no LibreNMS e no Netdisco | 0.4 |
| `summary` | Mostra o resumo das últimas 24 horas; com `--send`, envia como o job `daily_summary` | 0.5 (disponível) |
| `reconcile` | Um ciclo de reconcile sob demanda: o mesmo ciclo da importação, no modo `modes.reconcile` (dry-run por padrão) | 0.5 (disponível) |
| `vlanpath` | Calcula e imprime os caminhos de VLAN a partir do Netdisco e do LibreNMS (só leitura) | 0.6 (disponível) |
| `export` | Grava a topologia ou o caminho de uma VLAN em DOT (Graphviz) ou draw.io (só leitura do banco) | 0.6 (disponível) |

Comandos previstos e ainda não entregues respondem `não implementado: previsto para a versão X` e saem com código 1.

## Opções comuns

Comandos que leem a configuração aceitam:

| Opção | Padrão |
| --- | --- |
| `--config` | `/etc/inet-palantir/config.yaml` |
| `--secrets` | `/etc/inet-palantir/secrets.yaml`; com `config_storage: database`, só importado na primeira carga |
| `--master-key` | `/etc/inet-palantir/master.key` (ou `PALANTIR_MASTER_KEY_FILE`); chave mestra dos segredos no banco (`config_storage: database`) e das credenciais de cada device (sempre, ADR 0010); o `serve` não sobe sem ela |

## serve

```
palantir serve [--config ...] [--secrets ...]
```

Sobe a API HTTP em `listen` e o cliente River, com logs JSON no stdout (journald em produção). Em SIGINT ou SIGTERM, desliga de forma graciosa: para de aceitar requisições e espera os jobs em andamento, com limite total de 45 s. Endpoints em [api-interna.md](api-interna.md).

## migrate

```
palantir migrate [--config ...] [--secrets ...]
```

Aplica as migrações do River e do Palantir (ver [banco.md](banco.md)) com limite de 5 minutos. Lê só o `database_url` (e `env`) do `config.yaml`, com as mesmas regras de leitura; não lê `secrets.yaml` (a flag `--secrets` é aceita e ignorada), para que o esquema possa ser migrado antes de os tokens das ferramentas existirem. Registra em log JSON as versões aplicadas. Rodar de novo num banco atualizado não muda nada. O `make deploy` roda este comando antes de reiniciar o serviço.

## collect

```
palantir collect [--source all|netdisco|librenms|netbox] [--device NOME|IP]... [--format text|json] [--timeout 10m] [--config ...] [--secrets ...]
```

Lê as fontes e imprime a observação normalizada. **Só leitura**: nada é gravado em nenhuma ferramenta. Logs vão para o stderr; a saída, para o stdout.

| `--source` | O que imprime |
| --- | --- |
| `all` (padrão) | Netdisco e LibreNMS mesclados (`normalize.Merge`): a visão única com a origem de cada campo e as divergências (R9) |
| `netdisco`, `librenms` | A observação de uma fonte só (em JSON, a `Observation` crua) |
| `netbox` | O estado pretendido (`IntendedStore.Snapshot`) |

- `--device` aceita nome (sem caixa e sem domínio) ou IP de gerência; pode repetir ou separar por vírgula. Sem ele, todos os devices. No NetBox, interfaces, cabos e IPs já são pedidos filtrados pelos devices escolhidos. Com `all`, o Netdisco e o LibreNMS são lidos ao mesmo tempo.
- Texto: um bloco por device (platform, IP, modelo, serial e versão com a fonte de cada um; resumo de interfaces, VLANs, IPs e enlaces; portas tagged, agregadas ou com vizinho; vizinhos com protocolo e fonte), depois as divergências e as falhas por device (R11). Não há horários na saída de texto: duas coletas iguais dão a mesma saída.
- `--format json`: a estrutura completa (`View`, `Observation` ou `Intended`, ver `internal/model`).
- Concorrência e timeouts vêm da configuração (`<ferramenta>.concurrency`, `<ferramenta>.timeout`, `concurrency.per_device_timeout`; R12). `--timeout` limita a coleta inteira.
- Se uma fonte não responde, o que foi lido das outras é impresso, a fonte aparece como "Fonte indisponível" e o comando sai com código 1.

## import

```
palantir import [--apply | --dry-run] [--device NOME|IP]... [--out DIR] [--timeout 30m] [--config ...] [--secrets ...]
```

Lê o Netdisco, o LibreNMS e o NetBox (com o cadastro base) ao mesmo tempo, mescla (R9) e cadastra no NetBox o que as fontes informam (ADR 0006): devices, interfaces, VLANs nas portas, IPs, IP primário e cabos. Num objeto que já existe, nunca muda o nome, as tags (exceto `porta-inativa`) nem os agrupamentos (R5). Nada é apagado (R4).

- **Modo:** `--apply` grava; `--dry-run` simula; sem nenhum dos dois, vale `modes.import` da configuração (padrão `dry-run`), como na ADR 0004. Os dois juntos são erro de uso. Em dry-run, nenhuma requisição de escrita ao NetBox (R2): só as planilhas e, no banco do Palantir, a execução e as linhas delas (ADR 0007); vínculos, pendências e findings `collect_failed` ficam só no apply (os caminhos e os findings de VLAN de um ciclo completo são gravados nos dois modos, [jobs.md](jobs.md)). Sem o banco, o dry-run gera as planilhas assim mesmo e sai com código 1 ("execução não registrada"); o apply nem começa.
- Em apply: grava no NetBox e, no banco do Palantir, os vínculos entre as ferramentas (`id_map`), os itens não resolvidos (`pending_items`, `kind` `import_*`) e as falhas de leitura por device (finding `collect_failed`, R11). O banco é aberto antes de qualquer gravação, e a gravação nele tem prazo próprio (2 minutos), para registrar o que foi criado mesmo se o `--timeout` acabar durante a gravação no NetBox. Só os findings `collect_failed` abertos pela importação são fechados por ela.
- Cada execução que chega a montar o plano, em dry-run ou apply, vai para `import_runs` com as linhas das planilhas em `import_rows` (mesmas colunas, na mesma ordem, sem bytes NUL), numa transação com prazo próprio, também quando o plano é recusado; a saída termina com "Execução registrada: #N". Com as duas fontes fora ou o NetBox ilegível, o comando para antes do plano e nada é registrado. Em apply, vínculos, pendências e findings são gravados antes, um a um (como na 0.3); se algum falhar, o resumo da execução marca `falha_no_banco`. O banco é aberto com prazo de 15 s.
- Planilhas CSV em `--out`, ou em `import.output_dir/<data-hora UTC>`: `devices.csv`, `interfaces.csv`, `vlans.csv`, `ips.csv`, `enlaces.csv` e `nao_resolvidos.csv`, com o valor de cada fonte, o do NetBox, o escolhido, a regra e a ação. Servem para aprimorar as regras, não para aprovar (ADR 0006).
- Saída: mudanças por tipo de objeto e operação, gravadas e não gravadas (com o motivo), itens não resolvidos e o diretório das planilhas. "nada a mudar" quando o NetBox já reflete o observado.
- Com falha de leitura em algum device, as pendências antigas não são fechadas nessa execução: não dá para saber se o problema daquele device sumiu.
- `--device` limita a importação (nome sem caixa e sem domínio, ou IP de gerência). O NetBox é lido inteiro mesmo assim, para casar pelo IP e não duplicar IPs e cabos de devices fora do escopo. Com `--device` ou com uma fonte fora, pendências e findings antigos não são fechados: só uma leitura completa sabe o que sumiu.
- Uma fonte fora: o que foi lido da outra é importado, a fonte aparece como "Fonte indisponível" e o comando sai com código 1. As duas fora: nada é feito.
- Plano recusado inteiro na validação (nada gravado): as planilhas, os não resolvidos e as falhas de leitura são registrados mesmo assim, e o comando sai com código 1.
- Mudanças não gravadas: uma linha por objeto que o NetBox recusou, com a mensagem dele (inclusive erros aninhados, como `tags.0.name: ...`); as que dependiam desses objetos (interfaces de um device não criado, IPs dessas interfaces) aparecem só como contagem por objeto de origem.
- Código 1 também quando alguma mudança não foi gravada (o NetBox recusou ou dependia de um objeto que falhou); as demais são gravadas.

### import report

```
palantir import report [--run N] [--out DIR] [--config ...] [--secrets ...]
```

Gera de novo as planilhas CSV de uma execução gravada no banco (ADR 0007), com o mesmo `importer.WriteCSV` e as linhas na ordem `seq`: o resultado é igual, byte a byte, ao gravado pela execução. Sem `--run`, usa a mais recente do `import` ou do `reconcile` manual (o reconcile agendado roda a cada poucos minutos e esconderia a que o operador acabou de rodar; sem nenhuma manual, a mais recente de qualquer gatilho); sem `--out`, grava em `import.output_dir/execucao-<N>`. A saída mostra o gatilho, o modo e o escopo. Uma execução automática que repetiu as linhas de outra (`rows_from`) gera os CSVs com as linhas dela. Só lê o banco do Palantir; não chama NetBox, Netdisco nem LibreNMS. Execução que não existe (ou que a retenção apagou) sai com código 1.

## reconcile

```
palantir reconcile [--apply | --dry-run] [--timeout 30m] [--config ...] [--secrets ...]
```

Um ciclo de reconcile sob demanda (M4.1). É o mesmo ciclo do `import` (leitura ao vivo das fontes e do NetBox, mescla R9, mudanças automáticas pela R5, planilhas, vínculos, pendências e execução registrada), sem `--device` e no modo `modes.reconcile` (padrão `dry-run`); `--apply` e `--dry-run` têm precedência, como no `import`. A execução vai para `import_runs` com `trigger = reconcile-manual`; o `serve` roda o mesmo ciclo sozinho (`reconcile-agendado` e `reconcile-evento`, [jobs.md](jobs.md)).

- Um ciclo por vez: `import` e `reconcile` pegam a mesma trava consultiva (classe `IMP`, numa conexão fora do pool). Com outro ciclo rodando, o comando não começa e sai com código 1 ("outro ciclo de importação ou reconcile em andamento").
- Saída, códigos de saída e falhas de fonte: iguais aos do `import`, com o título "Reconcile".

## setup

```
palantir setup [--dir /etc/inet-palantir] [--force] [--non-interactive] [--profile producao|testes]
               [--listen ...] [--database-url ...] [--netbox-url ...] [--netbox-user ...]
               [--netdisco-url ...] [--netdisco-auth token|login] [--librenms-url ...]
               [--import-dir ...] [--import-mode dry-run|apply]
```

Instalador. Pergunta o perfil (`producao` grava `env: prod`; `testes`, `env: lab`), os endereços do NetBox, Netdisco e LibreNMS, o banco e o modo padrão da importação (`modes.import`, usado por `palantir import` sem `--apply` nem `--dry-run`), e grava `config.yaml` (0640) e `secrets.yaml` (0600) em `--dir`. O que vier por flag não é perguntado.

- Tokens nunca por flag (ficariam no histórico do shell, R10): pedidos sem eco no terminal ou lidos de `PALANTIR_NETBOX_TOKEN`, `PALANTIR_NETDISCO_TOKEN` e `PALANTIR_LIBRENMS_TOKEN`.
- Netdisco: `--netdisco-auth token` (padrão) pede a chave fixa; `login` pede o usuário de leitura (ou `PALANTIR_NETDISCO_USERNAME`) e a senha sem eco (ou `PALANTIR_NETDISCO_PASSWORD`). Ver [configuracao.md](configuracao.md#netdisco). O segredo do webhook do NetBox vem de `PALANTIR_NETBOX_WEBHOOK_SECRET` ou é gerado (64 caracteres hexadecimais).
- Com `--force`, os segredos do `secrets.yaml` atual valem como padrão: Enter (ou `--non-interactive` sem a variável) mantém cada token, e o segredo do webhook não muda. Só as chaves perguntadas são trocadas no arquivo atual: perfis de credencial, token do Telegram e comentários ficam; as credenciais do Netdisco da forma de autenticação que deixou de ser usada são removidas. Se o arquivo atual for ilegível (YAML inválido) ou tiver uma chave perguntada num formato que a edição por linha não troca (valor em bloco ou em várias linhas), o instalador para sem gravar nada; para recomeçar do zero, mova o arquivo para outro nome. Symlinks continuam valendo (o destino é atualizado). A forma de autenticação no Netdisco atual (`netdisco.auth`) é o padrão da pergunta. O `config.yaml` é gerado de novo (as regras `import.*` voltam vazias); para trocar só um segredo, use `palantir secret set`. Os arquivos novos herdam dono e grupo dos atuais (o serviço continua lendo).
- Os arquivos são gravados com outro nome, validados com o mesmo carregador do `serve` e só então colocados no lugar: configuração inválida nunca substitui a atual. Arquivo existente só é sobrescrito com `--force`.
- `--non-interactive`: usa as flags, os padrões e as variáveis; o que faltar é erro.
- As regras `import.sites` e `import.roles` saem vazias, com exemplos comentados: sem elas, nenhum device novo é criado.

## secret

```
palantir secret list [--secrets ...]
palantir secret set <chave> [<chave>...] [--config ...] [--secrets ...]
palantir secret set-user <nome> [--config ...] [--secrets ...]
palantir secret init-key [--master-key ...]
palantir secret rotate-key [--config ...] [--master-key ...]
```

Gerencia os segredos sem editar o arquivo à mão e sem exibir valores (R10). Com `config_storage: file`, no `secrets.yaml`; com `database`, na tabela `secrets`, cifrados com a chave mestra ([configuracao.md](configuracao.md#segredos-no-banco-config_storage-database-r10)). `list`, `set` e `set-user` funcionam igual nos dois; a mensagem diz onde gravou.

- `init-key`: cria a chave mestra (`--master-key`), 0600. Nunca sobrescreve uma chave existente.
- `rotate-key`: só com `database`. Gera a chave nova em `<chave>.new`, recifra todos os segredos numa transação e põe a nova no lugar, com o mesmo dono da anterior, que fica como `<chave>.old-<data>`. Se o banco falhar, nada muda. Reinicie o serviço depois.

- `list`: para cada chave de texto (`netbox_token`, `netbox_webhook_secret`, `netdisco_token`, `netdisco_username`, `netdisco_password`, `librenms_token`, `telegram_bot_token`), mostra `definida`, `vazia` ou `ausente`; dos perfis de credencial, só os nomes.
- `set <chave> [<chave>...]`: pede cada valor sem eco no terminal ou lê uma linha da entrada padrão por chave (`... | palantir secret set librenms_token`). Chaves que só valem juntas vão na mesma chamada, validadas uma vez: `palantir secret set netdisco_username netdisco_password`. Senhas (`*_password`) são gravadas como digitadas (só a quebra de linha sai); tokens e usuários perdem os espaços das pontas; valor só com espaços é recusado. A mesma regra vale para o `palantir setup`. As flags podem vir antes ou depois da ação. Nunca por flag ou argumento. Troca só a linha da chave (comentários e o resto do arquivo ficam iguais; chave ausente é acrescentada no fim; se `--secrets` for um symlink, o arquivo de destino é o atualizado), valida com o mesmo carregador do `serve` e só então substitui o arquivo, mantendo dono, grupo e permissão 0600. Se a validação falhar, nada é gravado.
- `set-user <nome>`: cria ou troca um usuário do login próprio do portal (`portal.auth.mode: basic`). Num terminal, pede a senha duas vezes sem eco; fora dele, lê uma linha da entrada padrão. Senha de 8 a 72 bytes. Grava em `portal_users` só o hash bcrypt (custo 12), mudando só a linha do usuário, com a mesma validação do `set`. O `list` mostra os nomes dos usuários, nunca o hash. Para remover um usuário, apague a linha dele à mão.
- Perfis de credencial (`credential_profiles`) e valores em várias linhas não são editados pelo comando.
- O `serve` só lê o valor novo depois de reiniciar (`systemctl restart inet-palantir`; no Docker, `make docker-secret` já reinicia). Os demais comandos leem o arquivo a cada execução.

## netbox-init

```
palantir netbox-init [--apply] [--timeout 5m] [--config ...] [--secrets ...]
```

Deixa o NetBox pronto para a importação (emenda de 2026-11-17 ao ADR 0006). Compara o cadastro base com o NetBox e cria o que falta, nesta ordem:

| Objeto | O que é criado |
| --- | --- |
| Choice sets | `palantir_collect` (`off`, `api`, `ssh`) e `link_source` (`lldp`, `cdp`, `mndp`, `descricao`, `manual`) |
| Custom fields | de device: `palantir_collect`, `credential_profile`, `librenms_id`, `netdisco_ip`, `last_seen`, `firmware_version`; de cabo: `link_source` |
| Tags | `monitorar`, `importado-v1`, `porta-inativa` |
| Fabricantes e platforms | MikroTik, Huawei, ZTE e Datacom; `routeros-v6`, `routeros-v7`, `huawei-vrp`, `zte-zxan`, `zte-titan`, `datacom-dmos`, cada uma ligada ao seu fabricante |
| Roles | `rb`, `sw`, `olt`, `ptp` e toda role citada em `import.roles` (nome = slug em maiúsculas) |

- **Só cria** (R4): o que já existe não é alterado. Um custom field existente com outro tipo, outro objeto ou outro choice set aparece em "Diferentes do esperado", para você ajustar no NetBox.
- **Sites** de `import.sites` que não existem são só listados: crie-os à mão, pelo slug. O usuário `palantir`, as permissões e o token dele também são manuais.
- Com e sem `--apply`, exige um token v2 de administrador do NetBox, lido de `PALANTIR_NETBOX_ADMIN_TOKEN` ou pedido sem eco no terminal. Esse token não é gravado nem exibido (R10). O token de serviço do `secrets.yaml` não é usado.
- Sem `--apply`, simula (R2): mostra o que seria criado e não grava nada.
- Também aponta, sem alterar: custom field com outro padrão (o `palantir_collect` precisa nascer `off`, R13), choice set sem algum valor esperado, platform sem fabricante ou ligada a outro, objeto com o nome esperado mas outro slug (a importação procura pelo slug: troque o slug no NetBox ou, numa role, use o slug existente em `import.roles`) e role de `import.roles` com slug inválido.
- Os objetos são criados com o token de administrador, então aparecem no histórico do NetBox com o usuário dele. Os webhooks que o Palantir trata (devices, a partir da 0.4) não incluem objetos de catálogo, e a R6 não precisa filtrá-los.
- Idempotente (R3): rodar de novo não cria nada. Uma falha não interrompe o resto; quem depende do objeto que falhou (a platform do fabricante recusado) também não é criado. Sai com código 1 se algo não foi criado ou se há objeto diferente do esperado: nesse caso a importação pode ser recusada, e o ajuste é no NetBox.

```bash
palantir netbox-init                                      # o que seria criado
palantir netbox-init --apply                              # num terminal, pede o token sem eco
read -rs PALANTIR_NETBOX_ADMIN_TOKEN && export PALANTIR_NETBOX_ADMIN_TOKEN   # sem terminal: nunca na linha de comando
```

## check

```
palantir check [--timeout 1m] [--config ...] [--secrets ...]
```

Faz uma leitura autenticada leve em cada ferramenta (as mesmas do `/readyz`: `GET /api/status/` no NetBox, `GET /api/v1/statistics` no Netdisco e `GET /api/v0/ping` no LibreNMS), ao mesmo tempo, e mostra uma linha por ferramenta: `ok`, `credencial recusada` (401 ou 403), `rota não encontrada, confira a URL` (404), `erro` (outro HTTP) ou `inacessível` (rede, DNS, timeout). Com `netdisco.auth: login`, confere também usuário e senha (faz um `POST /login`; ver a nota sobre chaves em `docs/apis/netdisco/README.md`). `--timeout` (padrão `1m`) limita o teste inteiro. Sai com código 1 se alguma falhar. Só lê.

## vlanpath

```
palantir vlanpath [--vlan N]... [--format text|json] [--timeout 10m] [--config ...] [--secrets ...]
```

Lê o Netdisco e o LibreNMS, mescla como o ciclo (R9) e imprime os caminhos de VLAN calculados pelo `internal/vlanpath` (M6.1), com as origens de `vlanpath.origins` ([configuracao.md](configuracao.md#origens-de-vlan-m61)). Por VLAN: status (`complete`, `partial`, `broken`, `multi_origin`, `no_origin`), origens, saltos (device, interface de entrada e de saída, `tagged` ou `sem tag`; "não informa VLANs" quando o outro lado não informa), devices não alcançados e motivos. `--vlan` (repetível) filtra; `--format json` imprime os mesmos campos gravados em `vlan_paths`. A saída é estável: duas leituras das mesmas fontes dão o mesmo texto. Não grava nada, nem no banco do Palantir; os caminhos gravados são os do último ciclo completo. Fonte que falha: imprime o que conseguiu e sai com código 1.

## export

```
palantir export [--format dot|drawio] [--site S | --vlan N] [--out arquivo] [--config ...] [--secrets ...]
```

Grava a topologia de um POP (sem `--site`, o primeiro; `--site '*'`, todos) ou, com `--vlan`, o caminho de uma VLAN (M6.3), como gravados pelo último ciclo completo: a mesma foto do mapa físico e os mesmos caminhos de `vlan_paths`. Só lê o banco do Palantir. `--format dot` (padrão) gera um arquivo para o Graphviz (`dot -Tsvg`); `drawio` gera um `.drawio` que abre no diagrams.net, já com os devices em colunas por papel (RB, switch, OLT) ou, na VLAN, pela distância até a origem. Sem `--out` (ou com `-`), escreve na saída padrão. A saída é estável: a mesma foto dá o mesmo arquivo. Sem foto da topologia, VLAN sem caminho gravado ou POP fora da foto: código 1. `--format` inválido, `--vlan` fora de 1–4094 ou `--site` junto com `--vlan`: código 2.

## summary

```
palantir summary [--send] [--config ...] [--secrets ...]
```

Mostra o resumo diário das últimas 24 horas, o mesmo do job `daily_summary` ([jobs.md](jobs.md#resumo-diário-05)). Só lê o banco do Palantir. Com `--send`, também o envia: `telegram.mode: send` manda ao Telegram e `log` só registra no log. Serve para conferir o texto antes de ligar o envio.

O `check` também confere se o token pode ler wireless links e cable bundles (M4.7): sem permissão, mostra um aviso na linha `netbox (conexões)`, sem falhar.

## fakeserver

```
palantir fakeserver [--netdisco :9000] [--librenms :9001] [--fixtures testdata]
```

Só ambiente local. Serve o Netdisco e o LibreNMS falsos a partir dos fixtures anonimizados de `--fixtures/netdisco` e `--fixtures/librenms` (na imagem Docker, `/usr/share/inet-palantir/fixtures`). Não lê `config.yaml` nem `secrets.yaml`. O Netdisco falso aceita `POST /login` com qualquer usuário e senha (`netdisco.auth: login`).

## Códigos de saída

| Código | Significado |
| --- | --- |
| 0 | Sucesso (inclui `--help` e `--version`) |
| 1 | O comando falhou ou ainda não foi implementado |
| 2 | Uso incorreto: nenhum comando, comando desconhecido, flag inválida ou argumento solto (só `secret` e `import report` aceitam argumentos posicionais: a ação e, no `secret`, a chave) |

## Versão

`make build` embute o conteúdo de `VERSION` e o commit curto via `-ldflags` (`main.version` e `main.commit`). Um binário compilado sem o Makefile mostra `dev`.
