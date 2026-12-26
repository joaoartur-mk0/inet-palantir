# INET Palantir

Serviço em Go que é a gerência principal da rede da INET (RBs MikroTik, switches
Huawei e Datacom, OLTs ZTE) e mantém sincronizados o próprio cadastro, o NetBox
(documentação), o Netdisco (topologia L2) e o LibreNMS (monitoramento) (ADR 0010).
Produção em LXC no Proxmox; Docker apenas para testes locais.

## Leia antes de qualquer tarefa
- README.md e docs/tecnico/arquitetura.md: o que o sistema faz e como se organiza
- docs/desenvolvimento.md: stack, módulos, banco, jobs, regras e tarefas (seção 9)
- docs/roadmap.md: versões 0.1 → 1.0 e tarefas de cada uma
- docs/apis/: contratos reais das APIs; nunca invente endpoint ou campo

## Regras que nunca podem ser quebradas
Detalhes em docs/desenvolvimento.md, seção 7, e docs/tecnico/regras.md.

- R0 (primária). Palantir, NetBox, LibreNMS e Netdisco sempre sincronizados. O cadastro
  do Palantir é a fonte; o que o ciclo não corrigir vira pendência com motivo. Device que
  só uma ferramenta vê só entra no cadastro aprovado pelo portal (ADR 0010).
- R1. Nada é escrito em equipamento de rede. Coletores só leem. SSH só com comandos
  da lista permitida (docs/desenvolvimento.md, seção 7.1).
- R2. Toda gravação no NetBox, LibreNMS ou Netdisco (inclusive o deployment.yml e o
  reinício do Netdisco) recebe Mode; em dry-run nada é enviado.
- R3. Tudo é idempotente; rodar de novo não duplica nem apaga.
- R4. O Palantir só apaga do NetBox um device excluído pelo portal, em cascata com o
  LibreNMS e o Netdisco. Fora disso, nada é apagado do NetBox.
- R5. O observado vence no NetBox (ADR 0006), exceto nos campos do portal (ADR 0010):
  nome, IP de gerência, platform, site, role, modelo, descrição, status e a tag monitorar
  seguem o cadastro. O que não resolver vai para o registro de divergências.
- R6. Webhooks cujo username é o usuário de serviço do Palantir são ignorados.
- R7. Só provisiona device do cadastro, ativo, com IP primário, platform, Monitorar e
  credencial SNMP do próprio device.
- R8. Remoção no LibreNMS e no Netdisco só pelo portal: a exclusão remove na hora; a
  retirada (decommissioning) desativa na hora e remove depois de provision.removal_grace.
  Ausência em qualquer outro caso é recriada. A troca da credencial SNMP recadastra o device no
  LibreNMS.
- R9. Desempate: leitura direta > especialista (Netdisco: topologia e VLAN;
  LibreNMS: estado) > dado mais recente. Nenhuma divergência é resolvida em silêncio.
- R10. Segredos nunca em log, fixture, teste ou Git; no banco, só cifrados (AES-256-GCM),
  com a chave mestra fora dele (ADR 0009 e 0010). Única exceção: a community de cada
  device no deployment.yml do Netdisco (ADR 0011). Use o tipo config.Secret.
- R11. Falha em um equipamento não interrompe o ciclo; vira finding collect_failed.
- R12. Concorrência e timeout por equipamento configuráveis; nada de laço sem intervalo.
- R13. Coleta direta (API RouterOS ou SSH) é desligada por padrão. Só conecta se
  collectors.* estiver ligado na config E o device tiver palantir_collect = api ou ssh.
  Até a 1.0 não há coletor, só SNMP via Netdisco e LibreNMS (ADR 0008).

Desenvolvimento nunca usa equipamentos reais, NetBox de produção ou credenciais
de produção. Use testdata/, o ambiente Docker local e a configuração de laboratório.

## Como trabalhar
- Uma tarefa da seção 9 por branch e por PR. Plano curto e lista de testes antes do código.
- Parsers e reconciliação: testes primeiro.
- Toda regra R0 a R13 tem teste nomeado TestR<n>_<descrição>.
- make check e make docker-test antes de abrir o PR.
- Commits no formato `<tipo>(<escopo>): <resumo>` em português, no imperativo
  (ex.: "feat(collectors/huawei): adiciona parser de display port vlan").
- Todo commit atualiza a seção [Não lançado] do CHANGELOG.md.
- Mudou comportamento, atualize docs/ no mesmo PR.
- Em dúvida sobre regra de negócio, pergunte antes de supor.

## Versões
- VERSION guarda a versão atual (SemVer). Durante o desenvolvimento: `X.Y.0-dev`.
- Lançar uma versão: todas as tarefas dela prontas no docs/roadmap.md, make check e
  make docker-test verdes, mover [Não lançado] para a nova versão no CHANGELOG.md,
  atualizar VERSION e criar a tag `vX.Y.Z`.
- Correções em versão já instalada geram patch (`X.Y.Z+1`).

## Comandos
- make generate          gera clientes de API e código sqlc
- make build             binário estático linux/amd64
- make test              testes unitários
- make test-integration  testes contra o laboratório (exige config de lab)
- make check             gofmt, golangci-lint, govulncheck, gosec e testes
- make docker-up         ambiente local completo (NetBox local, fakes, Palantir), com cadastro base e token
- make docker-seed       site e devices de exemplo no NetBox local
- make docker-secret KEY=... troca um segredo local sem exibir e reinicia o Palantir
- make docker-palantir ARGS="..." roda um subcomando no contêiner do Palantir
- make docker-test       roteiro de ponta a ponta no ambiente local
- make deploy HOST=...   instala no LXC (migra, reinicia, confere, volta se falhar)
- make rollback HOST=... restaura a versão anterior no LXC

## Convenções
- Go com log/slog (JSON), erros com contexto (fmt.Errorf("...: %w", err)).
- context.Context em toda função de I/O, com timeout.
- SQL só em queries/ (sqlc); migrações só em migrations/ (goose), embutidas no binário.
- Nomes de interface sempre via normalize.CanonicalIfName.
- Textos do portal e das mensagens do Telegram em português.
