# CLAUDE.md — INET Palantir

Serviço em Go que integra NetBox (fonte da verdade), Netdisco (topologia L2) e LibreNMS (monitoramento) na rede da INET: RBs MikroTik, switches Huawei e OLTs ZTE. Importa para o NetBox o que já existe, provisiona no Netdisco e no LibreNMS o que for cadastrado no NetBox, reconcilia observado x pretendido e gera documentação, mapas e caminhos de VLAN. Produção em LXC no Proxmox; Docker apenas para testes locais.

Documentos de referência (sempre mais detalhados que este arquivo):
- `docs/concepcao.md` — o que o sistema faz e por quê
- `docs/desenvolvimento.md` — stack, módulos, banco, jobs, regras R1–R13 e tarefas (seção 9)
- `docs/apis/` — contratos reais das APIs (NetBox, Netdisco, LibreNMS) da versão instalada

Se este arquivo e os documentos divergirem, pare e pergunte qual vale.

## 1. Fluxo de trabalho

Siga as etapas na ordem. Tarefas triviais (correções de digitação, ajustes pontuais de texto ou dúvidas) dispensam plano e consulta a MCPs.

### Etapa 0 — Contexto do projeto (sob demanda)

- Leia a tarefa correspondente em `docs/desenvolvimento.md` (seção 9) e as seções que ela cita.
- **mempalace:** consulte ao iniciar uma nova feature, decisão arquitetural ou quando precisar de histórico de decisões passadas (ex.: `mempalace search "provisionamento librenms"`).
- **graphify:** consulte apenas para entender impacto transversal, refatorações amplas ou módulos desconhecidos (`graphify-out/GRAPH_REPORT.md` e `graphify query`). Para edições pontuais em arquivos conhecidos, use busca nativa (`grep`/`glob`).
- Se `mempalace.yaml` ou `graphify-out/` ainda não existirem quando forem necessários, inicialize no diretório do projeto (`mempalace init . && mempalace mine .` / `/graphify .`). Se a ferramenta não estiver instalada, avise e siga sem instalar nada sem aprovação.

### Etapa 1 — Plano em fases e aprovação

Antes de escrever qualquer código, apresente um plano e aguarde aprovação explícita. O plano deve conter:
- **Tarefa:** ID da seção 9 (ex.: `M3.2`) e objetivo em uma frase.
- **Contexto encontrado:** o que `mempalace`, `graphify` ou os docs mostraram de relevante.
- **Fases:** fases pequenas e revisáveis isoladamente, com arquivos criados/alterados, o que muda e como será validado.
- **Testes:** lista dos testes novos ou alterados, incluindo os `TestR_...` das regras afetadas.
- **Bibliotecas:** quais APIs novas ou duvidosas serão consultadas no `context7` (etapa 2).
- **Riscos e dúvidas:** o que não está claro na especificação.

Sem aprovação, não implemente. Se durante a execução o plano precisar mudar de forma relevante, pare, explique a mudança e peça nova aprovação.

### Etapa 2 — Documentação das bibliotecas (sob demanda)

- Siga primeiro os padrões já estabelecidos no próprio repositório.
- Consulte o MCP **context7** (`resolve-library-id` + `query-docs`, na versão do `go.mod`) apenas quando for usar uma API nova no projeto, recurso específico de versão ou quando houver dúvida real/erro de compilação (vale para Go stdlib, Gin, River, pgx/v5, sqlc, goose, oapi-codegen, go-routeros, `golang.org/x/crypto/ssh`, testify, testcontainers-go, htmx e Cytoscape.js).
- **Exceção:** para NetBox, Netdisco e LibreNMS, a fonte é `docs/apis/` (contrato da versão instalada). Use o `context7` só como complemento. Nunca invente endpoint, campo ou parâmetro.

### Etapa 3 — Implementação

- Implemente uma fase por vez, na ordem aprovada.
- Parsers (RouterOS, Huawei, ZTE) e reconciliação: testes primeiro, depois o código.
- Ao fim de cada fase: `make check` precisa passar. Se falhar, corrija antes de seguir.
- Exercite o fluxo no ambiente local (`make docker-up`, `make docker-seed`, `make docker-test`) sempre que a fase tocar integração, jobs, webhook ou portal.

### Etapa 4 — Revisão com `/code-review`

Ao concluir a feature (todas as fases do plano):
- Rode `/code-review` sobre a mudança. Reserve `/code-review high` para mudanças que toquem regras críticas (`R1`, `R2`, `R4`, `R5`, `R10`, `R13`), coletores/SSH, segurança, provisionamento ou migrations críticas.
- Corrija todos os problemas de correção e segurança apontados. Se discordar de algum, explique o motivo e peça decisão em vez de ignorar.
- Rode `make check` novamente. Só rode uma segunda revisão se a correção alterar lógica sensível; caso contrário, siga para o commit.
- Apresente um resumo: problemas encontrados, como foram corrigidos e o que ficou para decisão.

### Etapa 5 — Commit

Faça um commit por feature (ou por fase, se o plano aprovado assim definir), com mensagem clara, descritiva e contextualizada.

Formato:
```text
<tipo>(<escopo>): <resumo no imperativo, em português, até 72 caracteres>

<o que foi feito e por quê, em 2 a 6 linhas>

Tarefa: <ID 9 da seção>
Regras: <R afetadas, houver se>
