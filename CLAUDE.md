CLAUDE.md — INET Palantir

Serviço em Go que integra NetBox (fonte da verdade), Netdisco (topologia L2) e LibreNMS (monitoramento) na rede da INET: RBs MikroTik, switches Huawei e OLTs ZTE. Importa para o NetBox o que já existe, provisiona no Netdisco e no LibreNMS o que for cadastrado no NetBox, reconcilia observado x pretendido e gera documentação, mapas e caminhos de VLAN. Produção em LXC no Proxmox; Docker apenas para testes locais.

Documentos de referência (sempre mais detalhados que este arquivo):

docs/concepcao.md — o que o sistema faz e por quê
docs/desenvolvimento.md — stack, módulos, banco, jobs, regras R1–R13 e tarefas (seção 9)
docs/apis/ — contratos reais das APIs (NetBox, Netdisco, LibreNMS) da versão instalada

Se este arquivo e os documentos divergirem, pare e pergunte qual vale.

1. Fluxo obrigatório de toda tarefa

Siga as etapas na ordem. Não pule etapas, mesmo em tarefas pequenas.

Etapa 0 — Carregar contexto (mempalace + graphify)
Verifique se a memória e o grafo do projeto existem:
mempalace: existe mempalace.yaml na raiz e mempalace status responde.
graphify: existe graphify-out/GRAPH_REPORT.md e graphify-out/graph.json.
Se não existirem, inicialize no diretório do projeto antes de qualquer outra coisa:
mempalace init . e depois mempalace mine .
/graphify .
Consulte os dois antes de planejar:
mempalace: busque decisões e discussões anteriores sobre o tema da tarefa (ex.: mempalace search "provisionamento librenms").
graphify: leia graphify-out/GRAPH_REPORT.md e use graphify query para entender módulos e dependências afetados, em vez de varrer arquivos com grep.
Leia a tarefa correspondente em docs/desenvolvimento.md (seção 9) e as seções que ela cita.
Etapa 1 — Plano em fases e aprovação

Antes de escrever qualquer código, apresente um plano e aguarde aprovação explícita. O plano deve ter:

Tarefa: ID da seção 9 (ex.: M3.2) e objetivo em uma frase.
Contexto encontrado: o que o mempalace e o graphify mostraram de relevante.
Fases: cada fase com arquivos que serão criados ou alterados, o que muda e como será verificada. Fases pequenas, que possam ser revisadas isoladamente.
Testes: lista dos testes novos ou alterados, incluindo os TestR<n>_... das regras afetadas.
Bibliotecas: quais serão consultadas no context7 (etapa 2).
Riscos e dúvidas: o que não está claro na especificação.

Sem aprovação, não implemente. Se durante a execução o plano precisar mudar, pare, explique a mudança e peça nova aprovação.

Etapa 2 — Documentação das bibliotecas (context7)

Antes de escrever código que use uma linguagem ou biblioteca, consulte o MCP context7:

resolve-library-id para a biblioteca.
query-docs com a pergunta específica (API, opções, exemplos).
Confira a versão em go.mod e consulte a documentação dessa versão.

Bibliotecas do projeto que exigem consulta: Go (stdlib, log/slog, net/netip, embed), Gin, River, pgx/v5, sqlc, goose, oapi-codegen, go-routeros, golang.org/x/crypto/ssh, testify, testcontainers-go, htmx e Cytoscape.js.

Exceção: para NetBox, Netdisco e LibreNMS, a fonte é docs/apis/ (contrato da versão instalada). Use o context7 só como complemento. Nunca invente endpoint, campo ou parâmetro.

Etapa 3 — Implementação
Implemente uma fase por vez, na ordem aprovada.
Parsers (RouterOS, Huawei, ZTE) e reconciliação: testes primeiro, depois o código.
Ao fim de cada fase: make check precisa passar. Se falhar, corrija antes de seguir.
Exercite o fluxo no ambiente local (make docker-up, make docker-seed, make docker-test) sempre que a fase tocar integração, jobs, webhook ou portal.
Etapa 4 — Revisão com /code-review

Ao concluir a feature (todas as fases do plano):

Rode /code-review sobre as mudanças.
Corrija todos os problemas apontados. Se discordar de algum, explique o motivo e peça decisão em vez de ignorar.
Rode make check de novo e repita o /code-review até não restar problema.
Apresente um resumo: problemas encontrados, como foram corrigidos e o que ficou para decisão.
Etapa 5 — Commit

