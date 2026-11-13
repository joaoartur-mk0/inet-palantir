#!/usr/bin/env bash
# Roteiro de ponta a ponta do ambiente local (make docker-test): saúde do
# serviço, idempotência da migração, cadastro do seed, coleta (só leitura)
# do Netdisco, do LibreNMS e do NetBox e importação automática no NetBox
# local (dry-run, apply e reaplicação sem mudanças).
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

collect=("${compose[@]}" exec -T palantir palantir collect --config /etc/inet-palantir/config.yaml --secrets /etc/inet-palantir/secrets.yaml)
c1=$("${collect[@]}" 2>/dev/null) && c2=$("${collect[@]}" 2>/dev/null)
if [ -n "$c1" ] && [ "$c1" = "$c2" ]; then
  ok "collect: $(echo "$c1" | head -1)"
else
  falha "collect falhou ou mudou entre duas execuções: $(echo "$c1" | head -3)"
fi
echo "$c1" | grep -q "^Falhas: 0" && ok "collect sem falhas por device" || falha "collect: $(echo "$c1" | grep -A3 '^Falhas')"

# Falha na leitura vira contagem vazia e aparece como FALHA, em vez de
# encerrar o roteiro em silêncio (set -e).
nb_devices() { { "${collect[@]}" --source netbox 2>/dev/null || true; } | sed -n 's/^NetBox: \([0-9]*\) devices.*/\1/p'; }
antes=$(nb_devices)
[ "${antes:-0}" -ge 4 ] && ok "collect netbox: $antes devices" || falha "collect netbox: '$antes' devices"

# Importação (ADR 0006). Só no NetBox local; o perfil de laboratório lê as
# fontes reais, mas grava apenas aqui.
imp=("${compose[@]}" exec -T palantir palantir import --config /etc/inet-palantir/config.yaml --secrets /etc/inet-palantir/secrets.yaml)
dry=$("${imp[@]}" 2>/dev/null) && echo "$dry" | grep -q "Dry-run: nada foi gravado" \
  && ok "import dry-run" || falha "import dry-run: $(echo "$dry" | tail -5)"
[ "$(nb_devices)" = "$antes" ] && ok "dry-run não gravou (R2)" || falha "dry-run mudou o NetBox"

ap=$("${imp[@]}" --apply 2>/dev/null) && echo "$ap" | grep -q "Não gravadas: 0" \
  && ok "import --apply: $(echo "$ap" | grep -c . ) linhas de resumo" || falha "import --apply: $(echo "$ap" | grep -A5 'Gravadas' | head -12)"
depois=$(nb_devices)
[ "${depois:-0}" -ge "$antes" ] && ok "nada apagado (R4): $antes -> $depois devices" || falha "devices caíram: $antes -> $depois"

again=$("${imp[@]}" --apply 2>/dev/null) && echo "$again" | grep -q "nada a mudar" \
  && ok "reimportar não muda nada (R3)" || falha "reimportar mudou: $(echo "$again" | sed -n '3,15p')"

if (( falhas > 0 )); then
  echo "$falhas verificação(ões) falharam"
  exit 1
fi
echo "ambiente local ok"
