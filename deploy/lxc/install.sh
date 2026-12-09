#!/usr/bin/env bash
# Primeira instalação do INET Palantir num LXC Debian (docs/operacao/deploy-lxc.md).
# Roda como root, de dentro do pacote extraído (make package):
#   tar xzf inet-palantir-<versão>.tar.gz && cd inet-palantir-<versão> && ./install.sh
# Cria o usuário de serviço, os diretórios, o banco (autenticação peer, sem
# senha) e a unit; chama o palantir setup se ainda não houver configuração;
# migra e sobe o serviço. Rodar de novo não refaz o que já existe.
set -euo pipefail
cd "$(dirname "$0")"
. ./lib.sh

[ "$(id -u)" = 0 ] || { echo "rode como root"; exit 1; }

if ! command -v psql >/dev/null || ! command -v curl >/dev/null || ! command -v git >/dev/null; then
  log "instalando PostgreSQL, curl e git (histórico, M6.4)"
  apt-get update -q && apt-get install -y -q postgresql curl git
fi

id palantir >/dev/null 2>&1 || useradd --system --home-dir "$VAR" --shell /usr/sbin/nologin palantir
install -d -o root -g palantir -m 0750 "$ETC"
install -d -o palantir -g palantir -m 0750 "$VAR" "$VAR/import" "$VAR/portal"
install -d -o palantir -g palantir -m 0700 "$VAR/historico"

if ! runuser -u postgres -- psql -tAc "SELECT 1 FROM pg_roles WHERE rolname='palantir'" | grep -q 1; then
  log "criando o papel e o banco palantir no PostgreSQL"
  runuser -u postgres -- createuser palantir
fi
if ! runuser -u postgres -- psql -tAc "SELECT 1 FROM pg_database WHERE datname='palantir'" | grep -q 1; then
  runuser -u postgres -- createdb -O palantir palantir
fi

install -o root -g root -m 0755 bin/palantir "$BIN"
install -o root -g root -m 0644 inet-palantir.service "$UNIT_DIR/inet-palantir.service"

if [ ! -f "$ETC/config.yaml" ]; then
  log "sem configuração: rodando o instalador interativo"
  "$BIN" setup --dir "$ETC"
fi
# config.yaml: root escreve, o grupo do serviço lê. secrets.yaml: só o
# usuário do serviço, 0600 (o Palantir recusa permissão mais aberta, R10),
# em $VAR/secrets para a troca de credenciais pelo portal.
chown root:palantir "$ETC/config.yaml" && chmod 0640 "$ETC/config.yaml"
secrets_to_var

migrate
$SYSTEMCTL daemon-reload
$SYSTEMCTL enable --now inet-palantir
wait_ready && log "instalado: $("$BIN" version)"