Faça um commit por feature (ou por fase, se o plano aprovado assim definir), com mensagem clara, descritiva e contextualizada.

Formato:

<tipo>(<escopo>): <resumo no imperativo, em português, até 72 caracteres>

<o que foi feito e por quê, em 2 a 6 linhas>

Tarefa: <ID da seção 9>
Regras: <R afetadas, se houver>

Tipos: feat, fix, refactor, test, docs, build, chore.

Exemplo:

feat(collectors/huawei): adiciona parser de display port vlan

Lê tipo da porta (access, trunk, hybrid), PVID e VLANs permitidas e
converte para model.Interface. Cobre a sintaxe de modelos V200R022 e
anteriores, com fixtures anonimizados em testdata/huawei.

Tarefa: M5.3
Regras: R1

Proibido na mensagem de commit e em qualquer arquivo do repositório:

Qualquer referência a I.A., assistente, modelo ou ferramenta de geração de código.
Trailers como Co-Authored-By de ferramentas, linhas "Generated with ..." ou emojis.

Antes de commitar, confira com git diff --staged que não há segredo, arquivo de saída de ferramenta local (graphify-out/, dados do mempalace) ou arquivo fora do escopo.

Etapa 6 — Atualizar memória e documentação
Atualize docs/ no mesmo commit quando o comportamento mudar.
Depois do commit, atualize o contexto: mempalace mine . (incremental) e /graphify . quando a mudança alterar a estrutura de pacotes ou dependências.
2. Regras de domínio que nunca podem ser quebradas

Detalhes e testes de cada regra em docs/desenvolvimento.md, seção 7.

R1 — Nada é escrito em equipamento de rede. Coletores só leem. SSH só com comandos da lista permitida por platform (seção 7.1).
R13 — Coleta direta (API RouterOS ou SSH) é desligada por padrão. Só conecta se collectors.enabled, o método em collectors.* e o custom field palantir_collect do device estiverem habilitados.
R2 — Toda gravação no NetBox, LibreNMS ou Netdisco recebe Mode; em dry-run nada é enviado.
R3 — Tudo é idempotente; rodar de novo não duplica nem apaga.
R4 — O Palantir nunca apaga objeto do NetBox.
R5 — O observado vence no NetBox (ADR 0006): o Palantir cria e atualiza tudo que as fontes informam. Num objeto existente, nunca muda o nome principal, as tags (exceto a tag porta-inativa, gerida por ele) nem os agrupamentos (site, location, região, tenant, role e grupos). O que não consegue resolver vai para a planilha de divergências.
R6 — Webhooks cujo username é o usuário de serviço do Palantir são ignorados.
R7 — Só provisiona device ativo, com IP primário, platform e tag monitorar.
R8 — Remoção no LibreNMS e Netdisco só após o período de carência.
R9 — Desempate: leitura direta > especialista (Netdisco: topologia e VLAN; LibreNMS: estado) > dado mais recente. Nenhuma divergência resolvida em silêncio.
R10 — Segredos nunca em log, banco, fixture, teste ou Git. Use config.Secret.
R11 — Falha em um equipamento não interrompe o ciclo; vira finding collect_failed.
R12 — Concorrência e timeout por equipamento sempre configuráveis; nada de laço sem intervalo.

Se uma tarefa parecer exigir quebrar qualquer regra, pare e pergunte.

