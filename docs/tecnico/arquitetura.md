# Arquitetura

> Estado: especificado; implementação a partir da 0.1. Especificação: desenvolvimento.md, seções 2 e 4.

## Visão geral

O Palantir é um monólito modular em Go: um único binário com subcomandos (`serve`, `import`, `reconcile`, `collect`, `provision`, `migrate`, `fakeserver`). Migrações, templates e assets do portal ficam embutidos (`embed`). Em produção roda em LXC no Proxmox com systemd e PostgreSQL local; Docker só existe para testes locais.

Papéis das ferramentas integradas:

| Ferramenta | Papel | O Palantir faz |
| --- | --- | --- |
| NetBox | Documentação da rede | Lê tudo; cria e atualiza o que as fontes informam, sem tocar em nome, tags e agrupamentos (R5, ADR 0006); nunca apaga (R4) |
| Netdisco | Topologia L2 e VLAN por porta | Lê; pede descoberta e cadastra enlaces manuais |
| LibreNMS | Estado e monitoramento | Lê; cadastra, desativa e remove devices com carência (R8) |
| Equipamentos | Leitura direta opcional | Só lê, com dupla habilitação (R1, R13) |

## Fluxo de dados

1. **Observar:** Netdisco, LibreNMS e coletores produzem `Observation`.
2. **Normalizar e mesclar:** `normalize` padroniza nomes e junta as observações, guardando a origem de cada dado e aplicando o desempate R9.
3. **Comparar:** `reconcile` compara observado com o pretendido (NetBox) e gera `Change` automática ou `PendingItem`.
4. **Aplicar:** mudanças automáticas e pendências aprovadas vão para o NetBox, respeitando `Mode` (R2).
5. **Provisionar:** `provision` leva ao LibreNMS e ao Netdisco o que o NetBox diz que deve ser monitorado (R7).
6. **Calcular e publicar:** `vlanpath` calcula caminhos; `portal` regenera páginas e mapas; `notify` envia o resumo.

## Princípios

- Somente leitura na rede, garantido pelo código (R1).
- Simulação como padrão: gravações externas exigem `--apply` ou modo `apply` na configuração (R2).
- Idempotência em tudo (R3).
- Fontes e coletores atrás de interfaces (seção 4.3), testáveis com fakes.

Decisões detalhadas em [../adr/](../adr/).
