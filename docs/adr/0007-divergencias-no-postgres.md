# ADR 0007: Divergências da importação no PostgreSQL

- Estado: aceita (implementação na 0.5, tarefa M4.6)
- Data: 2026-11-26
- Substitui: o item 4 da [ADR 0006](0006-documentacao-automatica.md) (planilhas de divergências só em CSV)

## Contexto

Na 0.3, cada `palantir import` grava seis CSVs (`devices`, `interfaces`, `vlans`, `ips`, `enlaces`, `nao_resolvidos`) num subdiretório de `import.output_dir`, com o valor de cada fonte, o do NetBox, o escolhido, a regra e a ação. Eles servem para aprimorar as regras até a resolução ser 100% automática (ADR 0006) e provam a R9: nenhuma resolução fica em silêncio.

Arquivos soltos no disco não servem bem a isso: não dá para comparar execuções, consultar um objeto ao longo do tempo nem mostrar as divergências no portal da 0.5. Em dry-run, o uso principal para afinar as regras, a importação nem abre o banco.

## Decisão

1. **As divergências de cada execução vão para o PostgreSQL do Palantir**, em duas tabelas: `import_runs` (início, fim, modo, escopo, fontes que falharam, resumo) e `import_rows` (execução, planilha e as mesmas colunas dos CSVs). O PostgreSQL, e não um banco NoSQL: já está no LXC, com backup, migrações e testes; o `jsonb` cobre o que variar. Um NoSQL seria mais um serviço para operar, sem ganho para esse volume. A execução e as linhas são gravadas numa transação própria, separada da de `pending_items` e `id_map` (decisão da M4.1): uma falha ao registrar a execução não desfaz o que o ciclo já gravou, e vira aviso no resumo (`falha_no_banco`).
2. **Dry-run também grava a execução** (`mode = dry-run`). Gravar no banco do próprio Palantir não é gravação externa: a R2 e a ADR 0004 continuam valendo para NetBox, LibreNMS e Netdisco. Em dry-run, só `import_runs` e `import_rows` são gravados; `pending_items` e `id_map` continuam só no apply.
3. **Os CSVs continuam**, gerados como hoje durante a transição, e passam a sair também do banco (`palantir import report --run N`), iguais byte a byte aos gravados direto.
4. **Retenção:** ficam as últimas 30 execuções (`import.retention_runs`, padrão 30); as mais antigas são apagadas ao fim de cada importação. É limpeza do banco do Palantir, não exclusão no NetBox (a R4 não se aplica).
5. **Gravação em lote** (`COPY` do pgx), com índices por execução e planilha e por objeto: uma importação da frota pode gerar dezenas de milhares de linhas.

## Consequências

- O portal da 0.5 lê as divergências do banco, por execução e por objeto.
- O texto "planilha de divergências" da R5, da R9 e das tarefas M2.1 e M2.2 passa a "registro de divergências" quando a M4.6 for implementada; `cli.md`, `banco.md`, `modulos.md` e `configuracao.md` mudam no mesmo commit.
- O comportamento documentado "em dry-run, nada gravado no banco" (`cli.md`) muda para "em dry-run, só a execução e as divergências no banco do Palantir". O teste `TestR2_` correspondente prova que nada vai ao NetBox.
- O banco cresce com as execuções; a retenção limita o crescimento.
