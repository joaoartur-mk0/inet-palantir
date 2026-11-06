# ADR 0004: Simulação como padrão para gravações externas

- Estado: aceita
- Data: 2026-11-06

## Contexto

Erros de gravação no NetBox, LibreNMS ou Netdisco afetam a operação do NOC.

## Decisão

Toda função que grava fora do Palantir recebe `Mode`; o padrão é `dry-run`. Gravar exige `--apply` ou modo `apply` na configuração do fluxo (R2).

## Consequências

Todo fluxo de escrita tem relatório do que faria. Testes usam fakes que falham se chamados em dry-run.
