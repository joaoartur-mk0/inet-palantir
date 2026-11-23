#!/usr/bin/env bash
# Cria o cadastro base do NetBox local com o próprio palantir netbox-init
# (o mesmo comando da produção), usando um token de administrador de uso
# único: criado aqui, passado ao contêiner pelo ambiente (nunca pela linha
# de comando nem impresso, R10) e apagado no fim, mesmo se o comando falhar.
set -euo pipefail
cd "$(dirname "$0")"
compose=(docker compose -f docker-compose.yml)
nbshell=(/opt/netbox/venv/bin/python /opt/netbox/netbox/manage.py nbshell)

revoke() {
  "${compose[@]}" exec -T -e ADMIN_TOKEN_REVOKE=1 netbox "${nbshell[@]}" \
    -c "$(cat seed/admin_token.py)" >/dev/null 2>&1 || true
}
trap revoke EXIT

saida=$("${compose[@]}" exec -T netbox "${nbshell[@]}" -c "$(cat seed/admin_token.py)" 2>&1) ||
  { echo "falha ao criar o token de administrador local"; exit 1; }
PALANTIR_NETBOX_ADMIN_TOKEN=$(sed -n 's/^ADMIN-TOKEN=//p' <<<"$saida")
if [[ "$PALANTIR_NETBOX_ADMIN_TOKEN" != nbt_* ]]; then
  echo "o NetBox não devolveu um token v2 de administrador"
  exit 1
fi
export PALANTIR_NETBOX_ADMIN_TOKEN
# -e sem valor: o docker compose lê a variável do ambiente deste script.
"${compose[@]}" exec -T -e PALANTIR_NETBOX_ADMIN_TOKEN palantir palantir netbox-init --apply
