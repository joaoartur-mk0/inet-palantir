# Andamento da 0.4 · Provisionamento

> Estado do trabalho em 2026-11-26 (atualizado depois da rodada 26 de revisão), para continuar em outro ambiente. Ao lançar a 0.4.0, este arquivo sai do repositório (o CHANGELOG e o roadmap passam a registrar a versão).

## Onde está

- **Implementado:** M3.1 a M3.5, em 33 commits depois de `v0.3.0` (`3e18e5a`). As fases 1 a 6 do plano aprovado entraram de `6af4c28` a `43c1882`; o resto são correções das rodadas de revisão.
- **Testes:** `make check` verde no último commit (os testes de banco às vezes estouram o prazo ao subir o PostgreSQL no Podman da máquina antiga; rodar de novo resolve).
- **Revisão:** 26 rodadas; a 26 veio sem achado. As rodadas 23 a 25 fecharam pendências que ficavam abertas sem evento do NetBox (órfã de device fora das ferramentas, troca de IP corrigida à mão, device sem nome) e criaram a conferência da troca de IP de hora em hora (`provision_device` com `recheck`, que só lê).
- **Ambiente local:** `make docker-test` passou do zero com o webhook real do NetBox 4.7.4, em dry-run e em apply contra os fakes, depois da rodada 26 (commit `ba7ac5c`).
- **Não publicado:** nenhum push da 0.4 ainda; a 0.3.0 está no GitHub.

## Próximos passos, na ordem

1. ~~Rodadas de `/code-review` até uma rodada limpa~~ (rodada 26) e ~~`make check` e `make docker-test` do zero~~ (feitos depois da rodada 26).
2. **Validação no LXC pelo usuário**, primeiro em dry-run (ver checklist abaixo).
3. **Release 0.4.0** depois da validação: `VERSION` → `0.4.0`, CHANGELOG (`[Não lançado]` → `[0.4.0] - <data>`, com parágrafo de abertura como as versões anteriores, e links de comparação), linha da 0.4 no roadmap como lançada, apagar este arquivo, commit `chore(release): versão 0.4.0` e tag anotada `v0.4.0`. Push só com pedido do usuário.

## Decisões aprovadas da 0.4

- **Tabela 3.3:** `docs/concepcao.md` não está no repositório; vale a tabela de [tecnico/provisionamento.md](tecnico/provisionamento.md), aprovada em 2026-11-23.
- **Topologia manual:** fica só no NetBox; a API do Netdisco não tem rota para enlaces manuais (`SetManualLink` saiu da M3.4).
- **Escrita exercitada nos fakes:** os fakes do LibreNMS e do Netdisco simulam as gravações (`/_fake/writes`); a prova real é no LXC.
- **Login do Netdisco por processo:** o `serve` usa `netdisco_username`; os comandos manuais usam `netdisco_cli_username`, se houver.
- **Webhook e event rule do NetBox são manuais** em produção (o ambiente local os cria em `make docker-base`).
- **Padrões seguros no repositório:** o `docker-compose.yml` versionado publica o NetBox em `127.0.0.1:8000`; quem quiser liberar na rede troca na própria máquina, sem commitar.
- **Revisão até limpar** antes do push e do teste no LXC de produção.
- **Discordância registrada:** a revisão pede que os fakes de serviço (`fakeWorld` em `internal/provision/service_test.go`) falhem em chamadas com dry-run. Pelo desenho da seção 4.3, o serviço passa o `Mode` à ferramenta, que não chama a API; a R2 é provada pelos testes `TestR2_*` contra os fakes HTTP, que falham em qualquer gravação. O usuário concordou em manter.
- **Achado recusado (rodada 22):** "a importação em dry-run grava o `id_map`" não procede: o banco só é aberto com `--apply` (`cmd/palantir/import.go`).

## Como o provisionamento ficou (resumo do desenho)

Detalhes em [tecnico/provisionamento.md](tecnico/provisionamento.md), [tecnico/jobs.md](tecnico/jobs.md) e [tecnico/webhook.md](tecnico/webhook.md).

- **Webhook** (`internal/api/webhook.go`): origem em `netbox.webhook_sources`, HMAC-SHA512, corpo do NetBox 4.7.4 (`object_type`, `request.user`, `request.id`), deduplicação por `(request_id, model, object_id, event)` (migração 00003), autor `palantir` ignorado (R6), evento de IP do IPAM leva ao device dono do IP.
- **Jobs** (`internal/jobs/provision.go`): `netbox_event` → `provision_device` (espera de 30 s, acompanhamento quando o job do device já está rodando, em retryable ou adiado) → `remove_device` (após a carência) e `post_provision_check` (30 min depois do primeiro cadastro). Fila `provision` com `provision.concurrency` e `provision.job_timeout`. Um job por device (trava consultiva numa conexão fora do pool). Nenhum job de remoção ou provisionamento é descartado: na última tentativa, se adia de hora em hora e abre pendência.
- **Serviço** (`internal/provision/service.go`): `Decide` (tabela 3.3, pura), `Provision`, `Remove`, `ipChanged`, `claimed` (dono do vínculo), `PostCheck`.
- **Carência (R8):** conta do marco de saída em `provisioning_log` (`target = netbox`, `action` `decommission`, `restore`, `removed`, por modo). A remoção do Netdisco é conferida 30 min depois; até 3 pedidos de `delete` por ciclo.
- **Identidade:** `librenms_id` conhecido nunca cai para a busca pelo IP; sem ele, o IP só identifica um device sem ambiguidade. Antes de desativar ou remover, o Palantir confere se o device do LibreNMS ou o IP já é de outro device do NetBox. O `id_map` segue o `netbox_id` (`store.DeviceIDMapKey`, também na importação).
- **Pendências** (`pending_items`, chave `netbox-device:<id>`): `provision_blocked` (R7), `provision_ip_changed`, `provision_disable_failed`, `provision_remove_failed`, `provision_librenms_orphan`, `provision_failed`.
- **Proteção do ambiente local:** com `env: local`, `modes.provision: apply` só é aceito com `netdisco.url` e `librenms.url` nos fakes (`config.Validate`).