3. Ambiente e segurança
Desenvolvimento nunca acessa equipamentos reais, NetBox de produção ou credenciais de produção. Use testdata/, o ambiente Docker local e a configuração de laboratório.
Exceção (decisão de 2026-11-09): o ambiente local pode LER o Netdisco e o LibreNMS de produção, com tokens somente leitura guardados só em deploy/docker/.local/ (fora do Git). Escrita nessas instâncias a partir do desenvolvimento, nunca: provisionamento local roda em dry-run ou contra laboratório.
Não leia, imprima, copie nem indexe: secrets*.yaml (exceto deploy/secrets.example.yaml), .env*, chaves SSH, dumps de banco e qualquer arquivo em /etc/inet-palantir/.
Não execute make deploy nem make rollback sem pedido explícito, e nunca contra produção.
Não instale dependências novas sem estar no plano aprovado; dependência nova exige justificativa e consulta ao context7.
Fixtures em testdata/ precisam estar anonimizados (senhas, comunidades SNMP, nomes de clientes).
4. Comandos
make generate          gera clientes de API (oapi-codegen) e código sqlc
make build             binário estático linux/amd64 em bin/palantir
make test              testes unitários
make test-integration  testes contra o laboratório (exige config de lab)
make check             gofmt, golangci-lint, govulncheck, gosec e testes (o CI roda o mesmo, mais código gerado, build e opengrep)
make docker-build      imagem local inet-palantir:dev
make docker-up         ambiente local completo (NetBox local, fakes, Palantir), com cadastro base e token
make docker-seed       site e devices de exemplo no NetBox local
make docker-secret KEY=... troca um segredo local sem exibir e reinicia o Palantir
make docker-palantir ARGS="..." roda um subcomando no contêiner do Palantir
make docker-test       roteiro de ponta a ponta no ambiente local
make docker-down       derruba o ambiente local e apaga volumes
make package           pacote para o LXC em dist/
make deploy HOST=...   instala no LXC (só com pedido explícito)
make rollback HOST=... restaura a versão anterior no LXC (só com pedido explícito)
5. Onde fica cada coisa
cmd/palantir/          subcomandos (serve, import, reconcile, collect, provision, fakeserver)
internal/model/        tipos normalizados (Device, Interface, Link, VLAN, Observation)
internal/sources/      adaptadores NetBox, Netdisco e LibreNMS
internal/collectors/   coleta direta opcional (routeros, huawei, zte, sshexec)
internal/normalize/    nomes canônicos de interface e mescla de fontes
internal/importer/     importação inicial
internal/reconcile/    observado x NetBox, mudanças automáticas e pendências
internal/provision/    NetBox -> LibreNMS e Netdisco
internal/vlanpath/     caminhos de VLAN e inconsistências
internal/portal/       portal (templates e assets embutidos)
internal/jobs/         jobs River
internal/api/          webhook do NetBox e API interna
internal/store/        acesso ao banco (código sqlc)
migrations/            SQL goose, embutido no binário
queries/               SQL de entrada do sqlc
testdata/              fixtures anonimizados por fabricante
deploy/lxc/            unit systemd, proxy reverso, instalação
deploy/docker/         docker-compose e configs locais
6. Convenções de código
Go idiomático; gofmt e golangci-lint sem avisos.
Logs com log/slog em JSON; nunca logar segredo, payload completo de API ou config.
Erros com contexto: fmt.Errorf("provisionar %s no librenms: %w", nome, err).
context.Context como primeiro parâmetro de toda função de I/O, sempre com timeout.
SQL só em queries/ (sqlc); nada de SQL montado com concatenação de strings.
Migrações só em migrations/ (goose), nunca editar migração já aplicada; crie uma nova.
Nomes de interface sempre via normalize.CanonicalIfName.
Fontes e coletores sempre atrás das interfaces de docs/desenvolvimento.md, seção 4.3.
Funções que gravam fora do Palantir recebem Mode explicitamente.
Textos do portal e das mensagens do Telegram em português.
Comentários e nomes de identificadores em inglês ou português, mantendo o padrão do pacote.
7. Testes
Toda regra R1–R13 tem teste nomeado TestR<n>_<descrição>.
Parsers: testes de arquivo-ouro (testdata/<fabricante>/*.txt → *.golden.json); atualize goldens só com -update e revise o diff.
Reconciliação e provisionamento: fakes das interfaces; o fake de gravação deve falhar se for chamado em dry-run.
Banco: testcontainers-go com PostgreSQL 16.
Teste que precisa de rede ou laboratório fica atrás de make test-integration.
Metas: parsers e reconciliação com pelo menos 90% de cobertura.
8. Quando parar e perguntar
A especificação não cobre o caso ou é ambígua.
Alguma regra R1–R13 parece impedir a tarefa.
O contrato em docs/apis/ não tem o endpoint ou campo necessário.
A saída de um equipamento nos fixtures não bate com o que o parser espera.
O plano aprovado precisa mudar.
/code-review aponta algo com que você não concorda.

Perguntar é sempre melhor que supor.

9. Definição de pronto
 Plano aprovado e seguido (ou mudança aprovada)
 Contexto consultado no mempalace e no graphify
 Bibliotecas consultadas no context7
 Testes novos ou ajustados, incluindo regras R afetadas
 make check verde
 Fluxo exercitado no ambiente Docker local, quando aplicável
 /code-review sem problemas pendentes
 docs/ atualizado se o comportamento mudou
 Commit com mensagem no formato da etapa 5, sem referências a I.A.
 mempalace e graphify atualizados
