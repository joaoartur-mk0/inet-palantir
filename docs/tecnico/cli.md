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
| `collect` | Coleta e imprime a observação normalizada | 0.2 |
| `import` | Importação inicial para o NetBox (simulação por padrão) | 0.3 |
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
