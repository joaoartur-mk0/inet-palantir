# INET Palantir

Serviço em Go que integra o **NetBox** (fonte da verdade), o **Netdisco** (topologia L2) e o **LibreNMS** (monitoramento) na rede da INET: RBs MikroTik, switches Huawei e Datacom e OLTs ZTE. Ele importa para o NetBox o que já existe na rede, provisiona no Netdisco e no LibreNMS o que for cadastrado no NetBox, reconcilia o observado com o pretendido e publica um portal com pendências, mudanças e o mapa físico.

Produção em LXC no Proxmox; Docker só para testes locais.

## Versão atual: 0.5.5

| | |
| --- | --- |
| Versão | **0.5.5**, reconciliação e portal, com configurações no banco e provisionamento garantido |
| Data | 2026-12-14 |
| Release | [v0.5.5](https://github.com/joaoartur-mk0/inet-palantir/releases/tag/v0.5.5) |
| Mudanças | [CHANGELOG, seção 0.5.5](CHANGELOG.md#055---2026-12-14), [0.5.4](CHANGELOG.md#054---2026-12-07), [0.5.3](CHANGELOG.md#053---2026-12-07), [0.5.2](CHANGELOG.md#052---2026-12-02), [0.5.1](CHANGELOG.md#051---2026-12-02) e [0.5.0](CHANGELOG.md#050---2026-12-01) |
| Próxima | 0.6, topologia e VLANs com dados SNMP ([roadmap](docs/roadmap.md)) |

A 0.5.5 guarda as configurações no PostgreSQL (opcional, `config_storage: database`): os grupos sem segredo, com histórico, editados em Gerência → Configurações e válidos no ciclo seguinte, e os segredos sempre cifrados em AES-256-GCM com a chave mestra fora do banco (ADR 0009). Todo device cadastrado chega ao LibreNMS e ao Netdisco: o inventário de estado mostra em `/provisionamento` onde cada um está, o que falta é tentado de novo sozinho (5 min, 15 min, 1 h e depois `provision.retry_max`), o discover do Netdisco é conferido e a troca para falhou ou bloqueado avisa no Telegram; o cadastro exige platform e declara Monitorar. Traz também o Sincronizar, os caminhos de VLAN com findings, páginas e exportação, e a identidade visual INET no portal ([provisionamento.md](docs/tecnico/provisionamento.md#inventário-de-estado)). A 0.5.4 corrigiu o IP de gerência sem interface: o IP do SNMP é sempre o primário e, quando nenhuma fonte o informa numa interface (OLT com gerência fora de banda, IP público), vai para a interface virtual `mgmt` em vez de virar pendência. A 0.5.3 trouxe o cadastro pelo portal: o approver registra em `/cadastro` o device que nenhuma fonte enxerga (IP e perfil de credencial; nome, platform, site e role opcionais), que nasce no NetBox pelo ciclo da importação com a tag `monitorar`, e cria ou edita perfis de credencial (agora com Telnet) na gerência ([portal.md](docs/tecnico/portal.md#cadastro-de-devices)). A 0.5.2 cadastrou as conexões entre os devices no NetBox: wireless links, cable bundles por par de devices e retirada (`decommissioning`, nunca exclusão) da conexão que some por mais de `reconcile.link_absence_grace` (24 h por padrão), com devolução quando ela volta. Exige no token do Palantir as permissões de cable bundle e wireless link ([deploy-lxc.md](docs/operacao/deploy-lxc.md)). A 0.5.1 acrescentou o login próprio do portal, opcional (`portal.auth.mode: basic`), para acessar direto pelo IP sem proxy reverso ([deploy-lxc.md](docs/operacao/deploy-lxc.md#acesso-direto-pelo-ip-sem-proxy-modo-basic)); em produção completa, o modo `proxy` continua o recomendado.

O que a 0.5 entrega:

- **Reconcile:** o ciclo observado x NetBox roda a cada 2 minutos e 2 minutos depois de cada evento do NetBox, no modo `modes.reconcile` (dry-run por padrão). As divergências de cada execução ficam no PostgreSQL ([ADR 0007](docs/adr/0007-divergencias-no-postgres.md)).
- **Portal:** execuções, pendências, mudanças, consulta por equipamento e mapa físico por POP, atrás do proxy reverso do NOC, com os papéis viewer e approver ([portal.md](docs/tecnico/portal.md)).
- **Decisões:** o approver aprova devices novos sem site ou role, marca exceções, repete provisionamentos que falharam, testa as fontes e troca credenciais pela web.
- **Conexões:** cabos, wireless links e cable bundles cadastrados no NetBox a partir do observado; a conexão que some vai para `decommissioning` depois da carência e volta para `connected` quando reaparece.
- **Cadastro pelo portal:** o cadastro é a fonte dos devices (ADR 0010): criar, editar (na hora no NetBox) e excluir em cascata no NetBox, no LibreNMS e no Netdisco, com as credenciais de cada device cifradas no banco; em dry-run nada é gravado.
- **Resumo diário** no Telegram, com as pendências novas, o provisionamento e as mudanças das últimas 24 horas.

## Versões

| Versão | Nome | Status |
| --- | --- | --- |
| 0.1 | Fundação | lançada (v0.1.0, 2026-11-09) |
| 0.2 | Visão observada | lançada (v0.2.0, 2026-11-11) |
| 0.3 | Importação inicial | lançada (v0.3.0, 2026-11-23) |
| 0.4 | Provisionamento | lançada (v0.4.0, 2026-11-30) |
| **0.5** | **Reconciliação e portal** | **lançada (v0.5.0, 2026-12-01; v0.5.1 e v0.5.2, 2026-12-02; v0.5.3 e v0.5.4, 2026-12-07; v0.5.5, 2026-12-14)** |
| 0.6 | Topologia e VLANs (SNMP) | em andamento |
| 1.0 | Produção | planejada |
| Futuro | Coleta direta (API, SSH, Telnet) | depois da 1.0 ([ADR 0008](docs/adr/0008-escopo-1.0-so-snmp.md)) |

Detalhes de cada versão em [docs/roadmap.md](docs/roadmap.md) e no [CHANGELOG](CHANGELOG.md).

## Instalar e atualizar no LXC

Primeira instalação: `make package`, copie o pacote para o LXC e rode `./install.sh` ([deploy-lxc.md](docs/operacao/deploy-lxc.md#primeira-instalação)).

Atualização a partir da máquina de desenvolvimento (faça antes o backup do banco):

```bash
make deploy HOST=<lxc>
```

O deploy migra o banco, reinicia o serviço e confere o `/readyz`; se algo falhar, volta sozinho para a versão anterior. Para conferir a versão instalada:

```bash
runuser -u palantir -- palantir version
```

## Desenvolvimento

Requisitos: Go 1.26, Docker e `make`.

```bash
make check
```

```bash
make docker-up
```

```bash
make docker-test
```

O `make check` roda gofmt, golangci-lint, govulncheck, gosec e os testes. Os outros dois sobem o ambiente local (NetBox local e Netdisco e LibreNMS falsos) e rodam o roteiro de ponta a ponta ([ambiente-local.md](docs/operacao/ambiente-local.md)). Todos os comandos estão em [comandos.md](docs/operacao/comandos.md).

## Segurança e regras

O Palantir nunca escreve em equipamento de rede, nunca apaga objeto do NetBox e simula (dry-run) toda gravação externa até o modo `apply` ser ligado na configuração. As regras R1–R13 e os testes que as provam estão em [regras.md](docs/tecnico/regras.md).

## Documentação

- [docs/README.md](docs/README.md): índice e ordem de leitura.
- [docs/desenvolvimento.md](docs/desenvolvimento.md): especificação, módulos, banco, jobs, regras e tarefas.
- [docs/tecnico/](docs/tecnico/): o sistema como está implementado (configuração, CLI, API, portal, jobs).
- [docs/operacao/](docs/operacao/): ambiente local, deploy no LXC e runbook.
- [CONTRIBUTING.md](CONTRIBUTING.md): como contribuir.
