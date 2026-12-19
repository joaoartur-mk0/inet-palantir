# Decisões de arquitetura

| ADR | Decisão | Estado |
| --- | --- | --- |
| [0001](0001-monolito-modular.md) | Monólito modular em binário único | aceita |
| [0002](0002-producao-lxc-docker-testes.md) | Produção em LXC; Docker só para testes | aceita |
| [0003](0003-river-postgres.md) | Fila e agendamento com River sobre PostgreSQL | aceita |
| [0004](0004-simulacao-padrao.md) | Simulação como padrão para gravações externas | aceita |
| [0005](0005-coleta-direta-opcional.md) | Coleta direta opcional e desligada por padrão | aceita; adiada para depois da 1.0 pela 0008 |
| [0006](0006-documentacao-automatica.md) | Documentação automática: o observado vence no NetBox, exceto nome, tags e agrupamentos | aceita |
| [0007](0007-divergencias-no-postgres.md) | Divergências da importação no PostgreSQL, também em dry-run, com CSV como exportação | aceita (0.5) |
| [0008](0008-escopo-1.0-so-snmp.md) | Até a 1.0, só SNMP; coleta direta fica para depois | aceita |
| [0009](0009-configuracoes-e-segredos-no-banco.md) | Configurações sem segredo e segredos cifrados no PostgreSQL (`config_storage: database`) | aceita (M4.10) |
| [0010](0010-palantir-gerencia-principal.md) | Palantir como gerência principal: os quatro sistemas sincronizados (R0), CRUD e credenciais por device no portal, exclusão em cascata | aceita (M4.12–M4.17) |
| [0011](0011-device-auth-do-netdisco.md) | O Palantir mantém o `device_auth` do Netdisco por SSH, com a community de cada device (exceção da R10) | aceita (M4.18) |
