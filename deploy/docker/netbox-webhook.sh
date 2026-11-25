#!/usr/bin/env bash
# Cria no NetBox local o webhook e a event rule do Palantir (o passo manual
# do LXC), com o netbox_webhook_secret do secrets.yaml local, passado ao
# contêiner pelo ambiente (nunca pela linha de comando nem impresso, R10).
set -euo pipefail
cd "$(dirname "$0")"
compose=(docker compose -f docker-compose.yml)
nbshell=(/opt/netbox/venv/bin/python /opt/netbox/netbox/manage.py nbshell)

# Valor cru da linha, sem as aspas das pontas: só um valor simples é aceito,
# senão o NetBox receberia um segredo diferente do que o Palantir usa.
raw=$(sed -n 's/^netbox_webhook_secret:[[:space:]]*//p' .local/secrets.yaml | head -1 | sed 's/[[:space:]]*$//')
raw=${raw#\"}
raw=${raw%\"}
if [ -z "$raw" ]; then
  echo "netbox_webhook_secret vazio em .local/secrets.yaml"
  exit 1
fi
if ! [[ "$raw" =~ ^[A-Za-z0-9._~+/=-]+$ ]]; then
  echo "netbox_webhook_secret local com caracteres que este script não lê (use letras, números e ._~+/=-, sem comentário na linha)"
  exit 1
fi
NETBOX_WEBHOOK_SECRET=$raw
export NETBOX_WEBHOOK_SECRET
"${compose[@]}" exec -T -e NETBOX_WEBHOOK_SECRET netbox "${nbshell[@]}" -c "$(cat seed/webhook.py)"
