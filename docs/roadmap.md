# Roadmap de versões

Cada versão fecha um conjunto de tarefas da seção 9 de [desenvolvimento.md](desenvolvimento.md) que entrega algo utilizável. As tarefas são os passos de cada versão: cada uma é um commit (ou PR) registrado em `[Não lançado]` no [CHANGELOG](../CHANGELOG.md).

Uma versão é lançada quando todas as tarefas dela estão prontas, `make check` e `make docker-test` passam e o CHANGELOG foi atualizado; então `VERSION` recebe `X.Y.0`, o `README.md` passa a apontar a nova versão e a tag `vX.Y.0` é criada. Correções em versão já instalada geram patch.

| Versão | Nome | Tarefas | Status |
| --- | --- | --- | --- |
| 0.1 | Fundação | M0.1–M0.4, M0.6 | lançada (v0.1.0, 2026-11-09) |
| 0.2 | Visão observada | M1.1–M1.5 | lançada (v0.2.0, 2026-11-11) |
| 0.3 | Importação inicial | M2.1–M2.5, M0.5 | lançada (v0.3.0, 2026-11-23) |
| 0.4 | Provisionamento | M3.1–M3.5 | lançada (v0.4.0, 2026-11-30) |
| 0.5 | Reconciliação e portal | M4.1–M4.11 | lançada (v0.5.0, 2026-12-01; v0.5.1 e v0.5.2, 2026-12-02; v0.5.3 e v0.5.4, 2026-12-07; v0.5.5, 2026-12-14) |
| 0.6 | Topologia e VLANs (SNMP) | M6.1–M6.4 | em andamento |
| 1.0 | Produção | M6.5, device types detalhados, homologação, `1.0.0-rc.N` | planejada |
| Futuro | Coleta direta (API, SSH, Telnet) | M5.1–M5.5 | depois da 1.0 ([ADR 0008](adr/0008-escopo-1.0-so-snmp.md)) |

## 0.1 · Fundação

Esqueleto executável e ambiente local onde todas as versões seguintes são testadas.

- Tarefas: M0.1 esqueleto e lint (o CI no GitHub Actions entrou na 0.4); M0.2 configuração e segredos; M0.3 migrações e sqlc; M0.4 `serve`, `/healthz`, `/readyz`, River e logs; M0.6 ambiente Docker local.
- Regras cobertas: R10, R13 (padrão desligado na configuração).
- Uso: apenas desenvolvimento; `make docker-up && make docker-seed` sobe tudo do zero.

## 0.2 · Visão observada

Leitura das três fontes e normalização; nada é gravado fora do Palantir.

- Tarefas: M1.1 cliente NetBox e `IntendedStore`; M1.2 observador Netdisco; M1.3 observador LibreNMS; M1.4 `normalize` e desempate; M1.5 `collect --source`.
- Regras cobertas: R2, R9.
- Pré-requisito: contratos em `docs/apis/` (concluído em 2026-11-09: NetBox 4.7.4, Netdisco 2.117000 e LibreNMS 26.10.2, com modelos de resposta observados).
- Uso: `palantir collect --source netdisco|librenms` como ferramenta de diagnóstico.

## 0.3 · Importação inicial

Primeiro valor real: popular o NetBox com o que já existe. Entra também o deploy no LXC, pois é a primeira versão que vale instalar.

- Tarefas: M2.1 mapeamento para objetos NetBox e regras de classificação; M2.2 planilhas CSV de divergências; M2.3 `import --apply` automático; M2.4 `id_map` e custom fields; M2.5 `palantir netbox-init` (cadastro base); M0.5 `package`, `deploy`, `rollback`, o instalador `palantir setup` e os comandos de gerência `palantir secret` e `palantir check`.
- Decisões (ADR 0006): VLAN única por VID, N:N com devices pelas portas; tag `porta-inativa` gerida pelo Palantir; device type mínimo (detalhado na 1.0); tipo de interface deduzido.
- Regras cobertas: R3, R4.
- Objetivo (ADR 0006): o Palantir coleta as fontes, resolve os conflitos e cadastra no NetBox sozinho, sem revisão manual. Planilhas CSV de divergências mostram o que foi resolvido e o que não foi, para aprimorar as regras até a resolução ser 100% automática.
- Uso: no LXC; gravação apenas no NetBox de laboratório até a homologação.

## 0.4 · Provisionamento

O NetBox passa a comandar o LibreNMS e o Netdisco.

- Tarefas: M3.1 webhook; M3.2 `netbox_event`; M3.3 `MonitorRegistry` LibreNMS; M3.4 `TopologyRegistry` Netdisco; M3.5 `post_provision_check` e Telegram.
- Regras cobertas: R6, R7, R8.
- Uso: cadastro no NetBox de laboratório dispara o monitoramento.

## 0.5 · Reconciliação e portal

Fecha o ciclo observado x pretendido, com o portal onde as pendências são decididas.

- Tarefas: M4.1 `reconcile`; M4.2 portal e autenticação, com uma área de gerência (estado das fontes, teste de conexão e troca de credenciais, sobre a mesma lógica de `palantir check` e `palantir secret`); M4.3 aprovação e exceção; M4.4 mapa físico; M4.5 resumo diário; M4.6 divergências da importação no PostgreSQL (ADR 0007); M4.7 conexões no NetBox (wireless links, cable bundles e retirada das conexões ausentes, na 0.5.2); M4.8 cadastro de devices e de perfis de credencial pelo portal (na 0.5.3).
- Regras cobertas: R4, R5.
- Uso: pendências, aprovação com auditoria, mapa físico e resumo no Telegram.

## 0.6 · Topologia e VLANs (SNMP)

A topologia e os caminhos de VLAN a partir do que o Netdisco e o LibreNMS coletam por SNMP: modo e VLANs das portas, enlaces LLDP/CDP e IPs por interface ([ADR 0008](adr/0008-escopo-1.0-so-snmp.md)).

- Tarefas: M6.1 `vlanpath` (origem no gateway observado ou declarada, percurso pelos enlaces); M6.2 findings de VLAN detectáveis por SNMP; M6.3 páginas e mapas de VLAN e da topologia L2, exportação Graphviz e draw.io; M6.4 histórico observado em YAML num repositório Git.
- Regras cobertas: R9, R11.
- Limite: o que o SNMP não informa (service-ports e tradução de VLAN das OLTs, bridge VLAN do RouterOS sem MIB, PPPoE e DHCP) deixa o caminho `partial`, com o motivo; origens PPPoE e DHCP entram como declaradas.

## 1.0 · Produção

- Tarefas: M6.5 retenção, backup e runbook; homologação completa no laboratório; `1.0.0-rc.N` em piloto de 1 a 2 POPs; `1.0.0`.
- Critério: R0–R13 com teste `TestR<n>_...`; restauração de backup testada; runbook revisado pelo NOC.

## Futuro · Coleta direta

Depois da 1.0 ([ADR 0008](adr/0008-escopo-1.0-so-snmp.md)): M5.1–M5.5, como estão em [desenvolvimento.md](desenvolvimento.md), com a dupla habilitação (R13) e a lista de comandos permitidos (R1). Pré-requisito: fixtures anonimizados em `testdata/` (seção 8.2) e acesso liberado nos equipamentos.
