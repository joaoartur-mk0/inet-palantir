#!/usr/bin/env bash
# Roteiro de ponta a ponta do ambiente local (make docker-test). Versão 0.1:
# saúde do serviço, idempotência da migração e cadastro do seed.
set -euo pipefail
cd "$(dirname "$0")"
compose=(docker compose -f docker-compose.yml)
falhas=0
ok()    { echo "ok    $1"; }
falha() { echo "FALHA $1"; falhas=$((falhas + 1)); }

./wait-ready.sh 300

code=$(curl -s -o /dev/null -w '%{http_code}' http://127.0.0.1:8080/healthz)
[ "$code" = 200 ] && ok "/healthz 200" || falha "/healthz respondeu $code"

ready=$(curl -s http://127.0.0.1:8080/readyz)
for c in database netbox netdisco librenms; do
  echo "$ready" | grep -q "\"$c\":{\"ok\":true" && ok "/readyz $c" || falha "/readyz $c: $ready"
done

out=$("${compose[@]}" run --rm -T palantir-migrate 2>&1)
echo "$out" | grep -q '"atualizado":true' && ok "migrate idempotente" || falha "migrate: $out"

versao=$("${compose[@]}" exec -T palantir palantir --version)
echo "$versao" | grep -q "palantir $(cat ../../VERSION)" && ok "versão: $versao" || falha "versão: $versao"

seed=$("${compose[@]}" exec -T netbox /opt/netbox/venv/bin/python /opt/netbox/netbox/manage.py nbshell -c "$(cat seed/check.py)" 2>&1)
echo "$seed" | grep -q SEED-OK && ok "seed do NetBox" || falha "seed: $(echo "$seed" | grep SEED || echo "$seed" | tail -5)"

if (( falhas > 0 )); then
  echo "$falhas verificação(ões) falharam"
  exit 1
fi
echo "ambiente local ok"
