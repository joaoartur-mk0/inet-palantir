# ADR 0006: Documentação automática, o observado vence no NetBox

- Estado: aceita
- Data: 2026-11-12
- Substitui: a regra R5 original (lista fechada de campos automáticos) e a revisão manual da importação (M2.2)

## Contexto

A especificação original tratava o NetBox como cadastro mantido à mão. O Palantir só alterava cinco campos (`serial`, firmware, `last_seen`, `librenms_id`, `netdisco_ip`), e todo o resto virava pendência para decisão humana. A importação inicial gerava um relatório para o NOC revisar device por device.

O objetivo do sistema é outro: documentação e topologia **automáticas**. Ninguém deve cadastrar VLAN, tirar VLAN de porta ou marcar porta em desuso à mão. O Palantir coleta as fontes, resolve os conflitos (R9) e grava no NetBox sozinho.

## Decisão

1. **O observado vence.** Para tudo que alguma fonte informa (devices, interfaces e seu estado, VLANs por porta, IPs, cabos/enlaces, modelo, serial, firmware), o Palantir cria e atualiza o NetBox para refletir a visão mesclada. Isso vale para objetos novos e para objetos que já existem.
2. **Campos que o Palantir nunca muda num objeto existente:** o nome principal (usado para identificação), as tags (exceto `porta-inativa`, item 6) e os agrupamentos (site, location, região, tenant, role e grupos). Eles são definidos na criação por regras da configuração e, depois, pertencem às pessoas.
3. **Criação sem revisão manual.** Site, role e device type, que nenhuma fonte informa, saem de regras em `config.yaml` (prefixo de nome ou sub-rede → site; platform/modelo → role; modelo → device type, criado automaticamente). Um device que não casa com nenhuma regra **não é criado**: vai para a planilha de divergências até a regra ser corrigida.
4. **Planilhas de divergências (CSV), na 0.3.** Cada execução grava CSVs com cada conflito que o Palantir resolveu (valores de cada fonte, valor escolhido, regra usada) e o que ele não conseguiu resolver. Servem para aprimorar as regras até a resolução ser 100% automática; não são uma etapa de aprovação.
5. **VLANs (decisão de 2026-11-12):** a relação VLAN x device é N:N. Cada VLAN é um objeto único no NetBox, identificado pelo VID e sem site nem grupo por POP; os devices de uma VLAN são os que têm alguma porta com ela (nativa ou tagged). A lista de devices por VLAN sai da atribuição nas interfaces, que o Palantir mantém.
6. **Porta inativa (decisão de 2026-11-12):** porta que deixa de ser usada nunca perde o cadastro. O `enabled` do NetBox espelha o estado administrativo, e a tag `porta-inativa` marca a porta com estado operacional desativado, como o LibreNMS separa portas ativas e inativas. É a única tag que o Palantir põe e tira; as outras tags continuam protegidas.
7. **Device types:** na 0.3, tipo mínimo (fabricante e modelo, criados sob demanda). Dados detalhados (templates de portas, altura, imagens) ficam para a 1.0.
8. **Tipo de interface:** deduzido do nome e da velocidade (`bond` → `lag`, `sfp-sfpplus` → `10gbase-x-sfpp`...); quando não dá, `other`, e o caso vai para a planilha.
9. **Mantidas:** R2 e ADR 0004 (`dry-run` continua o padrão do comando manual; o job agendado grava com `apply` na configuração), R3 (idempotência), R4 (nunca apaga objeto do NetBox; "desuso" e "VLAN retirada da porta" são atualizações, não exclusões), R9 (nenhuma divergência resolvida em silêncio: toda resolução vai para a planilha, e o que não foi resolvido também para `pending_items`).

## Consequências

- R5 muda de "lista fechada de campos automáticos" para "lista fechada de campos protegidos".
- Pendências (`pending_items`) deixam de ser fila de aprovação e passam a registrar o que o Palantir não conseguiu resolver sozinho. As tarefas de aprovação no portal (M4.2, M4.3) serão revistas no plano da 0.5.
- `model.AutomaticFields` deu lugar a `model.ProtectedFields` na 0.3; `sources/netbox/apply.go` recusa campo protegido de objeto existente (`TestR5_...`).
- Um erro numa regra de desempate ou de mapeamento se espalha pelo NetBox. Mitigação: `dry-run` como padrão do comando manual, as planilhas de divergências, o laboratório antes da produção e o histórico de mudanças do próprio NetBox.
