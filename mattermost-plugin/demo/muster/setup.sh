#!/bin/sh
# Starts Muster and fills it. Usage: setup.sh <public https address> <muster source folder>. Safe to run again.
set -eu
cd "$(dirname "$0")"
umask 077
[ -f .env ] || cat > .env <<ENV
DB_PASSWORD=$(openssl rand -hex 24)
ENCRYPTION_KEY=$(openssl rand -base64 32)
WEBHOOK_SECRET=$(openssl rand -hex 24)
PUBLIC_URL=$1
MUSTER_SRC=$2
ENV
sed -i "s|^PUBLIC_URL=.*|PUBLIC_URL=$1|" .env
docker compose up -d db files
docker compose run --rm -T muster migrate < /dev/null
[ -f passwords.txt ] || for u in jared alice bob carol; do
  p="Demo-$(openssl rand -hex 8)"; echo "$u $p" >> passwords.txt
  echo "$p" | docker compose run --rm -T muster admin $u $u@example.test
done
docker compose exec -T db psql -qU muster muster -c "UPDATE users SET roles='{}' WHERE username<>'jared'"
docker compose up -d
python3 seed.py
