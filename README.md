# INET Palantir

**Português** · [English](README.en.md)

**Gerência central da rede de um provedor de internet, em Go.** Mantém NetBox, Netdisco e LibreNMS sincronizados com um único cadastro, documenta sozinho o que existe na rede e mostra onde cada sistema diverge.

![Matriz de sincronização: cada device no Palantir, NetBox, LibreNMS e Netdisco](docs/img/sincronizacao.png)

## O problema

Um provedor usa várias ferramentas para a mesma rede: o **NetBox** documenta, o **Netdisco** descobre a topologia L2 e o **LibreNMS** monitora. Sem integração, cada equipamento é cadastrado três vezes, a documentação envelhece e ninguém sabe qual sistema está certo.

## O que o Palantir faz

- **Um cadastro só.** O device é criado, editado ou excluído no portal, e o Palantir replica nos três sistemas. O que ele não consegue corrigir vira pendência com o motivo.
- **Documentação automática.** Interfaces, IPs, VLANs, cabos e enlaces vistos na rede vão para o NetBox, com toda divergência entre as fontes registrada.
- **Mapa físico e caminhos de VLAN.** Mostra enlaces sem cabo documentado, portas fora do ar, VLANs sem origem e laços, com exportação para Graphviz e draw.io.
- **Decisões com auditoria.** O NOC aprova devices descobertos e marca exceções no portal; o resumo diário sai no Telegram.

Trabalha com equipamentos MikroTik, Huawei, Datacom e ZTE, e **nunca escreve em nenhum deles**.

| Mapa físico | Pendências com o motivo |
| --- | --- |
| ![Mapa físico de um POP](docs/img/mapa.png) | ![Pendências abertas pelo ciclo](docs/img/pendencias.png) |

As telas são do ambiente local, com dados fictícios ou anonimizados, depois de aprovar os devices descobertos e com as gravações ligadas contra os serviços falsos.

## Como funciona

```mermaid
flowchart LR
    NOC([NOC]) --> Portal
    subgraph P[Palantir: um binário Go]
        Portal[Portal e cadastro] --> Ciclo
        Ciclo[Ciclo: observar, mesclar,<br/>comparar e aplicar] --> Prov[Provisionamento]
        Ciclo --> Mapas[Mapas e caminhos de VLAN]
        Mapas --> Portal
    end
    P <--> DB[(PostgreSQL:<br/>dados e fila de jobs)]
    Ciclo <--> NetBox
    NetBox -- webhook --> Ciclo
    Prov --> LibreNMS
    Prov --> Netdisco
    LibreNMS -- observado --> Ciclo
    Netdisco -- observado --> Ciclo
    Rede[Equipamentos] -- SNMP --> LibreNMS
    Rede -- SNMP --> Netdisco
```

O ciclo roda em intervalos regulares e também depois de cada evento do NetBox. Detalhes em [arquitetura.md](docs/tecnico/arquitetura.md).

## Decisões que moldaram o projeto

**Quem é a fonte da verdade?** Primeiro foi o NetBox. Em produção, devices apagados dele voltavam pela importação e nunca chegavam ao Netdisco. A [ADR 0010](docs/adr/0010-palantir-gerencia-principal.md) passou a fonte para o cadastro do Palantir: o que alguém apaga ou edita fora do portal é recriado ou desfeito, e a exclusão ocorre em cascata.

**Como automatizar gravações sem causar um acidente?** Tudo nasce em simulação ([ADR 0004](docs/adr/0004-simulacao-padrao.md)): cada função que grava fora do Palantir recebe o modo explicitamente, e em `dry-run` nada é enviado. Rodar de novo não duplica nem apaga.

**E quando as fontes discordam?** Há uma ordem fixa de desempate: o Netdisco vence em topologia e VLAN, e o LibreNMS, em estado. Nada é resolvido em silêncio: cada divergência fica no banco com o valor de cada fonte e a regra aplicada ([ADR 0007](docs/adr/0007-divergencias-no-postgres.md)).

As outras estão no [índice de ADRs](docs/adr/README.md).

## Stack

| Camada | Escolha |
| --- | --- |
| Serviço | Go, Gin, monólito modular em binário único |
| Dados e fila | PostgreSQL 16, pgx, sqlc, goose e River, sem Redis |
| Portal | `html/template`, htmx e Cytoscape.js embutidos no binário, sem build de front-end |
| Integrações | cliente do NetBox gerado do OpenAPI; clientes próprios para Netdisco e LibreNMS |
| Entrega | LXC no Proxmox com systemd; o deploy volta sozinho se a verificação falhar |

## Qualidade e segurança

- **Regras de domínio testadas:** as regras R0 a R13 têm testes com o número delas no nome (`TestR4_ExclusaoSoPeloPortal`), exceto a R1, cujo teste entra com os coletores. Veja [regras.md](docs/tecnico/regras.md).
- **Testes com banco real**, em PostgreSQL descartável, e roteiro de ponta a ponta contra um NetBox local.
- **CI** com lint, código gerado, build, `govulncheck`, `gosec` e `opengrep`.
- **Segredos** cifrados no banco com AES-256-GCM e a chave mestra fora dele. A exceção está na [ADR 0011](docs/adr/0011-device-auth-do-netdisco.md).

## Rodar localmente

Requisitos: Docker com Compose, `make` e `curl`. O ambiente traz um NetBox local e versões falsas do Netdisco e do LibreNMS; nenhum equipamento é acessado.

```bash
make docker-up
```

```bash
make docker-seed
```

O portal fica em `http://127.0.0.1:8080` e recebe o usuário pelo cabeçalho `X-Forwarded-User`, como viria do proxy reverso; sem ele, responde `401`. Para conferir:

```bash
curl -s -o /dev/null -w '%{http_code}\n' -H 'X-Forwarded-User: noc-chefe' http://127.0.0.1:8080/
```

A primeira subida leva alguns minutos, por causa das migrações do NetBox. Como abrir no navegador e o que testar: [ambiente-local.md](docs/operacao/ambiente-local.md).

Para desenvolver (Go 1.26):

```bash
make check
```

## Estado e limites

Versão atual: **0.5.5** ([CHANGELOG](CHANGELOG.md)). Em andamento: 0.6, topologia e VLANs ([roadmap](docs/roadmap.md)).

- O cadastro como fonte e a exclusão em cascata estão no código, mas ainda não em uma versão lançada.
- Os dados vêm só do que o Netdisco e o LibreNMS leem por SNMP. A coleta direta nos equipamentos fica para depois da 1.0 ([ADR 0008](docs/adr/0008-escopo-1.0-so-snmp.md)).
- Onde o SNMP não informa, como a tradução de VLAN nas OLTs, o caminho aparece como parcial, com o motivo.

## Documentação

| Para | Leia |
| --- | --- |
| Entender o sistema | [arquitetura](docs/tecnico/arquitetura.md), [módulos](docs/tecnico/modulos.md) e [regras](docs/tecnico/regras.md) |
| Conhecer o portal | [portal.md](docs/tecnico/portal.md) |
| Instalar e operar | [deploy no LXC](docs/operacao/deploy-lxc.md), [comandos](docs/operacao/comandos.md) e [runbook](docs/operacao/runbook.md) |
| Contribuir | [CONTRIBUTING](CONTRIBUTING.md) e [especificação](docs/desenvolvimento.md) |

Índice completo em [docs/README.md](docs/README.md).
