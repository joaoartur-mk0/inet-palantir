# ADR 0010: Palantir como gerência principal, com os quatro sistemas sincronizados

- Estado: aceita (implementação nas tarefas M4.12 a M4.17)
- Data: 2026-12-17
- Muda: as regras R4, R5, R7, R8 e R10, cria a regra R0, e substitui em parte a ADR 0006 (quem decide quais devices existem) e a M4.8 (perfis de credencial)

## Contexto

Até a 0.5.5, o NetBox era a fonte da verdade e o Palantir só documentava o que as fontes observavam (ADR 0006). Um device entrava no NetBox de duas formas: pela importação, que criava tudo o que o LibreNMS ou o Netdisco viam, ou pelo cadastro do portal (M4.8). Só os do cadastro recebiam a tag `monitorar` e um perfil de credencial; os importados ficavam sem a tag e a R7 os barrava. Resultado visto em produção: devices apagados do NetBox voltaram pela importação a partir do LibreNMS, mas nunca chegaram ao Netdisco.

Outros atritos do modelo anterior:

- As credenciais eram perfis compartilhados (`credential_profiles`); trocar a community de um device exigia criar um perfil novo.
- Excluir um device era trabalho manual em três sistemas: o Palantir só passava o device a `decommissioning` (R4) e removia das ferramentas depois da carência (R8).
- Nome, site e role nunca mudavam pelo Palantir (R5): a edição pelo portal parava no primeiro campo protegido.

O NOC quer um único ponto de gerência, com os quatro sistemas sempre iguais.

## Decisão

1. **Regra primária R0: os quatro sistemas estão sempre sincronizados.** O cadastro de devices do Palantir (tabela `portal_devices`) é a fonte. Todo device cadastrado, ativo e com Monitorar existe no NetBox, no LibreNMS e no Netdisco, com os mesmos dados. Toda diferença é corrigida pelo ciclo; o que não puder ser corrigido vira pendência com o motivo e alerta, nunca silêncio. Um device sem Monitorar existe só no Palantir e no NetBox (documentação, sem SNMP).
2. **O portal é a gerência principal dos devices.** Criar, editar e excluir device, e as credenciais dele, só pelo portal. O NetBox é a gerência secundária: consulta detalhada e o cadastro base (sites, roles, tipos, platforms), que o portal lê.
3. **Campos do portal.** Num device do cadastro, nome, IP de gerência, platform, site, role, modelo, descrição, status e a tag `monitorar` pertencem ao portal. Uma edição desses campos direto no NetBox é desfeita no ciclo seguinte, com registro no journal do device. O observado continua vencendo no resto (interfaces, IPs, VLANs, cabos, serial, firmware), como na ADR 0006.
4. **Device criado direto no NetBox é adotado:** entra no cadastro com os dados do NetBox (origem `netbox`) e passa a seguir o portal. Sem credencial, fica bloqueado no LibreNMS até alguém preenchê-la.
5. **Device descoberto pelo LibreNMS ou pelo Netdisco que não está no cadastro não é criado sozinho.** Vira a pendência `import_device_descoberto` com o que as fontes informam. Aprovado no portal (formulário pré-preenchido, com site, role, platform e credencial), entra no cadastro e é criado no NetBox e na ferramenta que falta; marcado como exceção, deixa de ser cobrado.
6. **Exclusão em cascata só pelo portal.** Excluir um device remove do LibreNMS, do Netdisco e do NetBox (o device e o que pertence a ele), na hora, sem carência, e o cadastro fica marcado como excluído (com autor e data). Um device do cadastro apagado em qualquer outro sistema é recriado pelo ciclo seguinte.
7. **Credencial por device, sem perfis.** Cada device tem as próprias credenciais (SNMP; SSH, Telnet e API RouterOS guardadas para a coleta direta, depois da 1.0), cifradas no banco com AES-256-GCM e a chave mestra da ADR 0009, com o id do device e o tipo como dado autenticado. O valor nunca volta ao portal nem à API. Os perfis de `credential_profiles` são copiados uma vez para cada device que os usa e deixam de existir no portal. O custom field `credential_profile` do NetBox deixa de ser usado.
8. **Verificação severa do Netdisco.** A presença de um device no Netdisco é conferida pela listagem completa (IP canônico e aliases), não só pelos devices lidos com sucesso no ciclo. Um IP que o Netdisco conhece como alias de outro device grava o IP canônico (`netdisco_ip`) em vez de pedir discover para sempre. Discover adiado ou com erro abre pendência com o log do job, e um device descoberto sem nenhuma porta também.

## Consequências

- Regras reescritas:
  - **R0** (nova, primária): os quatro sistemas sempre sincronizados, com o cadastro do Palantir como fonte (item 1).
  - **R4**: o Palantir só apaga do NetBox um device excluído pelo portal, em cascata. Fora disso, nada é apagado (conexões continuam indo a `decommissioning`, M4.7).
  - **R5**: o observado vence no NetBox, exceto nos campos do portal (item 3) e nas tags, que só o Palantir gerencia (`porta-inativa`, `monitorar`).
  - **R7**: só provisiona device do cadastro, ativo, com IP, platform, Monitorar e credencial SNMP do próprio device.
  - **R8**: remoção do LibreNMS e do Netdisco só pela exclusão no portal; qualquer outra ausência é recriada. Complemento (2026-12-26): a retirada pelo portal (`decommissioning`) mantém a carência, com desativação na hora e remoção depois de `provision.removal_grace`. Exceção (2026-12-17): com a credencial SNMP trocada no cadastro, o device sai do LibreNMS e é recadastrado com a nova, porque a API documentada não troca a community de um device existente; perde-se o histórico dele no LibreNMS. Se o recadastro for recusado, o device fica fora com pendência e o ciclo tenta de novo.
  - **R10**: inclui as credenciais por device (cifradas, nunca devolvidas).
- A chave mestra passa a ser obrigatória para o serviço, também com `config_storage: file`: sem ela não há como ler as credenciais dos devices. O ambiente Docker local cria uma chave própria em `deploy/docker/.local/`.
- A importação deixa de criar device no NetBox por conta própria. Ao subir a versão, todos os devices que já estão no NetBox são adotados pelo cadastro na primeira execução, com a credencial do perfil que tinham (ou sem credencial, se não tinham perfil).
- Um erro de exclusão pelo portal é difícil de desfazer: a confirmação exige digitar o nome do device, e o cadastro guarda o registro do que foi excluído e por quem.
- O webhook de exclusão de device no NetBox não agenda mais remoção nas ferramentas: o device do cadastro é recriado no NetBox.
