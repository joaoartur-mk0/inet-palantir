# Linha de comando

> Especificação: desenvolvimento.md, seção 6.4. Código: `cmd/palantir/`.

O Palantir é um binário único com subcomandos. Uso geral:

```
palantir <comando> [opções]
palantir --help        # lista os comandos
palantir --version     # versão e commit embutidos no build
```

## Comandos

| Comando | O que faz | Disponível em |
| --- | --- | --- |
| `serve` | API, portal e workers | 0.1 |
| `migrate` | Migrações do Palantir e do River | 0.1 |
| `fakeserver` | Simula Netdisco, LibreNMS e RouterOS (só ambiente local) | 0.1 |
| `collect` | Coleta e imprime a observação normalizada | 0.2 |
| `import` | Importação inicial para o NetBox (simulação por padrão) | 0.3 |
| `provision` | Provisiona um device no LibreNMS e no Netdisco | 0.4 |
| `reconcile` | Um ciclo completo de reconciliação sob demanda | 0.5 |

Comandos previstos e ainda não entregues respondem `não implementado: previsto para a versão X` e saem com código 1.

## Códigos de saída

| Código | Significado |
| --- | --- |
| 0 | Sucesso (inclui `--help` e `--version`) |
| 1 | O comando falhou ou ainda não foi implementado |
| 2 | Uso incorreto: nenhum comando ou comando desconhecido |

## Versão

`make build` embute o conteúdo de `VERSION` e o commit curto via `-ldflags` (`main.version` e `main.commit`). Um binário compilado sem o Makefile mostra `dev`.
