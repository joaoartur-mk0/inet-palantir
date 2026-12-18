# Configuração

> Especificação: desenvolvimento.md, seções 3.2, 3.3 e 3.7. Código: `internal/config/`. Exemplos: `deploy/config.example.yaml` e `deploy/secrets.example.yaml`.

O Palantir lê dois arquivos na inicialização:

| Arquivo | Conteúdo | Permissão |
| --- | --- | --- |
| `/etc/inet-palantir/config.yaml` | Tudo que não é segredo | livre (ex.: 0644) |
| `/etc/inet-palantir/secrets.yaml` | Tokens, senhas e comunidades | **0600 ou mais restrita**; senão o Palantir não inicia |

`config.Load` lê os dois, aplica os padrões e valida tudo de uma vez, listando todos os problemas encontrados. **Campos desconhecidos são erro**: um erro de digitação (`colectors:`) não pode desligar uma proteção em silêncio. Pelo mesmo motivo, cada arquivo tem um único documento YAML: um segundo documento depois de `---` é erro, em vez de ser ignorado.

## Configurações no banco (`config_storage`, ADR 0009)

Com `config_storage: database` no `config.yaml`, os grupos `modes`, `schedules`, `concurrency`, `provision`, `reconcile`, `import`, `vlanpath` e `telegram` passam a valer da tabela `settings` do PostgreSQL, editada pela gerência do portal, com histórico de quem mudou e quando (`settings_history`). O padrão é `file`: tudo continua vindo dos arquivos.

- **Semeadura:** na primeira carga com `database`, cada um desses grupos que o `config.yaml` define e o banco ainda não tem é copiado para o banco (autor `semeadura`). Rodar de novo não muda nada (R3).
- **Depois disso, vale o banco.** Um grupo que continuar no `config.yaml` com outro valor é ignorado, com o aviso `grupo do config.yaml ignorado` no log. Remova-o do arquivo para não confundir.
- **Validação igual à do arquivo:** um grupo é gravado inteiro, validado com a configuração toda; campo desconhecido é erro, e um campo ausente vale o padrão (o mais seguro).
- **Ficam sempre no `config.yaml`:** `env`, `listen`, `config_storage`, `database_url`, `trusted_proxies`, `netbox`, `netdisco`, `librenms`, `portal` e `collectors` (a coleta direta pede habilitação fora do portal, R13).
- Todo subcomando que lê a configuração precisa do banco migrado (`palantir migrate`); sem ele, a carga falha com a causa.
- **Quando vale:** o `serve` relê os grupos do banco no começo de cada ciclo do reconcile, de cada job de provisionamento e de cada conferência, e a cada aprovação ou cadastro pelo portal. Um modo, uma regra de site ou role, uma origem de VLAN ou uma carência trocados valem no ciclo seguinte, **sem reiniciar**. Só mudam ao reiniciar: `schedules` (intervalos e horário do resumo), `concurrency`, `provision.concurrency`, `provision.job_timeout`, `reconcile.job_timeout` e `telegram`. Se a releitura falhar (banco fora ou valor que a validação recusa), segue a última configuração válida, com o aviso `segue a última válida` no log (R11).

## config.yaml

