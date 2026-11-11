#!/usr/bin/env bash
# Espera o /readyz do Palantir local responder 200 (banco migrado, NetBox e
# fakes de pé). Uso: wait-ready.sh [segundos]
set -euo pipefail
limite="${1:-300}"
inicio=$(date +%s)
until curl -sf -o /dev/null "http://127.0.0.1:8080/readyz?strict=1"; do
  if (( $(date +%s) - inicio > limite )); then
    echo "palantir não ficou pronto em ${limite}s; /readyz:"
    curl -s "http://127.0.0.1:8080/readyz?strict=1" || true
    echo
    exit 1
  fi
  sleep 3
done
echo "palantir pronto em $(( $(date +%s) - inicio ))s"
