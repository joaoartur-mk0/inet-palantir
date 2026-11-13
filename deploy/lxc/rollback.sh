#!/usr/bin/env bash
# Volta para o binário e a unit anteriores (make rollback). Troca os atuais
# pelos .prev, de modo que rodar de novo desfaz o rollback.
set -euo pipefail
cd "$(dirname "$0")"
. ./lib.sh

[ -x "$BIN.prev" ] || { log "não há versão anterior em $BIN.prev"; exit 1; }
UNIT="$UNIT_DIR/inet-palantir.service"

# troca a e a.prev de lugar (rodar de novo desfaz)
swap() {
  local f="$1" mode="$2"
  [ -f "$f.prev" ] || return 0
  cp -p "$f" "$f.rollback"
  install -m "$mode" "$f.prev" "$f"
  mv "$f.rollback" "$f.prev"
}
swap "$BIN" 0755
swap "$UNIT" 0644   # a unit volta junto: a versão anterior pode não aceitar flags da nova
$SYSTEMCTL daemon-reload
$SYSTEMCTL restart inet-palantir
wait_ready && log "em uso: $("$BIN" version)"
