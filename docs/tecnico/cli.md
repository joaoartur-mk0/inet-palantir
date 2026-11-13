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
| `provision` | Provisiona um device no LibreNMS e no Netdisco | 0.4 |
| `reconcile` | Um ciclo completo de reconciliação sob demanda | 0.5 |

Comandos previstos e ainda não entregues respondem `não implementado: previsto para a versão X` e saem com código 1.

## Opções comuns

Comandos que leem a configuração aceitam:

| Opção | Padrão |
| --- | --- |
| `--config` | `/etc/inet-palantir/config.yaml` |
| `--secrets` | `/etc/inet-palantir/secrets.yaml` |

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

- **Modo:** `--apply` grava; `--dry-run` simula; sem nenhum dos dois, vale `modes.import` da configuração (padrão `dry-run`), como na ADR 0004. Os dois juntos são erro de uso. Em dry-run, nenhuma requisição de escrita ao NetBox e nada gravado no banco (R2); só as planilhas.
- Em apply: grava no NetBox e, no banco do Palantir, os vínculos entre as ferramentas (`id_map`), os itens não resolvidos (`pending_items`, `kind` `import_*`) e as falhas de leitura por device (finding `collect_failed`, R11). O banco é aberto antes de qualquer gravação, e a gravação nele tem prazo próprio (2 minutos), para registrar o que foi criado mesmo se o `--timeout` acabar durante a gravação no NetBox. Só os findings `collect_failed` abertos pela importação são fechados por ela.
- Planilhas CSV em `--out`, ou em `import.output_dir/<data-hora UTC>`: `devices.csv`, `interfaces.csv`, `vlans.csv`, `ips.csv`, `enlaces.csv` e `nao_resolvidos.csv`, com o valor de cada fonte, o do NetBox, o escolhido, a regra e a ação. Servem para aprimorar as regras, não para aprovar (ADR 0006).
- Saída: mudanças por tipo de objeto e operação, gravadas e não gravadas (com o motivo), itens não resolvidos e o diretório das planilhas. "nada a mudar" quando o NetBox já reflete o observado.
- Com falha de leitura em algum device, as pendências antigas não são fechadas nessa execução: não dá para saber se o problema daquele device sumiu.
- `--device` limita a importação (nome sem caixa e sem domínio, ou IP de gerência). O NetBox é lido inteiro mesmo assim, para casar pelo IP e não duplicar IPs e cabos de devices fora do escopo. Com `--device` ou com uma fonte fora, pendências e findings antigos não são fechados: só uma leitura completa sabe o que sumiu.
- Uma fonte fora: o que foi lido da outra é importado, a fonte aparece como "Fonte indisponível" e o comando sai com código 1. As duas fora: nada é feito.
- Plano recusado inteiro na validação (nada gravado): as planilhas, os não resolvidos e as falhas de leitura são registrados mesmo assim, e o comando sai com código 1.
- Código 1 também quando alguma mudança não foi gravada (o NetBox recusou ou dependia de um objeto que falhou); as demais são gravadas.

## setup

```
palantir setup [--dir /etc/inet-palantir] [--force] [--non-interactive] [--profile producao|testes]
               [--listen ...] [--database-url ...] [--netbox-url ...] [--netbox-user ...]
               [--netdisco-url ...] [--librenms-url ...] [--import-dir ...] [--import-mode dry-run|apply]
```

Instalador. Pergunta o perfil (`producao` grava `env: prod`; `testes`, `env: lab`), os endereços do NetBox, Netdisco e LibreNMS, o banco e o modo padrão da importação (`modes.import`, usado por `palantir import` sem `--apply` nem `--dry-run`), e grava `config.yaml` (0640) e `secrets.yaml` (0600) em `--dir`. O que vier por flag não é perguntado.

- Tokens nunca por flag (ficariam no histórico do shell, R10): pedidos sem eco no terminal ou lidos de `PALANTIR_NETBOX_TOKEN`, `PALANTIR_NETDISCO_TOKEN` e `PALANTIR_LIBRENMS_TOKEN`. O segredo do webhook do NetBox vem de `PALANTIR_NETBOX_WEBHOOK_SECRET` ou é gerado (64 caracteres hexadecimais).
- Com `--force`, os segredos do `secrets.yaml` atual valem como padrão: Enter (ou `--non-interactive` sem a variável) mantém cada token, e o segredo do webhook não muda. Os arquivos novos herdam dono e grupo dos atuais (o serviço continua lendo).
- Os arquivos são gravados com outro nome, validados com o mesmo carregador do `serve` e só então colocados no lugar: configuração inválida nunca substitui a atual. Arquivo existente só é sobrescrito com `--force`.
- `--non-interactive`: usa as flags, os padrões e as variáveis; o que faltar é erro.
- As regras `import.sites` e `import.roles` saem vazias, com exemplos comentados: sem elas, nenhum device novo é criado.

## fakeserver

```
palantir fakeserver [--netdisco :9000] [--librenms :9001] [--fixtures testdata]
```

Só ambiente local. Serve o Netdisco e o LibreNMS falsos a partir dos fixtures anonimizados de `--fixtures/netdisco` e `--fixtures/librenms` (na imagem Docker, `/usr/share/inet-palantir/fixtures`). Não lê `config.yaml` nem `secrets.yaml`.

## Códigos de saída

| Código | Significado |
| --- | --- |
| 0 | Sucesso (inclui `--help` e `--version`) |
| 1 | O comando falhou ou ainda não foi implementado |
| 2 | Uso incorreto: nenhum comando, comando desconhecido, flag inválida ou argumento solto (nenhum subcomando aceita argumentos posicionais) |

## Versão

`make build` embute o conteúdo de `VERSION` e o commit curto via `-ldflags` (`main.version` e `main.commit`). Um binário compilado sem o Makefile mostra `dev`.
