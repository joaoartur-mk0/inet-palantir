# Arquitetura

> Estado: implementado até a 0.5.5, mais o que está em `[Não lançado]` no [CHANGELOG](../../CHANGELOG.md). Especificação: desenvolvimento.md, seções 2 e 4.

## Visão geral

O Palantir é um monólito modular em Go: um único binário com subcomandos (`serve`, `import`, `reconcile`, `collect`, `provision`, `migrate`, `fakeserver`). Migrações, templates e assets do portal ficam embutidos (`embed`). Em produção roda em LXC no Proxmox com systemd e PostgreSQL local; Docker só existe para testes locais.

Papéis das ferramentas integradas:

| Ferramenta | Papel | O Palantir faz |
| --- | --- | --- |
| Palantir (portal) | Gerência principal: cadastro dos devices e credenciais | É a fonte de quais devices existem e dos campos do portal (R0, ADR 0010) |
| NetBox | Documentação da rede e cadastro base (sites, roles, tipos) | Lê tudo; cria e atualiza os devices do cadastro e grava neles o que as fontes informam (R5, ADR 0006 e 0010); só apaga o device excluído pelo portal (R4) |
| Netdisco | Topologia L2 e VLAN por porta | Lê; pede descoberta, remove o device excluído e, se ligado, mantém o `device_auth` (ADR 0011) |
| LibreNMS | Estado e monitoramento | Lê; cadastra, reativa, desativa e remove devices ([provisionamento.md](provisionamento.md), R8) |
| Equipamentos | Leitura direta opcional, depois da 1.0 (ADR 0008) | Hoje, nenhuma conexão; quando houver, só lê, com dupla habilitação (R1, R13) |

## Fluxo de dados

1. **Observar:** Netdisco e LibreNMS produzem `Observation`.
2. **Normalizar e mesclar:** `normalize` padroniza nomes e junta as observações, guardando a origem de cada dado e aplicando o desempate R9.
3. **Comparar:** `importer.Build` compara o observado com o NetBox e o cadastro, e gera o plano (`Change`) e os itens que viram pendência. O job `reconcile` repete esse ciclo.
4. **Aplicar:** mudanças automáticas e pendências aprovadas vão para o NetBox, respeitando `Mode` (R2).
5. **Provisionar:** `provision` leva ao LibreNMS e ao Netdisco os devices do cadastro que devem ser monitorados (R7).
6. **Calcular e publicar:** `vlanpath` calcula caminhos; `portal` monta páginas e mapas a partir do banco; `notify` envia o resumo.

## Princípios

- Somente leitura na rede, garantido pelo código (R1).
- Simulação como padrão: gravações externas exigem `--apply` ou modo `apply` na configuração (R2).
- Idempotência em tudo (R3).
- Fontes e coletores atrás de interfaces (seção 4.3), testáveis com fakes.

Decisões detalhadas em [../adr/](../adr/).