| Campo | Padrão | Validação |
| --- | --- | --- |
| `env` | — (obrigatório) | `prod`, `lab` ou `local` |
| `listen` | `127.0.0.1:8080` | obrigatório |
| `config_storage` | `file` | `file` (tudo nos arquivos) ou `database` (grupos de configuração e segredos no banco; [acima](#configurações-no-banco-config_storage-adr-0009)) |
| `trusted_proxies` | `["127.0.0.1", "::1"]` | IPs ou sub-redes dos proxies reversos cujo `X-Forwarded-For` vale como origem ([webhook](webhook.md#origem-atrás-do-proxy)) |
| `database_url` | — (obrigatório) | `postgres://`; **sem senha** (ver abaixo) |
| `netbox.url`, `netdisco.url`, `librenms.url` | — (obrigatórios) | URL `http(s)://` completa, sem usuário ou senha |
| `netbox.concurrency`, `netdisco.concurrency`, `librenms.concurrency` | `4`, `2`, `2` | Requisições simultâneas a cada ferramenta; de 1 a 32 (R12) |
| `netbox.timeout`, `netdisco.timeout`, `librenms.timeout` | `30s` | Por requisição, da conexão ao fim da resposta; > 0 e até `5m` (R12) |
| `netdisco.auth` | `token` | `token` (chave fixa `netdisco_token`) ou `login` (usuário e senha; ver [Netdisco](#netdisco)) |
| `netbox.service_username` | — (obrigatório) | usuário do Palantir no NetBox; webhooks dele são ignorados (R6) |
| `netbox.webhook_sources` | `[]` | IPs ou sub-redes de onde o NetBox envia o webhook (IP sozinho vale `/32`); vazio recusa todo webhook, e o `serve` avisa no log |
| `modes.import`, `modes.provision`, `modes.approve_pending`, `modes.reconcile` | `dry-run` | `dry-run` ou `apply` (R2). Com `env: local`, `modes.provision: apply` só com `netdisco.url` e `librenms.url` nos fakes (`http://fakes:...`) |
| `provision.concurrency` | `4` | jobs de provisionamento ao mesmo tempo (fila `provision`); de 1 a 32 (R12) |
| `provision.job_timeout` | `5m` | prazo de cada job de provisionamento; > 0 e até `30m` (R12) |
| `provision.retry_max` | `6h` | maior espera entre tentativas de um device que ainda não chegou às duas ferramentas (`provision_retry`, M4.11): 5 min, 15 min, 1 h e depois este valor, sem limite de tentativas; entre `15m` e `24h` (R12) |
| `provision.removal_grace` | `168h` | carência entre desativar e remover do LibreNMS e do Netdisco ([provisionamento](provisionamento.md#carência-r8)); mínimo `1h` (R8) |
| `collectors.enabled`, `collectors.routeros_api`, `collectors.ssh` | `false` | coleta direta (R13) |
| `collectors.allowed_sites` | `[]` (todos) | restringe a coleta direta a sites |
| `reconcile.job_timeout` | `10m` | prazo de cada ciclo do job reconcile; maior que zero, no máximo `1h` (R12) |
| `reconcile.link_absence_grace` | `24h` | quanto tempo uma conexão do NetBox (cabo ou wireless link) fica sem ser vista antes de passar para `decommissioning` (M4.7); nunca é apagada (R4). Pelo menos `1h`. Atenção: só conta ausência em device que informa vizinhos (LLDP, CDP, MNDP), mas não confere porta a porta. Uma conexão numa porta sem LLDP (ou um wireless link entre rádios que não mandam LLDP pelo enlace) é vista como ausente e retirada depois do prazo; nesse caso, ligue o LLDP nas portas ou aumente a carência |
| `schedules.reconcile` | `2m` | intervalo do reconcile agendado (decisão de 2026-11-30), além do ciclo 2 minutos depois de cada evento do NetBox; duração Go; mínimo `1m` (R12) |
| `schedules.collect_routeros`, `collect_huawei` | `1h` | duração Go (`30m`, `1h`); mínimo `1m` (R12) |
| `schedules.collect_zte` | `6h` | idem |
| `schedules.daily_summary` | `08:00` | `HH:MM`, no fuso do LXC; horário do resumo diário ([jobs.md](jobs.md#resumo-diário-05)) |
| `concurrency.collectors` | `8` | ≥ 1 (R12) |
| `concurrency.per_device_timeout` | `60s` | > 0 (R12); também limita o total das leituras de um device num observador |
| `telegram.mode` | `log` | `send` ou `log`; `send` exige `chat_id` e `telegram_bot_token` |
| `telegram.chat_id` | — | |
| `portal.base_url` | — | se preenchido, URL `http(s)://` |
| `portal.output_dir` | `/var/lib/inet-palantir/portal` | obrigatório |
| `portal.sources` | — | IPs ou sub-redes de onde o portal aceita acesso (a rede do NOC), além da restrição no Caddy; vazio aceita qualquer origem que passe pelo proxy |
| `portal.auth.mode` | `proxy` | quem autentica o portal: `proxy` (o proxy reverso pede a senha e repassa o usuário; recomendado em produção) ou `basic` (o próprio Palantir pede usuário e senha, contra `portal_users` do `secrets.yaml`, para acesso direto pelo IP sem proxy). `basic` exige pelo menos um usuário ([portal.md](portal.md#autenticação-e-papéis)) |
| `portal.auth.user_header` | `X-Forwarded-User` | cabeçalho com o usuário autenticado pelo proxy (o Caddy repassa o do `basic_auth`); só vale numa conexão de `trusted_proxies`, e só com `mode: proxy` |
| `portal.auth.approver_users` | — | usuários com o papel approver (aprovar, exceção, reconcile, credenciais); os demais autenticados são viewer |
| `portal.auth.dev_user` | — | usuário sem proxy, só com `env: local` (ambiente Docker); ignorado com `mode: basic` |
| `import.output_dir` | `/var/lib/inet-palantir/import` | obrigatório; cada execução de `palantir import` grava as planilhas num subdiretório `<data-hora>` (UTC) |
| `import.retention_runs` | `30` | quantas execuções de cada gatilho (`import`, `reconcile-agendado`, `reconcile-evento`, `reconcile-manual`) ficam no banco (ADR 0007); as mais antigas, com as linhas, são apagadas ao fim de cada ciclo, menos as que guardam as linhas de uma que ficou. Pelo menos 1 |
| `import.sites` | `[]` | regras de site, ver abaixo; `site` obrigatório e `name` ou `subnets` |
| `import.roles` | `[]` | regras de role, ver abaixo; `role` obrigatório e `platforms`, `model` ou `name` |
| `vlanpath.origins` | `[]` | origens de VLAN que o SNMP não mostra (PPPoE, DHCP), ver abaixo; `vlan` (1–4094) e `device` obrigatórios |

Todos os padrões são os mais seguros: simulação em todos os fluxos (inclusive `approve_pending`, que precisa ser ligado explicitamente com `apply`), coleta direta desligada e Telegram só no log.

### Regras da importação (ADR 0006)

Site e role não vêm de nenhuma fonte. A importação aplica as regras na ordem em que aparecem; a primeira que casar vale. Device sem regra de site ou de role **não é criado**: vai para `nao_resolvidos.csv` e para `pending_items` até a regra ser corrigida ou um approver escolher site e role no portal ([portal.md](portal.md#decisões-sobre-pendências)). A escolha do portal vale antes das regras, só na criação. O slug precisa existir no NetBox. Os sites são criados à mão; as roles citadas aqui são criadas pelo `palantir netbox-init` ([cli.md](cli.md#netbox-init)).

```yaml
import:
  output_dir: /var/lib/inet-palantir/import
  sites:
    - site: pop-centro            # slug do site no NetBox
      name: "-CENTRO-"            # expressão regular no nome (sem caixa, sem domínio)
      subnets: ["10.1.0.0/24", "10.2.0.7"]  # ou sub-rede do IP de gerência; IP sozinho vale /32
  roles:
    - { role: rb, platforms: [routeros-v6, routeros-v7] }
    - { role: sw, platforms: [huawei-vrp, datacom-dmos] }
    - { role: olt, platforms: [zte-zxan, zte-titan], model: "^C3" }   # todos os critérios preenchidos precisam casar
```

Expressão inválida, sub-rede inválida, `site` ou `role` que não é slug do NetBox (letras, números, `-` e `_`) ou regra sem critério são erro na carga da configuração. Em `subnets`, um IP sem máscara vale como `/32` (IPv4) ou `/128` (IPv6); IPv4 escrito como IPv6 mapeado (`::ffff:10.0.0.0/120`) vale como o IPv4 equivalente.

### Origens de VLAN (M6.1)

O `internal/vlanpath` acha sozinho a origem de uma VLAN quando um device tem IP numa interface que diz o VID (`vlan100`, `Vlanif100`, `ether1.100`). PPPoE, DHCP ou origens que o SNMP não mostra são declarados em `vlanpath.origins`:

```yaml
vlanpath:
  origins:
    - { vlan: 100, device: rb-centro-01, interface: ether1, kind: pppoe }
    - { vlan: 200, device: rb-centro-01 }   # kind padrão: declarada
```

`vlan` de 1 a 4094 e `device` são obrigatórios; `kind` é `pppoe`, `dhcp` ou `declarada`. A mesma origem repetida é erro na carga. O padrão é `origins: []`. O `device` é comparado como entre as fontes (sem caixa e sem domínio) e a `interface` passa pelo nome canônico da platform; um device que não está entre os observados aparece como motivo no caminho da VLAN.

### Netdisco

Duas formas de autenticação (`netdisco.auth`):

- `token` (padrão): a chave fixa `netdisco_token` do `secrets.yaml`. Use com a conta de serviço de token permanente (`allow_permanent_tokens` no Netdisco; ver `docs/apis/netdisco/README.md`). Uma chave temporária expira e o Netdisco passa a responder 401.
- `login`: `netdisco_username` e `netdisco_password` de um usuário **sem admin**, só leitura. O Palantir obtém a chave em `POST /login` (HTTP Basic) e a guarda só em memória (R10). Quando o Netdisco responde 401, faz login de novo uma vez e repete a requisição; uma segunda recusa vira erro, sem laço (R12). Requisições simultâneas compartilham um único login. Usuário ou senha recusados (401 ou 403 no `/login`) suspendem o login por 5 minutos, para não bloquear a conta; outra falha de login (5xx, rede, timeout), por 30 segundos. Logins por chave recusada acontecem no máximo um a cada 30 segundos: uma chave recusada antes disso (rota sem permissão para o usuário, ou outro processo com o mesmo usuário) não provoca outro login; aquela requisição falha e a chave continua valendo para as outras. Durante uma renovação, e se ela falhar, a chave atual continua sendo usada. Um login por vez: quem precisa de chave durante o login espera por ele só até o próprio prazo, e o login tem o prazo de `netdisco.timeout`. O Palantir nunca chama `GET /logout`. Se cada login invalidar a chave anterior do mesmo usuário, um comando manual derruba a chave do `serve` (e vice-versa): por isso os comandos manuais podem usar outro usuário, `netdisco_cli_username` (decisão de 2026-11-23).

```yaml
# config.yaml
netdisco:
  url: https://netdisco.example
  auth: login
# secrets.yaml
netdisco_username: "palantir-leitura"
netdisco_password: "..."
```

### device_auth do Netdisco (M4.18, ADR 0011)

`netdisco.device_auth` liga a manutenção, pelo Palantir, do bloco `# BEGIN palantir` / `# END palantir` no `device_auth` do `deployment.yml` do Netdisco: uma entrada por device do cadastro ativo, com Monitorar e SNMP v1/v2c, com `tag: palantir-<id do cadastro>`, `only: <IP de gerência>` e a community do device. Devices com SNMP v3 ficam fora (o log avisa). Desligado por padrão: o `device_auth` continua manual e o discover não espera nada.

| Campo | Padrão | Uso |
| --- | --- | --- |
| `enabled` | `false` | liga o job `netdisco_auth` e a espera do discover |
| `host` | — | `host` ou `host:porta` do SSH do servidor do Netdisco (porta 22) |
| `user` | — | usuário de serviço no host, só com o sudo dos comandos abaixo |
| `file` | — | caminho absoluto do `deployment.yml` |
| `file_owner` | `netdisco` | usuário (e grupo) do Netdisco, dono do arquivo |
| `key_file` | — | chave privada SSH (0600; recusada se legível por outros) |
| `known_hosts` | — | chave do host fixada; sem ela, nada conecta |
| `service` | `netdisco-backend` | unidade systemd reiniciada depois de gravar |
| `timeout` | `30s` | prazo de cada conexão e de seus comandos (máximo 5 min, R12) |
| `restart_interval` | `10m` | menor intervalo entre reinícios (mínimo 1 min) e entre conferências do arquivo sem mudança no cadastro |

Os caminhos, usuários e a unidade entram nos comandos remotos: só aceitam letras, dígitos, `.`, `_`, `-`, `/` (e `@` na unidade), sem `..`. A gravação e o reinício seguem `modes.provision` (R2). Instalação no host do Netdisco em [deploy-lxc.md](../operacao/deploy-lxc.md#device_auth-do-netdisco-m418).

```yaml
netdisco:
  device_auth:
    enabled: true
    host: "netdisco.example:22"
    user: "palantir"
    file: "/home/netdisco/environments/deployment.yml"
    file_owner: "netdisco"
    key_file: "/etc/inet-palantir/netdisco_ed25519"
    known_hosts: "/etc/inet-palantir/netdisco_known_hosts"
```

### Senha do banco

`database_url` não pode conter senha (nem `user:senha@` nem `?password=`). A senha vem de `PGPASSWORD` ou de `~/.pgpass` do usuário `palantir`, ou não existe (autenticação `peer` pelo socket local, o caso do LXC). Assim o `config.yaml` nunca guarda segredo.

## secrets.yaml

| Campo | Obrigatório |
| --- | --- |
| `netbox_token` | sim |
| `netbox_webhook_secret` | sim |
| `netdisco_token` | com `netdisco.auth: token` (padrão) |
| `netdisco_username`, `netdisco_password` | com `netdisco.auth: login`; o usuário não pode ter `:` e é usado sem espaços nas pontas. Grave os dois juntos: `palantir secret set netdisco_username netdisco_password` |
| `netdisco_cli_username`, `netdisco_cli_password` | opcionais, com `netdisco.auth: login`: usuário dos comandos manuais (`import`, `collect`, `check`), diferente do `netdisco_username`, que fica para o `serve`. Sem eles, o comando usa o usuário do `serve` e avisa no log. Os dois juntos |
| `librenms_token` | sim |
| `telegram_bot_token` | só com `telegram.mode: send` |
| `credential_profiles.<nome>` | não; cada perfil precisa de pelo menos uma credencial |
| `portal_users.<nome>` | com `portal.auth.mode: basic`, pelo menos um. Valor: o hash bcrypt da senha, nunca a senha; grave com `palantir secret set-user <nome>`. Nome com letras, números, ponto, hífen e sublinhado |

Perfil de credenciais (referenciado pelo custom field `credential_profile` do device; o NetBox guarda só o nome):

| Bloco | Campos | Validação |
| --- | --- | --- |
| `snmp` | `version`, `community` | só `v2c` por enquanto; `community` obrigatória |
| `routeros` | `user`, `password`, `transport` | `transport`: `api-ssl` ou `rest` |
| `ssh` | `user`, `password` | ambos obrigatórios |
| `telnet` | `user`, `password` | ambos obrigatórios; guardado para a coleta da 0.6 (use um usuário só de leitura) |

Os perfis também podem ser criados e editados na gerência do portal ([portal.md](portal.md#gerência)).

Para trocar um valor sem editar o arquivo: `palantir secret set <chave>` (ver [cli.md](cli.md#secret)).

### Segredos no banco (`config_storage: database`, R10)

Com `config_storage: database`, os segredos acima ficam na tabela `secrets` do PostgreSQL, **sempre cifrados**:

- **Cifra:** AES-256-GCM da biblioteca padrão, com nonce aleatório a cada gravação. Cada chave de primeiro nível (`netbox_token`, `credential_profiles`, `portal_users`...) é uma linha, e o nome da linha é o dado autenticado: um valor copiado para outra linha não abre.
- **Chave mestra:** `/etc/inet-palantir/master.key` (`--master-key` ou `PALANTIR_MASTER_KEY_FILE`), 64 dígitos hexadecimais, permissão 0600, dona do usuário do serviço. Nunca vai para o banco, o log ou o pacote. Sem ela, ou com permissão mais aberta, o Palantir não inicia. O `install.sh` e o `update.sh` criam a chave se ela não existir (`palantir secret init-key`), sem nunca sobrescrever.
- **Backup:** o dump do banco leva só valores cifrados. **Guarde uma cópia da chave mestra fora do servidor**: sem ela, os segredos precisam ser informados de novo.
- **Primeira carga:** com o banco sem nenhum segredo, o `secrets.yaml` (`--secrets`) é importado já cifrado (autor `semeadura`), e o log pede para apagar o arquivo. Depois disso ele não é mais lido.
- **Troca:** `palantir secret set`, `set-user` e a gerência do portal gravam no banco, com a mesma validação da configuração inteira; só as linhas que mudaram são recifradas. `secrets_history` guarda quem mudou o quê e quando, nunca o valor. O portal e a API nunca devolvem um segredo.
- **Rotação:** `palantir secret rotate-key` gera uma chave nova, recifra todos os segredos numa transação e põe a nova no lugar, guardando a anterior como `master.key.old-<data>`. Se o banco falhar, nada muda.

## Tipo `config.Secret` (R10)

Todo valor de `secrets.yaml` é lido como `config.Secret`, que nunca revela o conteúdo:

- `fmt` com qualquer verbo, `slog` (texto ou JSON), `encoding/json`, `encoding.TextMarshaler` e YAML mostram `[REDIGIDO]`.
- O valor fica numa closure; mesmo um `Secret` em campo não exportado aparece só como endereço de função.
- O único acesso é `Reveal()`, usado apenas no cliente que envia a credencial.
- Erros de leitura do `secrets.yaml` informam só o número da linha, nunca o valor lido.

## Coleta direta (R13)

`Collectors.Allows(método, site)` é a parte de configuração da dupla habilitação: só devolve verdadeiro com `collectors.enabled`, o método ligado (`routeros_api` para `api`, `ssh` para `ssh`) e o site em `allowed_sites` (quando a lista não está vazia). O custom field `palantir_collect` do device é conferido pelo seletor de coleta (versão 0.6).
