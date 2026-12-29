#!/bin/sh
# Makes .env and secrets/ once, then starts the stack. Safe to run again.
set -eu
cd "$(dirname "$0")"
umask 077
mkdir -p secrets
[ -f .env ] || cat > .env <<ENV
DB_PASSWORD=$(openssl rand -hex 24)
SITE_URL=
OLLAMA_TAG=0.40.26
MODEL=qwen3.5:2b
ENV
docker compose up -d --build
