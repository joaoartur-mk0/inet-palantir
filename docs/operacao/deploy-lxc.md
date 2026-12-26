# Deploy no LXC

> Especificação: desenvolvimento.md, seções 3.4 e 3.5. Arquivos: `deploy/lxc/`, alvos `package`, `deploy` e `rollback` do `Makefile`.

`make deploy` e `make rollback` só com pedido explícito, e nunca contra produção a partir do desenvolvimento (`CLAUDE.md`, seção 3). Até a homologação, a importação grava apenas no NetBox de laboratório.

## Requisitos do LXC

- LXC não privilegiado com Debian 12, 2 vCPU, 4 GB de RAM e 20 GB de disco, na VLAN de gerência.
- Acesso por SSH a partir da máquina que roda `make deploy` (usuário `root` por padrão; `SSH_USER=` troca).
- Acesso HTTP do LXC ao NetBox, ao Netdisco e ao LibreNMS.
- Proxy reverso com TLS e autenticação na frente do Palantir (exemplo do Caddy em `deploy/lxc/Caddyfile.example`). O Palantir escuta só em `127.0.0.1:8080`.

## No NetBox, antes da instalação (manual)

Usuário de serviço `palantir`, sem senha, com um token v2 (vai no `palantir setup`) e estas permissões (Admin → Permissions). O ambiente local cria as três primeiras em `deploy/docker/seed/base.py`; a de exclusão não, então lá a exclusão pelo portal só pode ser testada em dry-run:

| Permissão | Ações | Objetos |
| --- | --- | --- |
| leitura | `view` | DCIM: device, interface, cable, cable bundle, site, device role, platform, device type, manufacturer; IPAM: IP address, VLAN, VLAN group, prefix; Wireless: wireless link; Extras: custom field, tag, journal entry |
| importação | `add`, `change` (sem `delete`, R4) | DCIM: device, interface, cable, cable bundle, platform, device type, manufacturer; IPAM: IP address, VLAN; Wireless: wireless link; Extras: tag |
| journal (0.4) | `add` | Extras: journal entry (resultado do `post_provision_check`) |
| exclusão (ADR 0010) | `delete` | DCIM: device, só para a exclusão pelo portal (R4) |

Na atualização para a 0.5.2, acrescente **cable bundle** (DCIM) e **wireless link** (Wireless) às permissões de leitura e de importação. Sem elas, o ciclo segue, avisa no log e não cria bundles nem wireless links.

Na atualização para a 0.5.3, a migração 00010 (`portal_devices`) é aplicada pelo `palantir migrate` da instalação; o token não precisa de permissão nova. O cadastro pelo portal grava no modo `modes.approve_pending` (dry-run por padrão).

Na atualização para a 0.5.4, não há migração nem permissão nova. No primeiro ciclo em apply, os devices cujo IP de gerência nenhuma fonte informa numa interface ganham a interface virtual `mgmt` com esse IP como primário.

Na atualização para a 0.5.5, as migrações 00011 a 00015 (`vlan_paths`, `settings`, `secrets`, `device_inventory` e o Monitorar do cadastro) são aplicadas pelo `palantir migrate` da instalação; o token não precisa de permissão nova. As configurações continuam no `config.yaml` até `config_storage: database` (veja Troca de credenciais); `provision.retry_max` é opcional (padrão 6 h). O cadastro pelo portal passa a exigir a platform. O primeiro reconcile completo preenche o inventário de `/provisionamento`.

Os **sites** também são manuais. O resto do cadastro base (custom fields, tags, fabricantes, platforms e roles) é criado pelo `palantir netbox-init` depois da instalação, com um token de administrador que não é gravado.

## Webhook no NetBox (manual)

A partir da 0.4, o NetBox avisa o Palantir de cada mudança de device. Em Operations → Integrations:

