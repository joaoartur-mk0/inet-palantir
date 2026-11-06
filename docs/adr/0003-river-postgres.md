# ADR 0003: Fila e agendamento com River sobre PostgreSQL

- Estado: aceita
- Data: 2026-11-06

## Contexto

O sistema precisa de jobs periódicos, retentativas e unicidade, sem adicionar infraestrutura.

## Decisão

Usar River, que guarda a fila no próprio PostgreSQL do Palantir.

## Consequências

Sem Redis. Fila e dados ficam no mesmo backup. A carga de jobs é limitada pela capacidade do PostgreSQL, suficiente para o volume previsto.
