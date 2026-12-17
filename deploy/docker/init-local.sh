#!/usr/bin/env bash
# Gera, uma única vez, as credenciais do ambiente Docker local em
# deploy/docker/.local/ (fora do Git). Valores aleatórios, só para a máquina
# do desenvolvedor; nada disso vale fora do ambiente local (R10).
set -euo pipefail

dir="$(cd "$(dirname "$0")" && pwd)/.local"
mkdir -p "$dir"
chmod 700 "$dir"

rand() { head -c 48 /dev/urandom | base64 | tr -dc 'A-Za-z0-9' | head -c "${1:-32}"; }

if [ ! -f "$dir/netbox.env" ]; then
  db_pass="$(rand 24)"
  redis_pass="$(rand 24)"
  cache_pass="$(rand 24)"
  umask 077
  cat > "$dir/netbox.env" <<ENV
DB_HOST=netbox-db
DB_NAME=netbox
DB_USER=netbox
DB_PASSWORD=${db_pass}
REDIS_HOST=netbox-redis
REDIS_DATABASE=0
REDIS_PASSWORD=${redis_pass}
REDIS_SSL=false
REDIS_CACHE_HOST=netbox-redis-cache
REDIS_CACHE_DATABASE=1
REDIS_CACHE_PASSWORD=${cache_pass}
REDIS_CACHE_SSL=false
SECRET_KEY=$(rand 60)
API_TOKEN_PEPPER_1=$(rand 50)
SUPERUSER_NAME=admin
SUPERUSER_EMAIL=admin@palantir.local
SUPERUSER_PASSWORD=$(rand 20)
SKIP_SUPERUSER=false
WEBHOOKS_ENABLED=true
GRAPHQL_ENABLED=true
METRICS_ENABLED=false
CORS_ORIGIN_ALLOW_ALL=True
MEDIA_ROOT=/opt/netbox/netbox/media
RELEASE_CHECK_URL=
ENV
  printf 'POSTGRES_DB=netbox\nPOSTGRES_USER=netbox\nPOSTGRES_PASSWORD=%s\n' "$db_pass" > "$dir/netbox-db.env"
  printf 'REDIS_PASSWORD=%s\n' "$redis_pass" > "$dir/netbox-redis.env"
  printf 'REDIS_PASSWORD=%s\n' "$cache_pass" > "$dir/netbox-redis-cache.env"
  echo "credenciais do NetBox local geradas em $dir (usuário admin; senha em netbox.env)"
fi

# Segredos do Palantir: os valores fictícios do exemplo bastam na 0.1.
if [ ! -f "$dir/secrets.yaml" ]; then
  install -m 600 "$(dirname "$0")/../secrets.example.yaml" "$dir/secrets.yaml"
  echo "segredos do Palantir copiados do exemplo para $dir/secrets.yaml"
fi

# Chave mestra das credenciais por device (ADR 0010): obrigatória mesmo com
# config_storage: file. 64 dígitos hexadecimais, permissão 0600.
if [ ! -f "$dir/master.key" ]; then
  ( umask 077; head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n' > "$dir/master.key" )
  echo "chave mestra local gerada em $dir/master.key"
fi
