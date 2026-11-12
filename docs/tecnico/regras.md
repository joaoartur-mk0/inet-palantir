# Regras R1–R13

> Especificação: desenvolvimento.md, seção 7. Esta tabela é atualizada a cada tarefa que implementa ou testa uma regra.

| # | Regra | Onde é garantida | Teste | Versão |
| --- | --- | --- | --- | --- |
| R1 | Nada é escrito em equipamento de rede | — | — | 0.6 |
| R2 | Toda gravação externa respeita `Mode` | — | — | 0.2 |
| R3 | Idempotência | `store.Migrate`; `UpsertIDMap` (`ON CONFLICT`, nulos não apagam) | `TestR3_MigrateDuasVezesNaoMudaNada`, `TestR3_UpsertIDMapIdempotente` | 0.1 (banco), 0.3 (importação) |
| R4 | O Palantir nunca apaga objeto do NetBox | — | — | 0.3 |
| R5 | O observado vence, exceto nos campos protegidos (ADR 0006) | — | — | 0.3 (importação), 0.5 (reconciliação) |
| R6 | Webhook do usuário de serviço é ignorado | — | — | 0.4 |
| R7 | Pré-requisitos para provisionar | — | — | 0.4 |
| R8 | Remoção só após carência | — | — | 0.4 |
| R9 | Ordem de desempate entre observadores | — | — | 0.2 |
| R10 | Segredos nunca em log, banco ou Git | `config.Secret`; erros do `secrets.yaml` só com linha; `database_url` sem senha | `TestR10_SegredoNaoApareceEmFormatacao`, `TestR10_SegredoNaoApareceEmLog`, `TestR10_SegredoNaoApareceEmJSON`, `TestR10_SegredoNaoApareceEmErro` | 0.1 |
| R11 | Falha parcial não derruba o ciclo | — | — | 0.6 |
| R12 | Carga controlada na rede | validação de `schedules` (mínimo 1m) e `concurrency` em `config.Validate` | `TestR12_ConfigRecusaCargaSemLimite` | 0.1 (configuração), 0.6 (coletores) |
| R13 | Coleta direta só com dupla habilitação | `config.Collectors.Allows` (parte da configuração; padrão desligado) | `TestR13_ConfigVaziaDesligaColetaDireta`, `TestR13_ColetaDiretaExigeChaveGeralEMetodo` | 0.1 (configuração), 0.6 (seletor e conexão) |