## Teste local do provisionamento

O `config.yaml` versionado (`deploy/docker/palantir/config.yaml`) aponta para os fakes e fica em dry-run. Para o apply contra os fakes, criar uma cópia fora do Git, por exemplo `deploy/docker/.local/config.test.yaml`, igual ao versionado com `modes: { provision: apply }`, e subir um projeto separado:

```bash
export COMPOSE_PROJECT_NAME=palantir-v04 PALANTIR_CONFIG=./.local/config.test.yaml
make docker-up && make docker-seed && make docker-test    # com provision: dry-run
# trocar para provision: apply no .local/config.test.yaml, depois:
(cd deploy/docker && docker compose up -d --force-recreate palantir) && make docker-test
(cd deploy/docker && docker compose down -v)              # só o projeto de teste
```

Esperado no fim: `provisionamento em dry-run, nada gravado (R2)` e, em apply, `provisionado nos fakes (apply): librenms:ensure:ok netdisco:discover:ok librenms_id 9001`. Se o NetBox não ficar saudável no primeiro boot (migrações), `docker compose up -d` de novo e `make docker-base`.

## Checklist do LXC (antes de `modes.provision: apply`)

- Webhook e event rule no NetBox (Device e IP Address; created, updated, deleted), conforme [operacao/deploy-lxc.md](operacao/deploy-lxc.md#webhook-no-netbox-manual); `netbox.webhook_sources` com o IP do NetBox; Caddy com o webhook fora da autenticação básica.
- Permissões do usuário `palantir` no NetBox: leitura, importação e `add` em journal entry.
- `RQ_RETRY_MAX` no NetBox, para reenviar webhook recusado.
- Token do LibreNMS com escrita; usuário do Netdisco com permissão na fila de jobs.
- `credential_profile` com `snmp.community` (v1 ou v2c) para os devices com `monitorar`.
- **A confirmar no laboratório:** os nomes das ações `discover` e `delete` do Netdisco 2.117000; se `update_device_field` aceita a coluna `disabled` no LibreNMS 26.10.2.
- Rodar em dry-run e ler `provisioning_log` e `pending_items` antes de ligar o apply.

## Ambiente de desenvolvimento

- Go: `go.mod` fixa `toolchain go1.26.11`; com `GOTOOLCHAIN=auto` o Go baixa sozinho.
- Testes de banco usam testcontainers com PostgreSQL 16 (`internal/store/storetest`). Em Podman rootless é preciso `TESTCONTAINERS_RYUK_CONTAINER_PRIVILEGED=true` (o Makefile exporta). `make test` roda um pacote por vez.
- `make generate` roda o sqlc e o oapi-codegen. **Não descartar a saída**: na rodada 20 descobriu-se que um erro do sqlc tinha passado em silêncio e o código gerado de `CountDiscovers` estava velho. Depois de mexer em `queries/`, conferir que `internal/store/*.gen.go` mudou.
- Máquina sem IPv6 no kernel: o NetBox 4.7.4 da imagem ouve em `::` e não sobe ("Address family not supported"). Contorno local, fora do Git: um override de compose em `deploy/docker/.local/` que monta uma cópia do `launch-netbox.sh` com `--host "0.0.0.0"`, passado com `-f` no `up`. Build atrás de proxy HTTPS com CA próprio: uma variante do Dockerfile em `.local/` com o CA e o proxy no `apt` e no `go mod download`.
- Arquivos locais do usuário que nunca entram em commit: `deploy/docker/palantir/config.yaml` e `deploy/docker/docker-compose.yml` quando editados na máquina dele, e tudo em `deploy/docker/.local/`.

## Regras de trabalho do projeto (resumo)

O [CLAUDE.md](../CLAUDE.md) da raiz vale inteiro; os pontos que mais pesaram na 0.4:

- Plano aprovado antes de código; mudança de plano pede nova aprovação.
- Commits no formato `tipo(escopo): resumo no imperativo, até 72 caracteres`, corpo de 2 a 6 linhas, `Tarefa:` e `Regras:`; nada de referência a ferramentas de geração de código nem trailers; conferir `git diff --staged` antes.
- Desenvolvimento nunca grava em equipamento, no NetBox de produção nem no Netdisco ou LibreNMS reais.
- Nunca ler, imprimir ou copiar `secrets*.yaml` (exceto `deploy/secrets.example.yaml`) nem nada em `/etc/inet-palantir/`.
- `make deploy` e `make rollback` só com pedido explícito.
