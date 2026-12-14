#!/usr/bin/env bash
# Atualização chamada pelo make deploy, dentro do pacote extraído no LXC.
# Guarda o binário atual, instala o novo, migra, reinicia e confere o
# /readyz; se algo falhar, volta sozinho para a versão anterior.
set -euo pipefail
cd "$(dirname "$0")"
. ./lib.sh

[ -x "$BIN" ] || { log "$BIN não existe: faça a primeira instalação com install.sh"; exit 1; }

UNIT="$UNIT_DIR/inet-palantir.service"

volta() {
  log "falhou: voltando para a versão anterior"
  install -m 0755 "$BIN.prev" "$BIN"
  # A unit volta junto: a versão anterior pode não aceitar flags da nova.
  [ -f "$UNIT.prev" ] && install -m 0644 "$UNIT.prev" "$UNIT"
  $SYSTEMCTL daemon-reload
  $SYSTEMCTL restart inet-palantir
  wait_ready && log "versão anterior de volta: $("$BIN" version)"
  exit 1
}

cp -p "$BIN" "$BIN.prev"
# Sem unit atual, um .prev antigo não pode voltar no lugar dela.
if [ -f "$UNIT" ]; then cp -p "$UNIT" "$UNIT.prev"; else rm -f "$UNIT.prev"; fi
log "atual: $("$BIN" version); nova: $(bin/palantir version)"
install -m 0755 bin/palantir "$BIN"
install -m 0644 inet-palantir.service "$UNIT"
$SYSTEMCTL daemon-reload
# Instalações anteriores à 0.5 têm o secrets.yaml em $ETC; o symlink
# também serve à versão anterior, se ela voltar.
secrets_to_var || volta
master_key || volta

# A migração só avança. Se ela falhar, o binário anterior volta; se uma
# migração aplicada quebrar a versão anterior, a volta do banco é pelo
# backup (docs/operacao/deploy-lxc.md).
migrate || volta
$SYSTEMCTL restart inet-palantir || volta
wait_ready || volta
log "atualizado: $("$BIN" version)"