1. **Webhook**: URL `https://<palantir>/api/v1/webhooks/netbox`, método `POST`, content type `application/json`, sem body template (o Palantir lê o corpo padrão) e **secret** igual ao `netbox_webhook_secret` do `secrets.yaml`.
2. **Event rule**: object types `DCIM > Device` e `IPAM > IP Address` (o IP primário mudado no IPAM não gera evento de device), eventos *created*, *updated* e *deleted*, ação *Webhook* com o webhook acima.

O NetBox não reenvia um webhook recusado, por padrão: um evento que chega com o banco do Palantir fora (resposta 500) se perde. Defina `RQ_RETRY_MAX` (ex.: `5`) e `RQ_RETRY_INTERVAL` na configuração do NetBox para ele tentar de novo; a reconciliação periódica (0.5) cobre o que ainda escapar.

No `config.yaml`, `netbox.webhook_sources` recebe o IP de onde o NetBox sai para o Palantir. O Caddy deixa a rota do webhook fora da autenticação básica (`deploy/lxc/Caddyfile.example`); ela é protegida pela assinatura e pela origem ([webhook.md](../tecnico/webhook.md)). Para conferir: editar um device no NetBox e procurar `webhook do netbox enfileirado` no `journalctl -u inet-palantir`.

## Portal (0.5)

O Caddy autentica (basic auth) e repassa o usuário em `X-Forwarded-User`; o exemplo `deploy/lxc/Caddyfile.example` já recusa origens fora da rede do NOC e substitui qualquer `X-Forwarded-User` enviado pelo cliente. No `config.yaml`:

```yaml
trusted_proxies: ["127.0.0.1", "::1"]   # o Caddy no próprio LXC
portal:
  sources: ["10.0.0.0/24"]              # rede do NOC (a mesma do Caddyfile)
  auth:
    user_header: X-Forwarded-User
    approver_users: [noc-chefe]          # os demais usuários do Caddy são viewer
```

Para conferir: abra `https://<palantir>/` com um usuário do Caddy; a barra mostra o usuário e o papel. Detalhes em [portal.md](../tecnico/portal.md).

### Acesso direto pelo IP, sem proxy (modo `basic`)

Enquanto o proxy não estiver montado, o próprio Palantir pode pedir usuário e senha. No `config.yaml`:

```yaml
listen: "0.0.0.0:8080"
portal:
  base_url: "http://<ip-do-lxc>:8080"
  sources: ["10.0.0.0/24"]              # rede do NOC: sem proxy, é a única restrição de origem
  auth:
    mode: basic
    approver_users: [noc]
```

Crie o usuário (a senha é pedida duas vezes, sem eco; só o hash vai para o `secrets.yaml`) e reinicie:

```bash
runuser -u palantir -- palantir secret set-user noc
systemctl restart inet-palantir
```

Abra `http://<ip-do-lxc>:8080/` e entre com o usuário. Sem TLS, a senha trafega sem criptografia na rede: mantenha `portal.sources` restrito. `/healthz`, `/readyz` (que mostra quais ferramentas respondem) e o webhook do NetBox ficam fora do login e do `portal.sources`: limite a porta 8080 à rede do NOC e ao NetBox no firewall do LXC ou do Proxmox. Quando o proxy estiver pronto, volte para `mode: proxy` e `listen: "127.0.0.1:8080"`.

## Layout

| Caminho | Conteúdo | Dono e permissão |
| --- | --- | --- |
| `/usr/local/bin/palantir` | binário em uso | `root`, 0755 |
| `/usr/local/bin/palantir.prev` | binário anterior (rollback) | `root`, 0755 |
| `/etc/inet-palantir/config.yaml` | configuração | `root:palantir`, 0640 |
| `/etc/inet-palantir/secrets.yaml` | symlink para o arquivo abaixo (desde a 0.5) | `root` |
| `/var/lib/inet-palantir/secrets/secrets.yaml` | tokens (R10); gravável pelo serviço para a troca pelo portal | `palantir:palantir`, 0600 (diretório 0700) |
| `/var/lib/inet-palantir/import/` | planilhas de cada importação | `palantir`, 0750 |
| `/var/lib/inet-palantir/portal/` | reservado ao portal (as páginas são servidas pelo `serve`) | `palantir`, 0750 |
| `/etc/systemd/system/inet-palantir.service` | unit | `root`, 0644 |

