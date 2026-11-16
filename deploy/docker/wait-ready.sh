#!/usr/bin/env bash
# Espera o ambiente local ficar de pé: /readyz do Palantir com 200 (banco
# migrado) e o NetBox local respondendo por HTTP. Não exige o token do
# NetBox, que só existe depois do make docker-base; as checagens
# autenticadas de cada ferramenta ficam no smoke.sh. Uso: wait-ready.sh [segundos]
set -euo pipefail
limite="${1:-300}"
inicio=$(date +%s)

netbox_up() {
  local code
  code=$(curl -s -o /dev/null -w '%{http_code}' http://127.0.0.1:8000/login/ || true)
  [[ "$code" =~ ^[23] ]]
}

until curl -sf -o /dev/null http://127.0.0.1:8080/readyz && netbox_up; do
  if (( $(date +%s) - inicio > limite )); then
    echo "ambiente local não ficou pronto em ${limite}s; /readyz:"
    curl -s http://127.0.0.1:8080/readyz || true
    echo
    exit 1
  fi
  sleep 3
done
echo "palantir pronto em $(( $(date +%s) - inicio ))s"
