#!/usr/bin/env bash
# Starts a throwaway forum for the browser tests: a fresh database in a
# temporary folder, plain HTTP on localhost:4100, development mode (which
# creates an administrator and writes its password to .local/dev-admin.txt).
set -euo pipefail
cd "$(dirname "$0")/.."
data="$(mktemp -d)"
export FORUM_DB_PATH="$data/forum.db" FORUM_BACKUP_DIR="$data/backups" FORUM_ADDR=127.0.0.1:4100 \
  FORUM_HTTP=1 FORUM_DEV=1 FORUM_DEV_MAIL=1 FORUM_MAIL_DIR="$data/mail" PUBLIC_BASE_URL=http://localhost:4100 \
  PWNED_PASSWORDS=off CGO_ENABLED=1
rm -f .local/dev-admin.txt
go build -tags sqlite_fts5 -o "$data/forum" ./cmd
exec "$data/forum"
