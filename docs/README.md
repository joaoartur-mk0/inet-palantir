# Documentação do INET Palantir

## Ordem de leitura

1. [concepcao.md](concepcao.md): o que o sistema faz e por quê (pendente de exportação).
2. [desenvolvimento.md](desenvolvimento.md): especificação para código; stack, módulos, banco, jobs, regras R1–R13 e tarefas (seção 9).
3. [roadmap.md](roadmap.md): versões 0.1 → 1.0, tarefas de cada uma e status.
4. [andamento-0.4.md](andamento-0.4.md): estado da 0.4 em curso, decisões e próximos passos (sai no release).

## Documentação técnica (`tecnico/`)

Descreve o sistema como ele está implementado. Cada arquivo é atualizado no mesmo commit que muda o comportamento descrito.

| Arquivo | Conteúdo |
| --- | --- |
| [arquitetura.md](tecnico/arquitetura.md) | Visão geral, fluxo observar → publicar, fronteiras dos módulos |
| [modulos.md](tecnico/modulos.md) | Um bloco por pacote de `internal/`: responsabilidade, interfaces, dependências |
| [modelo.md](tecnico/modelo.md) | Tipos normalizados de `internal/model` |
| [banco.md](tecnico/banco.md) | Tabelas, índices, migrações e retenção |
| [jobs.md](tecnico/jobs.md) | Jobs River: disparo, fila, unicidade, retentativas |
| [api-interna.md](tecnico/api-interna.md) | Endpoints HTTP: rota, papel, request, response e erros |
| [webhook.md](tecnico/webhook.md) | Webhook do NetBox: assinatura, deduplicação, prevenção de laço |
| [provisionamento.md](tecnico/provisionamento.md) | Tabela 3.3: o que cada situação do device no NetBox faz no LibreNMS e no Netdisco; carência |
| [portal.md](tecnico/portal.md) | Páginas, handlers e permissões do portal |
| [cli.md](tecnico/cli.md) | Subcomandos e flags do binário `palantir` |
| [configuracao.md](tecnico/configuracao.md) | `config.yaml` e `secrets.yaml`, campo a campo |
| [regras.md](tecnico/regras.md) | R1–R13: onde cada regra é garantida e qual teste a prova |

## Operação (`operacao/`)

| Arquivo | Conteúdo |
| --- | --- |
| [comandos.md](operacao/comandos.md) | Referência de todos os alvos do `make` e dos comandos do `palantir`, com exemplos |
| [ambiente-local.md](operacao/ambiente-local.md) | Ambiente Docker: subir, carregar dados, roteiro de testes |
| [deploy-lxc.md](operacao/deploy-lxc.md) | Instalação no LXC, deploy e rollback |
| [runbook.md](operacao/runbook.md) | Operação diária, falhas comuns, backup e restauração |

## Decisões (`adr/`)

Registros de decisão de arquitetura, numerados e imutáveis. Uma decisão revista ganha uma nova ADR que substitui a anterior.

## Contratos externos (`apis/`)

Schemas e documentação de API das versões instaladas de NetBox (4.7.4), Netdisco (2.117000) e LibreNMS (26.10.2), com os modelos de resposta observados e as pendências de cada uma. Índice em [apis/README.md](apis/README.md). O código é escrito contra estes contratos; nunca invente endpoint, campo ou parâmetro.
