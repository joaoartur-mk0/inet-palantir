# ADR 0008: Até a 1.0, só SNMP; coleta direta fica para depois

- Estado: aceita
- Data: 2026-12-07
- Substitui em parte: a [ADR 0005](0005-coleta-direta-opcional.md) (a coleta direta continua opcional e desligada, mas sai das versões até a 1.0)

## Contexto

O roadmap punha na 0.6 os coletores diretos (API RouterOS, SSH e, desde a 0.5.3, Telnet nos perfis) junto com os caminhos de VLAN. Os coletores dependem de liberar acesso nos equipamentos, de fixtures reais de cada família e de dependências novas, e nada disso está disponível agora. O objetivo principal do Palantir, preencher ao máximo a documentação da rede no NetBox e extrair dela a topologia, já pode ser atendido com o que o Netdisco e o LibreNMS coletam por SNMP.

## Decisão

1. **Até a 1.0, o Palantir usa só o que o Netdisco e o LibreNMS coletam por SNMP.** As tarefas M5.1–M5.5 (seletor de coleta, `sshexec`, coletores RouterOS, Huawei e ZTE, cobertura por device) ficam para depois da 1.0, como estão especificadas.
2. **A 0.6 passa a ser "Topologia e VLANs (SNMP)":** caminhos de VLAN com origem no gateway observado (interface de VLAN com IP) ou declarada na configuração, findings de VLAN detectáveis por SNMP, páginas e mapas de VLAN e da topologia L2 e histórico em Git (M6.1–M6.4).
3. **Origens PPPoE e DHCP,** que viriam dos coletores, entram como origem declarada. O que o SNMP não informa (service-ports e tradução de VLAN das OLTs, bridge VLAN do RouterOS sem MIB) aparece como caminho `partial`, com o motivo.
4. **R1 e R13 continuam valendo.** Sem coletor, ficam cumpridas por construção: as chaves `collectors.*` seguem desligadas por padrão e nenhum código abre conexão com equipamento.
5. **Os perfis de credencial mantêm SSH e Telnet** (0.5.3): ficam guardados para a coleta direta futura.

## Consequências

- `roadmap.md`, a seção 9 de `desenvolvimento.md` e o `README.md` mudam no mesmo commit.
- Caminhos de VLAN que passam por OLT ou por RB sem dados de VLAN por SNMP terminam `partial`; o portal mostra o motivo, para que fique visível o que a coleta direta acrescentaria depois.
- O indicador de cobertura por device (`snmp`, `snmp + api`, `snmp + ssh`) da M5.5 sai junto com os coletores.
