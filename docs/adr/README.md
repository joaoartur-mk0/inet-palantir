# Decisões de arquitetura

| ADR | Decisão | Estado |
| --- | --- | --- |
| [0001](0001-monolito-modular.md) | Monólito modular em binário único | aceita |
| [0002](0002-producao-lxc-docker-testes.md) | Produção em LXC; Docker só para testes | aceita |
| [0003](0003-river-postgres.md) | Fila e agendamento com River sobre PostgreSQL | aceita |
| [0004](0004-simulacao-padrao.md) | Simulação como padrão para gravações externas | aceita |
| [0005](0005-coleta-direta-opcional.md) | Coleta direta opcional e desligada por padrão | aceita |
| [0006](0006-documentacao-automatica.md) | Documentação automática: o observado vence no NetBox, exceto nome, tags e agrupamentos | aceita |
| [0007](0007-divergencias-no-postgres.md) | Divergências da importação no PostgreSQL, também em dry-run, com CSV como exportação | aceita (0.5) |
