# Regras R1–R13

> Especificação: desenvolvimento.md, seção 7. Esta tabela é atualizada a cada tarefa que implementa ou testa uma regra.

| # | Regra | Onde é garantida | Teste | Versão |
| --- | --- | --- | --- | --- |
| R1 | Nada é escrito em equipamento de rede | — | — | 0.6 |
| R2 | Toda gravação externa respeita `Mode` | `netbox.Store.Apply`: em dry-run nenhuma requisição; `palantir import` sem `--apply` não grava no NetBox nem no banco | `TestR2_DryRunNaoChamaAPI`, `TestR2_ImportDryRunNaoChamaNetBox` | 0.3 |
| R3 | Idempotência | `store.Migrate`; `UpsertIDMap` (`ON CONFLICT`, nulos não apagam) | `TestR3_MigrateDuasVezesNaoMudaNada`, `TestR3_UpsertIDMapIdempotente`, `TestR3_ImportDuasVezesNaoMudaNada`, `TestR3_ApplyDuasVezesEnviaOMesmoPatch`, `TestR3_PendenciasDaImportacaoIdempotentes`; reimportação sem mudanças no `make docker-test` | 0.1 (banco), 0.3 (importação) |
| R4 | O Palantir nunca apaga objeto do NetBox | `model.Op` só tem criar e atualizar; cliente gerado sem rota de exclusão; o não observado só vai para a planilha; cabo divergente vira item não resolvido | `TestR4_ImportNuncaApaga`, `TestR4_ApplyNuncaApagaNemSubstitui`, `TestR4_ClienteSemRotaDeExclusao`; contagem de devices no `make docker-test` | 0.3 |
| R5 | O observado vence, exceto nos campos protegidos (ADR 0006) | `model.ProtectedFields`; `importer.Build` não gera mudança em campo protegido; `Apply` recusa o lote (`ErrProtectedField`); tags da interface: só `porta-inativa` muda | `TestR5_CamposProtegidosNaoMudam`, `TestR5_ApplyRecusaCampoProtegido` | 0.3 (importação), 0.5 (reconciliação) |
| R6 | Webhook do usuário de serviço é ignorado | — | — | 0.4 |
| R7 | Pré-requisitos para provisionar | — | — | 0.4 |
| R8 | Remoção só após carência | — | — | 0.4 |
| R9 | Ordem de desempate entre observadores | `normalize.Merge` registra toda divergência; a importação leva cada uma para a planilha, com o valor de cada fonte e a regra | `TestR9_TodaResolucaoVaiParaPlanilha` e os testes de `normalize` | 0.2 (mescla), 0.3 (planilhas) |
| R10 | Segredos nunca em log, banco ou Git | `config.Secret`; erros do `secrets.yaml` só com linha; `database_url` sem senha | `TestR10_SegredoNaoApareceEmFormatacao`, `TestR10_SegredoNaoApareceEmLog`, `TestR10_SegredoNaoApareceEmJSON`, `TestR10_SegredoNaoApareceEmErro` | 0.1 |
| R11 | Falha parcial não derruba o ciclo | Observadores: falha num device vira `Failure`; `Apply`: objeto que falha não para os outros; `palantir import` grava o finding `collect_failed` | `TestR11_FalhaNumDeviceNaoParaImportacao`, `TestR11_FindingCollectFailed` | 0.3 (importação), 0.6 (coletores) |
| R12 | Carga controlada na rede | validação de `schedules` (mínimo 1m) e `concurrency` em `config.Validate` | `TestR12_ConfigRecusaCargaSemLimite` | 0.1 (configuração), 0.6 (coletores) |
| R13 | Coleta direta só com dupla habilitação | `config.Collectors.Allows` (parte da configuração; padrão desligado) | `TestR13_ConfigVaziaDesligaColetaDireta`, `TestR13_ColetaDiretaExigeChaveGeralEMetodo` | 0.1 (configuração), 0.6 (seletor e conexão) |