O banco é o PostgreSQL local, banco e papel `palantir`, com autenticação `peer` pelo socket: `database_url: "postgres:///palantir?host=/var/run/postgresql"`, sem senha em arquivo nenhum.

## Primeira instalação

Na máquina de desenvolvimento:

```bash
make package                                   # dist/inet-palantir-<versão>.tar.gz
scp dist/inet-palantir-<versão>.tar.gz root@<lxc>:/tmp/
```

No LXC, como root:

```bash
cd /tmp && tar xzf inet-palantir-<versão>.tar.gz && cd inet-palantir-<versão>
./install.sh
```

O `install.sh` é idempotente e:

1. instala o PostgreSQL e o `curl` se faltarem;
2. cria o usuário de sistema `palantir`, os diretórios e o papel e o banco `palantir`;
3. instala o binário e a unit;
4. sem `config.yaml`, roda o instalador interativo `palantir setup`, que pergunta o perfil (produção ou testes), os endereços do NetBox, do Netdisco e do LibreNMS e os tokens, sem eco na tela;
5. acerta dono e permissão dos arquivos, roda `palantir migrate` como o usuário `palantir`, habilita e sobe o serviço e espera o `/readyz`.

Depois da instalação:

1. Preencha as regras `import.sites` e `import.roles` em `/etc/inet-palantir/config.yaml` ([configuracao.md](../tecnico/configuracao.md)) e crie no NetBox os sites citados.
2. Crie o cadastro base com um token de administrador do NetBox, que não é gravado. Num terminal, o token é pedido sem eco:
   ```bash
   runuser -u palantir -- palantir netbox-init          # o que falta (pede o token de admin)
   runuser -u palantir -- palantir netbox-init --apply  # cria
   ```
   Sem terminal, passe o token pela variável sem digitá-lo na linha de comando (não fica no histórico nem no `ps`):
   ```bash
   read -rs PALANTIR_NETBOX_ADMIN_TOKEN && export PALANTIR_NETBOX_ADMIN_TOKEN
   runuser -u palantir --whitelist-environment=PALANTIR_NETBOX_ADMIN_TOKEN -- palantir netbox-init --apply
   unset PALANTIR_NETBOX_ADMIN_TOKEN
   ```
3. Rode `runuser -u palantir -- palantir import` (dry-run) e revise as planilhas em `/var/lib/inet-palantir/import/<data-hora>/`, principalmente `nao_resolvidos.csv`.
4. Com as regras afinadas, `runuser -u palantir -- palantir import --apply`.

## Troca de credenciais

Sem editar o `secrets.yaml` à mão e sem reinstalar:

```bash
runuser -u palantir -- palantir secret list                 # o que está definido, sem valores
runuser -u palantir -- palantir secret set librenms_token   # pede o valor sem eco, valida e grava
systemctl restart inet-palantir                             # o serve lê o valor novo
runuser -u palantir -- palantir check                       # confere as três ferramentas
```

Pelo portal: em **Gerência** (só approver), escolha a chave, informe o valor e grave. O Palantir valida a configuração inteira, grava e reinicia sozinho; confira com **Testar conexão**. O `journalctl -u inet-palantir` registra quem trocou qual chave, nunca o valor. O `install.sh` e o `update.sh` movem o `secrets.yaml` para `/var/lib/inet-palantir/secrets/` e deixam o symlink em `/etc/inet-palantir/`, porque o serviço só grava em `/var/lib/inet-palantir`.

