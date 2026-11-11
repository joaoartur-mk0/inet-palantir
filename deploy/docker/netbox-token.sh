#!/usr/bin/env bash
# Garante um token v2 válido do usuário palantir no NetBox local e grava em
# deploy/docker/.local/secrets.yaml (netbox_token). Idempotente: se o token
# atual já autentica, não faz nada. O valor nunca é impresso (R10).
set -euo pipefail
cd "$(dirname "$0")"
secrets=.local/secrets.yaml
compose=(docker compose -f docker-compose.yml)

atual=$(sed -n 's/^netbox_token: *"\{0,1\}\([^"]*\)"\{0,1\} *$/\1/p' "$secrets")
if [[ "$atual" == nbt_* ]]; then
  # Cabeçalho por descritor de arquivo (printf é builtin): o token não
  # aparece na linha de comando do curl, visível no ps.
  code=$(curl -s -o /dev/null -w '%{http_code}' -H @<(printf 'Authorization: Bearer %s\n' "$atual") \
    -H 'Accept: application/json' http://127.0.0.1:8000/api/status/)
  if [ "$code" = 200 ]; then
    echo "token do NetBox local já é válido"
    exit 0
  fi
fi

saida=$("${compose[@]}" exec -T netbox /opt/netbox/venv/bin/python /opt/netbox/netbox/manage.py \
  nbshell -c "$(cat seed/token.py)" 2>&1) || { echo "falha ao criar o token (rode make docker-seed antes)"; exit 1; }
novo=$(sed -n 's/^PALANTIR-TOKEN=//p' <<<"$saida")
if [[ "$novo" != nbt_* ]]; then
  echo "o NetBox não devolveu um token v2"
  exit 1
fi

tmp=$(mktemp "$secrets.XXXXXX")
chmod 600 "$tmp"
# Valor pelo ambiente, não pela linha de comando do awk; acrescenta a chave
# se o arquivo ainda não tiver.
NOVO="$novo" awk '/^netbox_token:/ { print "netbox_token: \"" ENVIRON["NOVO"] "\""; done = 1; next }
  { print } END { if (!done) print "netbox_token: \"" ENVIRON["NOVO"] "\"" }' "$secrets" > "$tmp"
grep -q '^netbox_token: "nbt_' "$tmp" || { rm -f "$tmp"; echo "não foi possível gravar o token em $secrets"; exit 1; }
mv "$tmp" "$secrets"
echo "token v2 do usuário palantir gravado em $secrets"
"${compose[@]}" restart palantir >/dev/null
echo "palantir reiniciado com o token novo"
