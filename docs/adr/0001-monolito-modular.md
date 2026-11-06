# ADR 0001: Monólito modular em binário único

- Estado: aceita
- Data: 2026-11-06

## Contexto

O sistema integra três ferramentas, coleta equipamentos e serve um portal, operado por uma equipe pequena de NOC em um LXC.

## Decisão

Um binário Go com subcomandos e módulos internos de fronteiras claras (`internal/`). Migrações, templates e assets embutidos com `embed`.

## Consequências

Deploy é um arquivo; rollback é trocar o binário. As fronteiras entre módulos dependem de disciplina (interfaces da seção 4.3), não de processos separados.
