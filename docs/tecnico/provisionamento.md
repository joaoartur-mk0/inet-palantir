# Provisionamento

> Especificação: desenvolvimento.md, seções 4.3 e 6.1, e regras R6–R8. Código: `internal/provision/` (decisão e serviço) e `internal/jobs/provision.go` (jobs). Tarefas M3.2–M3.5.

O cadastro do Palantir decide quais devices existem (ADR 0010) e o status e os dados lidos do NetBox disparam o provisionamento: cada evento de device recebido pelo [webhook](webhook.md) vira um `provision_device`, que lê o estado atual do device no NetBox e nas duas ferramentas, decide pela tabela abaixo e executa. Tudo respeita `modes.provision` (R2): em `dry-run`, nada é enviado, e cada ação fica registrada em `provisioning_log` com `result = skipped`.

Além do webhook, a varredura do fim de cada reconcile (M4.9, [jobs.md](jobs.md#reconcile-05)) põe na fila o `provision_device` dos devices que o Palantir criou no NetBox (o webhook deles é ignorado, R6) e dos devices prontos (R7) que faltam no LibreNMS ou no Netdisco; o botão **Sincronizar** do portal faz o mesmo na hora, inclusive para os devices com pendência de provisionamento.

## Tabela 3.3

A `docs/concepcao.md` ainda não foi exportada; esta tabela foi aprovada em 2026-11-23 e é a que o código segue (`provision.Decide`, `TestDecideTabela33`, um caso por linha).

| Situação no NetBox | LibreNMS | Netdisco |
| --- | --- | --- |
| `active` com os pré-requisitos (R7), ainda não cadastrado | cadastra (`add_device` com a credencial SNMP do próprio device no cadastro, sem `force_add`) e grava `librenms_id` | pede descoberta (job `discover`); o IP vai para o `id_map` (o custom field `netdisco_ip` não é gravado) |
| `active` com os pré-requisitos, já cadastrado | nada; reativa se estava desativado. Com a credencial SNMP trocada no cadastro depois do cadastro no LibreNMS (`revision` maior que `librenms_revision`), remove e cadastra de novo com a nova (ação `readd`; o histórico do device no LibreNMS se perde). Device que já estava lá sem revisão registrada só grava a atual como referência | nada; descobre se ainda não conhece |
| `active` sem algum pré-requisito | nada | nada |
| `planned`, `staged`, `inventory`, `offline`, `failed` | nada (o que já está cadastrado continua) | nada |
| `decommissioning` | desativa na hora | nada |
| `decommissioning` depois da carência | remove | remove |
| excluído do NetBox | desativa na hora; remove depois da carência | remove depois da carência |
| excluído pelo portal (ADR 0010) | remove na hora, sem carência; depois o device é apagado do NetBox | remove na hora |
| excluído pelo portal, ainda no NetBox (cascata em curso) | nada é cadastrado de novo | nada |
| excluído do NetBox, mas ainda no cadastro do Palantir (não excluído pelo portal nem retirado; ADR 0010) | nada (`registry_keep`); o ciclo recria o device no NetBox | nada (`registry_keep`) |
| autor do evento é o usuário `palantir` | ignorado (R6) | ignorado (R6) |

Pré-requisitos (R7): status `active`, IP primário, platform e tag `monitorar`; para o LibreNMS, também a credencial SNMP do próprio device. Sem os quatro primeiros, o device vira a pendência `provision_blocked` (chave `netbox-device:<id>`, que não muda quando o device é renomeado; o nome e os motivos ficam no detalhe) e nada é chamado; a pendência fecha sozinha quando o device fica completo, deixa de ser `active` ou é excluído. Uma recusa do `add_device` (SNMP sem resposta, sem ping, device duplicado: resposta 400, 409 ou 422 com mensagem, ou 500 com uma dessas mensagens) também entra na pendência, com a mensagem do LibreNMS, e não é repetida na hora, para não sondar o device a cada tentativa; o próximo evento do device tenta de novo. Outro erro (rede, 500 sem mensagem de recusa, 502, 503) repete com o backoff do job. Sem credencial SNMP v1 ou v2c com community no cadastro do próprio device (`device_credentials`, ADR 0010; v3 não é aceito pelo cadastro), o Netdisco ainda é provisionado (ele usa o `snmp_auth` dele) e o LibreNMS fica na mesma pendência, com o motivo `sem credencial SNMP no cadastro do device`. Enquanto o `secrets` tiver `credential_profiles`, cada leitura copia o perfil dos cadastros que ainda apontam para um (cópia única por device, sem sobrescrever o que ele já tem).

## Identidade nas ferramentas

- **LibreNMS:** pelo `librenms_id` do device (um `librenms_id` que não existe mais no LibreNMS não cai para o IP: o device é cadastrado de novo, e um duplicado volta como recusa e pendência); sem ele, pelo IP primário como hostname (como o Palantir cadastra) ou pelo único device cujo IP de gerência (`ip`) é o primário. Um IP que só aparece numa interface de outro device, ou em mais de um, não identifica nada: o resultado seria alvo de desativação e remoção. Um device que já estava no LibreNMS sem o vínculo não é cadastrado de novo: o Palantir só grava o `librenms_id`.
- **Netdisco:** pelo `netdisco_ip`; sem ele, pelo IP primário. A descoberta é pedida para esse mesmo IP. O Palantir não grava o `netdisco_ip` a partir da descoberta: sem ele, a identidade acompanha a troca do IP primário. O `netdisco_ip` vem da importação (o IP canônico que o Netdisco informa).
- O `librenms_id` novo vai para o custom field do device (num PATCH só com ele; nome, tags e agrupamentos não mudam, R5), e os vínculos com o IP do Netdisco vão para o `id_map`, na linha do mesmo `netbox_id` (um nome repetido em outro site ganha linha própria). O PATCH é feito pelo usuário `palantir`, e o webhook que ele gera é ignorado (R6).
- **Troca de IP no LibreNMS:** um device (fora de `decommissioning`) cujo LibreNMS consulta um IP diferente do primário (campo `ip` do device) também abre a pendência `provision_ip_changed`, mesmo com o `netdisco_ip` igual (caso da frota importada, em que o `netdisco_ip` não muda com o primário). Em dry-run a pendência não fecha.
- **Troca de IP:** um device (fora de `decommissioning`) cujo IP no Netdisco (o `netdisco_ip`, ou o primário sem ele) não é mais o guardado no `id_map` vira a pendência `provision_ip_changed` (IP antigo e novo). O Palantir não troca o hostname no LibreNMS nem remove o IP antigo do Netdisco sozinho (R9); o IP antigo fica no `id_map` até a troca se concluir: quando o Netdisco não conhece mais o antigo (se nunca o conheceu, a troca nem abre pendência, e a descoberta do IP novo ganha o `post_provision_check`), e o LibreNMS (pelo `librenms_id` do device ou do `id_map`) já consulta o IP novo (campo `ip` do device; um hostname DNS sem `ip` não conta como concluído), o `id_map` passa ao IP novo e a pendência fecha (também fecha se o IP voltar ao antigo). Enquanto a troca não se conclui, o `id_map` fica no IP antigo. A correção é feita à mão nas ferramentas e não gera evento do NetBox: com a pendência aberta (`apply`), uma conferência (`provision_device` com `recheck`) é agendada para 1 h depois e se repete de hora em hora (no máximo uma agendada por device), até a pendência fechar ou o device sair (`decommissioning` ou exclusão, quando a remoção tira os dois IPs). A conferência só lê o NetBox e as ferramentas e abre ou fecha a pendência: não cadastra, não pede descoberta, não anuncia no journal nem no Telegram e não agenda remoção; com uma ferramenta fora, tenta de novo em 1 h. A troca é conferida em qualquer status em que o device segue nas ferramentas (`active`, `planned`, `offline`...). Sem IP atual (nem primário nem `netdisco_ip`), a troca não é conferida e a pendência fica como está até o device ganhar um IP. Na exclusão, vale o IP primário do webhook se o Netdisco o conhece. Mudar o IP primário direto no IPAM também provisiona o device dono do IP (a event rule inclui IP addresses).
- **Device que perdeu dados ao sair:** o que falta no NetBox (o IP primário, tirado ao aposentar o device, ou um `librenms_id` que não foi gravado) vem do `id_map`; sem IP primário, o IP guardado serve para achar o device nas duas ferramentas.
- **Vínculo de outro device:** um device do LibreNMS achado pelo IP (sem o `librenms_id` do device, ou com um que não existe mais) é do dono atual desse IP. Num device `active`, ele não é reativado nem ligado ao device (pendência "já é de outro device do NetBox"). Antes de desativar ou remover um device saindo ou excluído (ou de remover após a carência), o Palantir confere se o device do LibreNMS já está ligado a outro device do NetBox (`id_map`) e se o IP primário e o do Netdisco já estão numa interface de outro device (`GET /api/ipam/ip-addresses/?address=`, todas as páginas). IP também em grupo FHRP ou VM não muda o dono. O que já é de outro device, por exemplo um device recriado com o mesmo IP, não é tocado, e a ação fica em `provisioning_log` como `skipped`. Um device do LibreNMS achado só pelo IP é de quem tem o IP agora: se o IP já está noutro device, nem ele nem o IP vão para o `id_map` do device excluído. Na remoção, um `librenms_id` que não existe mais não cai para a busca pelo IP; se o LibreNMS tiver outro device com o IP do device saindo (recadastrado à mão, ou de outro), vira a pendência `provision_librenms_orphan`, sem desativação automática; ela fecha quando o conflito some, quando o device volta ou quando a remoção termina. Com ela aberta, a remoção é agendada mesmo se o device não estiver em nenhuma ferramenta, para que a pendência não fique sem quem a feche.
- **Device sem nome** (patch panel, PDU, módulo): não é provisionado; o job termina sem erro e fecha as pendências `provision_blocked`, `provision_failed` e `provision_ip_changed` do device.
- **Device excluído:** o webhook traz o último estado (nome, IP primário, `librenms_id` e `netdisco_ip`), que o Palantir guarda no `id_map` na hora; sem ele, o vínculo vem do `id_map`. Sem nenhum dos dois, não há o que desprovisionar.

## Carência (R8)

`decommissioning` e exclusão desativam na hora e agendam o `remove_device` para depois de `provision.removal_grace` (padrão 7 dias, mínimo 1 h). A carência conta do **marco de saída**: na primeira vez que o Palantir vê o device saindo, registra `decommission` em `provisioning_log` (`target = netbox`); quando ele volta, `restore` (também depois de uma remoção completa, para a próxima saída contar a carência inteira). Assim vale também para device só no Netdisco, e um device que voltou e saiu de novo espera a carência inteira outra vez.

Na hora de remover, o estado é lido de novo:

- o device voltou para outro status: nada é removido;
- ainda está ativo no LibreNMS (a desativação na saída falhou ou não pegou): vira a pendência `provision_disable_failed` e é desativado de novo; desativado, a remoção espera a carência inteira; se esta desativação também falhar, tenta de novo em 1 h; a pendência fecha quando a remoção acontece;
- a carência do marco ainda não acabou: o job se adia pelo tempo que falta, sem gastar tentativa;
- a remoção foi pedida: o LibreNMS remove na hora, mas o Netdisco só põe o `delete` na fila (que falha em silêncio); o job volta em 30 minutos para conferir: com o `delete` ainda na fila do Netdisco (`queued` ou `running` em `GET /api/v1/queue/jobs`), espera mais; se o job rodou e o device ainda estiver lá, vira a pendência `provision_remove_failed` e o `delete` é pedido de novo, até 3 vezes no mesmo ciclo de saída (um device ainda cabeado volta pela descoberta dos vizinhos); depois disso, o Palantir não pede mais e só confere de hora em hora: a pendência fica até o device sair;
- a remoção falha (ferramenta, NetBox ou banco fora): vira a pendência `provision_remove_failed` e o job tenta de novo a cada hora, sem nunca ser descartado; nenhum outro evento agendaria a remoção de novo;
- o device excluído não tem vínculo conhecido, ou o device ficou sem nome no NetBox: vira a mesma pendência, para conferir à mão.

Um device excluído que não está em nenhuma ferramenta fecha as pendências dele na hora.

Uma remoção concluída (ou simulada, em dry-run) fecha o ciclo de saída com `restore`: um device redescoberto depois conta a carência inteira de novo. Em dry-run, as pendências reais ficam abertas. Um device que já estava nas duas ferramentas (a frota importada) ganha o IP do Netdisco no `id_map` no primeiro evento em apply.

Um device excluído sempre ganha o `remove_device`, mesmo se o `provision_device` da exclusão falhar (nesse caso, para já: a remoção desativa o que ainda estiver ativo e só remove depois da carência). O IP do último estado do webhook vai para o `id_map` antes de qualquer leitura que possa falhar; o `librenms_id` só depois da conferência de dono (a remoção agendada leva o webhook inteiro). Sem marco de saída (a exclusão falhou antes de gravá-lo), a carência conta de quando a remoção foi agendada ou, se o device voltou depois disso, da volta. Um `provision_device` que chega à última tentativa com erro não é descartado: tenta de novo a cada hora e abre a pendência `provision_failed` (com o erro), que fecha quando uma execução dá certo, em qualquer modo. Com uma troca de IP não concluída, a remoção tira do Netdisco o IP atual e o antigo.

As pendências da saída (`provision_disable_failed` e `provision_remove_failed`) fecham quando a remoção acontece, quando o device volta ou quando ele não está mais em nenhuma ferramenta; a de troca de IP fecha quando o device é excluído ou removido.

Os marcos valem por modo: os de `dry-run` não contam para a carência do `apply`. Em `dry-run`, a remoção simulada segue o marco e termina, sem reagendar.

Há no máximo uma remoção agendada por device, e um `provision_device` ou `remove_device` por vez para cada device (trava consultiva do PostgreSQL numa conexão dedicada, fora do pool; o job que encontra a trava se adia por 10 s).

## Conferência depois do cadastro (`post_provision_check`)

Quando um `provision_device` faz o primeiro cadastro de fato (`apply`): um device novo no LibreNMS ou o primeiro `discover` com sucesso no Netdisco, o `post_provision_check` é agendado para 30 minutos depois (o primeiro `discover` conta por ciclo: um device que saiu, foi removido e voltou é anunciado de novo). Reativar ou repetir o `discover` (o Netdisco ainda sem o device) não anuncia de novo. Ele lê o device de novo nas duas ferramentas, com os mesmos observadores do `palantir collect`, e monta uma mensagem com:

- LibreNMS: cadastrado ou não, `librenms_id` e número de interfaces;
- Netdisco: número de interfaces (cada fonte lida pelo IP com que conhece o device) ou, se ainda não descobriu, o status do último job `discover` da fila;
- número de divergências entre as fontes no device (R9) e as fontes que não responderam.

Device excluído ou que já não está `active` na hora da conferência não é anunciado. A mensagem vai para o journal (em `apply`; o Telegram também recebe o `Mode`) do device no NetBox (`info` quando tudo bate, `warning` quando algo pede atenção) e para o Telegram (`telegram.mode: send`) ou só para o log (`log`, padrão). Falha no Telegram não repete o job, porque o journal já foi escrito. Em `dry-run` não há conferência: nada foi cadastrado.

## Inventário de estado (`device_inventory`, M4.11)

Cada device do NetBox tem uma linha no inventário com o estado do provisionamento, recalculada a cada `provision_device` e a cada ciclo completo (reconcile ou Sincronizar com as duas ferramentas lidas). É derivada: o NetBox continua a fonte da verdade e nada é decidido a partir dela; vale também em `dry-run`, porque é o banco do Palantir (R2).

| Estado | Quando |
| --- | --- |
| `provisionado` | No LibreNMS (ativo) e no Netdisco |
| `aguardando` | Cadastro ou descoberta pedidos; falta a ferramenta confirmar (a descoberta do Netdisco é assíncrona) |
| `dry_run` | Pronto, mas `modes.provision` em `dry-run`: nada foi enviado |
| `falhou` | A última tentativa deu erro numa ferramenta (os motivos trazem o erro) |
| `bloqueado` | Falta IP primário ou platform (R7), sem SNMP no perfil, recusa do LibreNMS ou o device do LibreNMS achado pelo IP é de outro |
| `nao_monitorado` | Sem a tag `monitorar`: escolha do cadastro, não falha |
| `inativo` | Status do NetBox fora de `active` e `decommissioning` |
| `saindo` | `decommissioning`: desativado, remoção depois da carência (R8) |
| `excluido` | Excluído do NetBox (pelo webhook ou porque o ciclo completo não o achou mais) |

O `provision_device` grava o estado depois das ações e conta as tentativas seguidas sem chegar a `provisionado`. A varredura do ciclo completo grava os devices novos no inventário e o que ela conhece sozinha (nas duas ferramentas, fora de `active`, sem a tag); um device que falta numa ferramenta fica com o estado e os motivos do último `provision_device`. A troca de estado vai para o log (`estado de provisionamento trocado`).

### Novas tentativas (`provision_retry`)

Todo device cadastrado precisa chegar às duas ferramentas sem depender de um evento novo do NetBox. Depois de cada `provision_device`, um device `aguardando`, `falhou` ou `bloqueado` por uma ferramenta (recusa do LibreNMS, perfil sem SNMP, Netdisco que não descobriu) ganha a próxima tentativa: 5 min, 15 min, 1 h e depois `provision.retry_max` (padrão 6 h), sem limite de tentativas; as tentativas seguidas contam em qualquer desses três estados, e zeram quando o device chega às duas ferramentas ou sai de active. O bloqueado pelo R7 (sem IP primário ou sem platform) não volta sozinho: espera o cadastro mudar, que gera evento. O job periódico `provision_retry` ([jobs.md](jobs.md#provisionamento-04)) põe na fila os vencidos, menos os que um approver marcou como exceção numa pendência de provisionamento; a varredura do reconcile automático não os antecipa. O **Sincronizar** e o **Tentar agora** do portal tentam na hora.

### Conferência do Netdisco

O `discover` é um job da fila do Netdisco, que falha em silêncio. Enquanto o Netdisco não conhece o device, o `provision_device` lê o último `discover` dele na fila (`GET /api/v1/queue/jobs`): na fila ou rodando, não pede outro; terminado sem o device aparecer (SNMP sem resposta, ACL, `device_auth` do Netdisco), abre a pendência `provision_netdisco_nao_descobriu` com o status e o começo do log do job, marca o device como `bloqueado` e pede de novo. Só conta como falha o `discover` que o Palantir pediu nesta sequência de tentativas (o inventário guarda `netdisco_job`: `pedido`, o status da fila ou o do último que falhou); um `discover` terminado de antes (device removido e de volta, IP que era de outro device) só faz pedir outro. Enquanto o novo `discover` de um device já bloqueado está na fila, ele continua `bloqueado`, sem trocar de estado (e de aviso) a cada tentativa. A pendência fecha quando o Netdisco passa a conhecer o device.

### device_auth do Netdisco (M4.18)

O Netdisco 2 só descobre um device se tiver a community dele no `device_auth` do `deployment.yml`, lido quando o backend sobe; a API não tem rota para isso (ADR 0011). Com `netdisco.device_auth.enabled` ([configuracao.md](configuracao.md#device_auth-do-netdisco-m418-adr-0011)), o job `netdisco_auth` mantém, por SSH no host do Netdisco, um bloco delimitado (`# BEGIN palantir` / `# END palantir`) no início da lista, com uma entrada por device do cadastro ativo, com Monitorar e SNMP v1/v2c. O resto do arquivo, inclusive as entradas manuais, não muda.

- **Rodada:** a cada minuto. Sem mudança no cadastro (id, IP e revisão da SNMP de cada device), não abre SSH; a cada `restart_interval`, confere o arquivo assim mesmo (entrada apagada à mão volta, R8). Lê o arquivo, monta o bloco e confere o resultado (YAML válido, entradas iguais às pedidas); arquivo que não entende (marcador sem par ou repetido, `device_auth` em linha) não é gravado.
- **Gravação (R2, R3):** em `apply`, e só se o bloco muda, grava uma cópia temporária já com permissão 0600 do dono do arquivo e a move sobre o `deployment.yml`, depois reinicia o backend. Mudanças próximas são juntadas: o reinício respeita `restart_interval`, porque interrompe os jobs em curso no Netdisco. Em `dry-run`, nada é gravado nem reiniciado; o estado guarda o que mudaria (só tags e IPs, nunca a community, R10).
- **Discover:** o `provision_device` só pede o `discover` de um device do cadastro com SNMP quando a entrada dele está no arquivo, com o IP e a revisão atuais, e o backend reiniciou depois da gravação. Até lá, o device fica `aguardando` com o motivo "aguardando a community do device no device_auth" e o `provision_retry` volta a ele. Com o recurso desligado, ou com SNMP v3 no device (que não vai ao bloco), o discover não espera.
- **Exclusão (R4, R8):** o device excluído pelo portal, retirado, sem Monitorar ou sem SNMP sai do bloco na rodada seguinte.
- **Falha:** SSH, arquivo recusado ou reinício que falha abrem a pendência `netdisco_device_auth_falhou` com o erro (sem community); a próxima rodada tenta de novo e a fecha. Um reinício que falhou depois da gravação é repetido sem regravar.
- **Community inválida:** a de um device vazia, acima de 256 bytes ou com caractere de controle fica fora do bloco (o log cita o cadastro, nunca o valor) e não impede as dos outros; o discover desse device espera até a community ser corrigida no cadastro.
- **Limites:** a entrada vale para o IP de gerência do cadastro; um device que o Netdisco conhece por um alias (outro IP canônico) continua dependendo de uma entrada manual. Um `device_auth` só com o bloco vazio vale `null`, que o Netdisco trata como ausente.

**Verificação severa (ADR 0010, M4.12).** Além do `discover`:

- **Presença pela listagem.** A sincronização confere o Netdisco e o LibreNMS pela listagem completa de cada um (`Listed` da observação: IP canônico, e no LibreNMS também o id e os desativados), não só pelos devices lidos com sucesso no ciclo. Um device cujo detalhe falhou na leitura (R11) não é tratado como ausente.
- **Alias.** O device é procurado pelo IP canônico e, sem ele, como endereço de uma interface (`search/device?ip=`). Se o Netdisco já conhece o device por outro IP, o Palantir grava esse IP como `netdisco_ip` (NetBox e `id_map`) e não pede `discover`, que o Netdisco nunca transformaria em device novo. Se o IP canônico é de **outro** device do NetBox, o device fica `bloqueado` com a pendência `provision_netdisco_ip_de_outro_device` (IP, IP canônico e o outro device), sem `discover` nem vínculo. Um IP em mais de um device do Netdisco é erro do job (o Palantir não escolhe, R9).
- **Portas.** Um device conhecido sem nenhuma porta (view SNMP restrita, `ifTable` vazia) fica `bloqueado` com a pendência `provision_netdisco_sem_portas`, que fecha quando as portas aparecem. Um device só é `provisionado` quando está nas duas ferramentas e nenhuma verificação o bloqueia.

### Avisos

A troca de estado vai para o Telegram (`telegram.mode: send`) quando o device passa a `falhou` ou `bloqueado` (com os motivos e se o Palantir tenta de novo sozinho) e quando volta de um deles a `aguardando` ou `provisionado`. O primeiro cadastro continua anunciado pelo `post_provision_check`.

## Falhas e repetição

Falha numa ferramenta não impede a outra; o erro faz o job tentar de novo (até 5 vezes, com o backoff do River). A repetição é idempotente (R3): antes de decidir, a situação atual é lida de novo, e o que já foi feito não é refeito.
