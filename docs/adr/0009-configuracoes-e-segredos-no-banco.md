# ADR 0009: Configurações e segredos no PostgreSQL

- Estado: aceita (implementação na tarefa M4.10)
- Data: 2026-12-14
- Muda: a R10 (segredos no banco, só cifrados) e a seção 3.2/3.3 do `desenvolvimento.md`

## Contexto

Até a 0.5, toda configuração vinha de dois arquivos no LXC: `config.yaml` e `secrets.yaml` (0600). Mudar um modo (`dry-run` → `apply`), um intervalo ou uma regra de site exigia editar o arquivo no servidor e reiniciar o serviço. Os perfis de credencial e os tokens já eram trocados pelo portal (M4.2, M4.8), mas o portal reescrevia o `secrets.yaml`, sem histórico de quem mudou o quê.

O NOC quer ajustar a operação pelo portal, com auditoria, e um único lugar com backup para os dados do Palantir.

## Decisão

1. **Chave `config_storage` no `config.yaml`:** `file` (padrão, comportamento até a 0.5) ou `database`. A troca é explícita: o ambiente local, os testes e quem ainda não migrou continuam como antes. O instalador de produção grava `database`.
2. **Configurações sem segredo no banco** (tabela `settings`, uma linha por grupo, com o trecho YAML do grupo, mais `settings_history`): `modes`, `schedules`, `concurrency`, `provision`, `reconcile`, `import`, `vlanpath` e `telegram`. Cada grupo é validado pelo mesmo carregador do arquivo (campo desconhecido é erro), com a configuração inteira, antes de gravar. Um campo ausente volta ao padrão, que é sempre o mais seguro.
3. **Ficam sempre no `config.yaml`:** `env`, `listen`, `database_url`, `trusted_proxies`, as URLs e limites das ferramentas, `portal` e `collectors`. São o necessário para subir; a URL de uma ferramenta anda junto do token dela; e a coleta direta pede uma habilitação fora do portal (R13).
4. **Semeadura:** na primeira subida com `database`, cada grupo que o `config.yaml` define e o banco não tem é copiado para o banco (autor `semeadura`). Depois disso vale o banco; um grupo do arquivo diferente do banco é ignorado com aviso no log.
5. **Segredos no banco, sempre cifrados** (tabela `secrets`): AES-256-GCM da biblioteca padrão, nonce aleatório por gravação e o nome do segredo como dado autenticado (AAD), para que um valor copiado de uma linha para outra não seja aceito. A chave mestra (32 bytes) fica em `/etc/inet-palantir/master.key` (0600), nunca no banco, no log ou no pacote. Cada valor guarda o `key_id` da chave que o cifrou; `palantir secret rotate-key` recifra tudo numa transação. O histórico (`secrets_history`) guarda só quem mudou e quando, nunca o valor. O portal e a API nunca devolvem um segredo.
6. **Ficam fora do banco:** a senha do PostgreSQL (`PGPASSWORD`, `~/.pgpass` ou `peer`) e a própria chave mestra.

## Consequências

- R10 passa a ser: "Segredos nunca em log, fixture, teste ou Git. No banco, só cifrados (AES-256-GCM) com a chave mestra guardada fora do banco; o valor nunca volta ao portal nem à API."
- Com `database`, todo subcomando que lê a configuração precisa do banco migrado e, para os segredos, da chave mestra. Sem a chave, ou com permissão aberta, o Palantir não inicia.
- O dump do banco passa a levar segredos cifrados; a chave mestra precisa de backup separado. Perdê-la é perder os segredos (é preciso informá-los de novo).
- Os grupos do banco são relidos a cada ciclo: um modo trocado no portal vale no ciclo seguinte, sem reiniciar. Intervalos (`schedules`) e a concorrência das filas só mudam ao reiniciar.
