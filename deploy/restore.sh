#!/usr/bin/env bash
# Restore a backup made by backup.sh into an empty database and an empty
# storage directory, then grant the runtime role again.
#
#   DATABASE_URL=<owner URL of an empty database> STORAGE_DIR=/var/lib/tsuzuri \
#   TSUZURI_RUNTIME_PASSWORD=... deploy/restore.sh /backups/2026-11-30
#
# Start the API with the same TSUZURI_SECRET_KEY as the backed-up instance.
# A newer binary runs `tsuzuri migrate up` after the restore.
set -euo pipefail
in=${1:?usage: restore.sh BACKUP_DIR}
: "${DATABASE_URL:?DATABASE_URL (the owner credential of an empty database) is required}"
: "${STORAGE_DIR:?STORAGE_DIR is required}"
: "${TSUZURI_RUNTIME_PASSWORD:?TSUZURI_RUNTIME_PASSWORD is required}"
here=$(cd "$(dirname "$0")" && pwd)
check() { if command -v sha256sum >/dev/null; then sha256sum -c --quiet "$@"; else shasum -a 256 -c --quiet "$@"; fi; }

(cd "$in" && check SHA256SUMS)
tables=$(psql "$DATABASE_URL" -XAtc "SELECT count(*) FROM pg_catalog.pg_tables WHERE schemaname = 'public'")
if [ "$tables" != 0 ]; then echo "restore.sh: the target database is not empty" >&2; exit 1; fi
if [ -e "$STORAGE_DIR/private" ]; then echo "restore.sh: $STORAGE_DIR/private already exists" >&2; exit 1; fi

pg_restore --no-owner --no-privileges --exit-on-error --single-transaction --dbname="$DATABASE_URL" "$in/database.dump"
mkdir -p "$STORAGE_DIR"
tar -C "$STORAGE_DIR" -xzf "$in/storage.tar.gz"
psql "$DATABASE_URL" -Xq -v ON_ERROR_STOP=1 -f "$here/runtime-role.sql"
echo "restored $(sed -n 1p "$in/MANIFEST") into the target database and $STORAGE_DIR"
