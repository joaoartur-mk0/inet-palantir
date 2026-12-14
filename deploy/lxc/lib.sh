# Funções comuns dos scripts do LXC. Os caminhos podem ser trocados por
# variáveis de ambiente só para teste local dos scripts.
BIN="${PALANTIR_BIN:-/usr/local/bin/palantir}"
ETC="${PALANTIR_ETC:-/etc/inet-palantir}"
VAR="${PALANTIR_VAR:-/var/lib/inet-palantir}"
UNIT_DIR="${PALANTIR_UNIT_DIR:-/etc/systemd/system}"
SYSTEMCTL="${PALANTIR_SYSTEMCTL:-systemctl}"

# readyz_url monta o endereço do /readyz a partir do listen do config.yaml
# (o palantir setup aceita qualquer endereço). Escuta em todas as
# interfaces (0.0.0.0, [::] ou só a porta) é consultada pelo loopback.
readyz_url() {
  local listen host port
  listen=$(sed -n 's/^listen:[[:space:]]*"\{0,1\}\([^"[:space:]]*\)"\{0,1\}.*/\1/p' "$ETC/config.yaml" 2>/dev/null | head -1)
  listen="${listen:-127.0.0.1:8080}"
  port="${listen##*:}"
  host="${listen%:*}"
  case "$host" in ""|0.0.0.0|"[::]"|"::") host=127.0.0.1 ;; esac
  echo "http://$host:$port/readyz"
}
AS_PALANTIR="${PALANTIR_AS_USER:-runuser -u palantir --}"

log() { echo "[inet-palantir] $*"; }

# migrate roda como o usuário do serviço (autenticação peer no PostgreSQL).
migrate() {
  $AS_PALANTIR "$BIN" migrate --config "$ETC/config.yaml"
}

# wait_ready espera o /readyz simples (só banco e migrações decidem; as
# ferramentas são informativas, decisão de 2026-11-11).
wait_ready() {
  local limite="${PALANTIR_READY_TIMEOUT:-60}" inicio
  inicio=$(date +%s)
  local url="${PALANTIR_READYZ:-$(readyz_url)}"
  until curl -sf -o /dev/null "$url"; do
    if (( $(date +%s) - inicio > limite )); then
      log "$url não respondeu 200 em ${limite}s"
      return 1
    fi
    sleep 2
  done
}

# master_key cria a chave mestra dos segredos no banco (config_storage:
# database, ADR 0009) se ela não existir; nunca a sobrescreve. Dona do
# usuário do serviço, 0600.
master_key() {
  if [ ! -f "$ETC/master.key" ]; then
    log "criando a chave mestra em $ETC/master.key: guarde uma cópia fora do servidor"
    "$BIN" secret init-key --master-key "$ETC/master.key"
  fi
  chown palantir:palantir "$ETC/master.key" && chmod 0600 "$ETC/master.key"
}

# secrets_to_var move o secrets.yaml para $VAR/secrets e deixa um symlink
# em $ETC: o serviço (ProtectSystem=strict, só $VAR gravável) troca
# credenciais pelo portal sem poder alterar o config.yaml. Idempotente.
secrets_to_var() {
  local dir="$VAR/secrets"
  install -d -o palantir -g palantir -m 0700 "$dir"
  if [ -f "$ETC/secrets.yaml" ] && [ ! -L "$ETC/secrets.yaml" ]; then
    log "movendo secrets.yaml para $dir (symlink em $ETC)"
    mv "$ETC/secrets.yaml" "$dir/secrets.yaml"
    ln -s "$dir/secrets.yaml" "$ETC/secrets.yaml"
  fi
  chown palantir:palantir "$dir/secrets.yaml" && chmod 0600 "$dir/secrets.yaml"
}
