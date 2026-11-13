# Configuração

> Especificação: desenvolvimento.md, seções 3.2, 3.3 e 3.7. Código: `internal/config/`. Exemplos: `deploy/config.example.yaml` e `deploy/secrets.example.yaml`.

O Palantir lê dois arquivos na inicialização:

| Arquivo | Conteúdo | Permissão |
| --- | --- | --- |
| `/etc/inet-palantir/config.yaml` | Tudo que não é segredo | livre (ex.: 0644) |
| `/etc/inet-palantir/secrets.yaml` | Tokens, senhas e comunidades | **0600 ou mais restrita**; senão o Palantir não inicia |

`config.Load` lê os dois, aplica os padrões e valida tudo de uma vez, listando todos os problemas encontrados. **Campos desconhecidos são erro**: um erro de digitação (`colectors:`) não pode desligar uma proteção em silêncio. Pelo mesmo motivo, cada arquivo tem um único documento YAML: um segundo documento depois de `---` é erro, em vez de ser ignorado.

## config.yaml

| Campo | Padrão | Validação |
| --- | --- | --- |
| `env` | — (obrigatório) | `prod`, `lab` ou `local` |
| `listen` | `127.0.0.1:8080` | obrigatório |
| `database_url` | — (obrigatório) | `postgres://`; **sem senha** (ver abaixo) |
| `netbox.url`, `netdisco.url`, `librenms.url` | — (obrigatórios) | URL `http(s)://` completa, sem usuário ou senha |
| `netbox.concurrency`, `netdisco.concurrency`, `librenms.concurrency` | `4`, `2`, `2` | Requisições simultâneas a cada ferramenta; de 1 a 32 (R12) |
| `netbox.timeout`, `netdisco.timeout`, `librenms.timeout` | `30s` | Por requisição, da conexão ao fim da resposta; > 0 e até `5m` (R12) |
| `netbox.service_username` | — (obrigatório) | usuário do Palantir no NetBox; webhooks dele são ignorados (R6) |
| `modes.import`, `modes.provision`, `modes.approve_pending` | `dry-run` | `dry-run` ou `apply` (R2) |
| `collectors.enabled`, `collectors.routeros_api`, `collectors.ssh` | `false` | coleta direta (R13) |
| `collectors.allowed_sites` | `[]` (todos) | restringe a coleta direta a sites |
| `schedules.reconcile`, `collect_routeros`, `collect_huawei` | `1h` | duração Go (`30m`, `1h`); mínimo `1m` (R12) |
| `schedules.collect_zte` | `6h` | idem |
| `schedules.daily_summary` | `08:00` | `HH:MM` |
| `concurrency.collectors` | `8` | ≥ 1 (R12) |
| `concurrency.per_device_timeout` | `60s` | > 0 (R12); também limita o total das leituras de um device num observador |
| `telegram.mode` | `log` | `send` ou `log`; `send` exige `chat_id` e `telegram_bot_token` |
| `telegram.chat_id` | — | |
| `portal.base_url` | — | se preenchido, URL `http(s)://` |
| `portal.output_dir` | `/var/lib/inet-palantir/portal` | obrigatório |
| `import.output_dir` | `/var/lib/inet-palantir/import` | obrigatório; cada execução de `palantir import` grava as planilhas num subdiretório `<data-hora>` (UTC) |
| `import.sites` | `[]` | regras de site, ver abaixo; `site` obrigatório e `name` ou `subnets` |
| `import.roles` | `[]` | regras de role, ver abaixo; `role` obrigatório e `platforms`, `model` ou `name` |

Todos os padrões são os mais seguros: simulação em todos os fluxos (inclusive `approve_pending`, que precisa ser ligado explicitamente com `apply`), coleta direta desligada e Telegram só no log.

### Regras da importação (ADR 0006)

Site e role não vêm de nenhuma fonte. A importação aplica as regras na ordem em que aparecem; a primeira que casar vale. Device sem regra de site ou de role **não é criado**: vai para `nao_resolvidos.csv` e para `pending_items` até a regra ser corrigida. O slug precisa existir no NetBox (o Palantir não cria site nem role).

```yaml
import:
  output_dir: /var/lib/inet-palantir/import
  sites:
    - site: pop-centro            # slug do site no NetBox
      name: "-CENTRO-"            # expressão regular no nome (sem caixa, sem domínio)
      subnets: ["10.1.0.0/24"]    # ou sub-rede do IP de gerência
  roles:
    - { role: rb, platforms: [routeros-v6, routeros-v7] }
    - { role: sw, platforms: [huawei-vrp, datacom-dmos] }
    - { role: olt, platforms: [zte-zxan, zte-titan], model: "^C3" }   # todos os critérios preenchidos precisam casar
```

Expressão inválida, sub-rede inválida ou regra sem critério são erro na carga da configuração.

### Senha do banco

`database_url` não pode conter senha (nem `user:senha@` nem `?password=`). A senha vem de `PGPASSWORD` ou de `~/.pgpass` do usuário `palantir`, ou não existe (autenticação `peer` pelo socket local, o caso do LXC). Assim o `config.yaml` nunca guarda segredo.

## secrets.yaml

| Campo | Obrigatório |
| --- | --- |
| `netbox_token` | sim |
| `netbox_webhook_secret` | sim |
| `netdisco_token` | sim |
| `librenms_token` | sim |
| `telegram_bot_token` | só com `telegram.mode: send` |
| `credential_profiles.<nome>` | não; cada perfil precisa de pelo menos uma credencial |

Perfil de credenciais (referenciado pelo custom field `credential_profile` do device; o NetBox guarda só o nome):

| Bloco | Campos | Validação |
| --- | --- | --- |
| `snmp` | `version`, `community` | só `v2c` por enquanto; `community` obrigatória |
| `routeros` | `user`, `password`, `transport` | `transport`: `api-ssl` ou `rest` |
| `ssh` | `user`, `password` | ambos obrigatórios |

## Tipo `config.Secret` (R10)

Todo valor de `secrets.yaml` é lido como `config.Secret`, que nunca revela o conteúdo:

- `fmt` com qualquer verbo, `slog` (texto ou JSON), `encoding/json`, `encoding.TextMarshaler` e YAML mostram `[REDIGIDO]`.
- O valor fica numa closure; mesmo um `Secret` em campo não exportado aparece só como endereço de função.
- O único acesso é `Reveal()`, usado apenas no cliente que envia a credencial.
- Erros de leitura do `secrets.yaml` informam só o número da linha, nunca o valor lido.

## Coleta direta (R13)

`Collectors.Allows(método, site)` é a parte de configuração da dupla habilitação: só devolve verdadeiro com `collectors.enabled`, o método ligado (`routeros_api` para `api`, `ssh` para `ssh`) e o site em `allowed_sites` (quando a lista não está vazia). O custom field `palantir_collect` do device é conferido pelo seletor de coleta (versão 0.6).