Com `config_storage: database` (padrão do `palantir setup` de produção desde a M4.10, ADR 0009), os segredos ficam no banco, cifrados com a chave mestra `/etc/inet-palantir/master.key`, que o `install.sh` e o `update.sh` criam se não existir. Os mesmos comandos e a gerência do portal gravam no banco; o `secrets.yaml` só é importado na primeira subida e depois pode ser apagado. **Guarde uma cópia da chave mestra fora do servidor** (o backup do banco não a inclui); para trocá-la, `palantir secret rotate-key` e `systemctl restart inet-palantir`. Uma instalação existente passa a usar o banco acrescentando `config_storage: database` ao `config.yaml` e reiniciando.

Para o Netdisco, `netdisco.auth: login` com um usuário de leitura (`netdisco_username` e `netdisco_password`) evita trocar a chave quando ela expira: o Palantir obtém outra sozinho ([configuracao.md](../tecnico/configuracao.md#netdisco)). Com login, crie outro usuário para os comandos manuais (`netdisco_cli_username` e `netdisco_cli_password`), para um `palantir import` não derrubar a chave do `serve`.

## Resumo diário (0.5)

O `serve` manda o resumo das últimas 24 horas no horário de `schedules.daily_summary` (padrão `08:00`), no fuso do LXC: confira com `timedatectl` e, se preciso, `timedatectl set-timezone America/Sao_Paulo` antes de subir o serviço. Para ver o texto antes de ligar o Telegram:

```bash
runuser -u palantir -- palantir summary
```

Com `telegram.mode: send`, `chat_id` e `telegram_bot_token`, o resumo vai ao Telegram; `palantir summary --send` testa o envio na hora.

## Provisionamento (0.4)

Com `modes.provision: dry-run` (padrão), o `serve` decide e registra em `provisioning_log`, sem gravar no LibreNMS nem no Netdisco. Antes de passar para `apply`:

- **LibreNMS:** o token precisa de permissão para cadastrar, alterar e remover devices (usuário administrador ou de escrita global).
- **Netdisco:** o usuário do `serve` precisa poder pôr jobs na fila (`POST /api/v1/queue/jobs`); pode exigir `admin` ou `port_control`.
- **PostgreSQL:** cada job de provisionamento usa uma conexão a mais, fora do pool, para a trava do device (até `provision.concurrency`); o `max_connections` padrão (100) sobra para o LXC.
- **SNMP:** cada device com Monitorar precisa da própria credencial SNMP (v1 ou v2c) no cadastro do portal (ADR 0010). Os perfis antigos de `credential_profiles` são copiados uma vez para os devices que os usam.
- Conferir em dry-run: `SELECT created_at, target, action, result, detail FROM provisioning_log ORDER BY id DESC LIMIT 20;` mostra o que seria feito; pendências `provision_blocked` mostram os devices que faltam dados.

## device_auth do Netdisco (M4.18)

Opcional (`netdisco.device_auth.enabled`, ADR 0011). O Palantir grava a community de cada device no `deployment.yml` do Netdisco por SSH e reinicia o backend. No host do Netdisco (manual, uma vez):

1. Usuário de serviço sem senha e sem shell interativo para outra coisa: `useradd -m -s /bin/sh palantir`.
2. No LXC do Palantir, gere a chave (`ssh-keygen -t ed25519 -N '' -f /etc/inet-palantir/netdisco_ed25519`, 0600, dono `palantir`) e ponha a pública em `~palantir/.ssh/authorized_keys` no host do Netdisco.
3. Fixe a chave do host: `ssh-keyscan -p 22 <host> > /etc/inet-palantir/netdisco_known_hosts`, conferindo a impressão digital com a do servidor (`ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub` lá).
4. Sudo só com os comandos fixos (`visudo -f /etc/sudoers.d/palantir`), trocando o caminho e a unidade pelos da configuração:

```text
palantir ALL=(netdisco) NOPASSWD: /usr/bin/cat -- /home/netdisco/environments/deployment.yml
palantir ALL=(netdisco) NOPASSWD: /usr/bin/touch -- /home/netdisco/environments/deployment.yml.palantir.tmp
palantir ALL=(netdisco) NOPASSWD: /usr/bin/chmod 600 -- /home/netdisco/environments/deployment.yml.palantir.tmp
palantir ALL=(netdisco) NOPASSWD: /usr/bin/dd of=/home/netdisco/environments/deployment.yml.palantir.tmp status=none
palantir ALL=(netdisco) NOPASSWD: /usr/bin/mv -f -- /home/netdisco/environments/deployment.yml.palantir.tmp /home/netdisco/environments/deployment.yml
palantir ALL=(root) NOPASSWD: /usr/bin/systemctl restart netdisco-backend
```

5. Deixe o `deployment.yml` com permissão 0600 do usuário do Netdisco (a community fica nele em texto puro: exceção da R10).
6. Ligue em `config.yaml` (bloco `netdisco.device_auth`, [configuracao.md](../tecnico/configuracao.md#device_auth-do-netdisco-m418-adr-0011)) com `modes.provision: dry-run` primeiro: a página Sincronização mostra o que mudaria. Depois, `apply`.

Cada reinício interrompe os jobs em curso no Netdisco; `restart_interval` (padrão 10 min) junta as mudanças. Falha vira a pendência `netdisco_device_auth_falhou`.

## Atualização (`make deploy HOST=<lxc>`)

1. `make package` gera o pacote da versão atual.
2. O pacote vai por `scp` para `/tmp` do LXC e é extraído.
3. `update.sh` guarda o binário em uso em `palantir.prev`, instala o novo e a unit, roda `palantir migrate`, reinicia o serviço e espera o `/readyz` responder 200 (até 60 s). O endereço vem do `listen` do `config.yaml` (escuta em todas as interfaces é consultada por `127.0.0.1`).
4. Se a migração, o reinício ou o `/readyz` falharem, o binário e a unit anteriores voltam, o serviço é reiniciado e o comando sai com erro.

O `/readyz` simples só depende do banco e das migrações; NetBox, Netdisco e LibreNMS fora do ar não derrubam um deploy (decisão de 2026-11-11). `/readyz?strict=1` mostra tudo.

As migrações só avançam. Se uma migração já aplicada quebrar a versão anterior, voltar o binário não basta: a volta do banco é pelo backup.

## Rollback (`make rollback HOST=<lxc>`)

Copia `rollback.sh` para o LXC e troca `palantir` e a unit pelos `.prev`, guardando os atuais como os novos `.prev`: rodar de novo desfaz o rollback. Reinicia o serviço e espera o `/readyz`.

## Verificação pós-deploy

```bash
systemctl status inet-palantir
journalctl -u inet-palantir -n 50
curl -s http://127.0.0.1:8080/readyz
curl -s 'http://127.0.0.1:8080/readyz?strict=1'
runuser -u palantir -- palantir version
runuser -u palantir -- palantir check
```

## Isolamento do systemd

A unit usa `NoNewPrivileges`, `ProtectSystem=strict`, `ProtectHome` e `PrivateTmp`, com escrita só em `/var/lib/inet-palantir`. Em LXC não privilegiado, alguma dessas opções pode falhar; valide na primeira instalação e remova só a que falhar.

## Teste dos scripts

Os scripts aceitam caminhos e comandos por variáveis de ambiente (`PALANTIR_BIN`, `PALANTIR_ETC`, `PALANTIR_UNIT_DIR`, `PALANTIR_SYSTEMCTL`, `PALANTIR_READYZ`, `PALANTIR_READY_TIMEOUT`, `PALANTIR_AS_USER`), só para testá-los fora do LXC. Em 2026-11-12, `update.sh` e `rollback.sh` foram exercitados assim na máquina de desenvolvimento: atualização com `/readyz` ok, atualização com `/readyz` fora (voltou para a versão anterior) e rollback manual. A primeira instalação real num LXC de laboratório ainda está pendente.
