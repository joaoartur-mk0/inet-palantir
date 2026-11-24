#!/usr/bin/env bash
# Cria no NetBox local o webhook e a event rule do Palantir (o passo manual
# do LXC), com o netbox_webhook_secret do secrets.yaml local, passado ao
# contêiner pelo ambiente (nunca pela linha de comando nem impresso, R10).
set -euo pipefail
cd "$(dirname "$0")"
compose=(docker compose -f docker-compose.yml)
nbshell=(/opt/netbox/venv/bin/python /opt/netbox/netbox/manage.py nbshell)

NETBOX_WEBHOOK_SECRET=$(sed -n 's/^netbox_webhook_secret:[[:space:]]*"\{0,1\}\([^"#]*\)"\{0,1\}.*/\1/p' .local/secrets.yaml | head -1 | tr -d '[:space:]')
if [ -z "$NETBOX_WEBHOOK_SECRET" ]; then
  echo "netbox_webhook_secret vazio em .local/secrets.yaml"
  exit 1
fi
export NETBOX_WEBHOOK_SECRET
"${compose[@]}" exec -T -e NETBOX_WEBHOOK_SECRET netbox "${nbshell[@]}" -c "$(cat seed/webhook.py)"
