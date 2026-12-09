#!/usr/bin/env bash
# Runs the bot on the host with `go run`, reading settings from .env.
# Postgres must be running: docker compose up -d postgres
set -euo pipefail
cd "$(dirname "$0")/.."

if [ ! -f .env ]; then
  echo ".env not found" >&2
  exit 1
fi

# Export KEY=VALUE lines from .env. Values may contain spaces; surrounding quotes are removed.
while IFS= read -r line || [ -n "$line" ]; do
  case "$line" in
    '' | '#'*) continue ;;
  esac
  key="${line%%=*}"
  value="${line#*=}"
  value="${value%\"}"
  value="${value#\"}"
  export "$key=$value"
done < .env

# On the host the database is on 127.0.0.1 (inside Docker it is the "postgres" service).
export DATABASE_DSN="host=127.0.0.1 user=secondbrain password=secondbrain dbname=secondbrain port=5432 sslmode=disable TimeZone=Asia/Tashkent"

exec go run ./cmd/bot
