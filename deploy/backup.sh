#!/usr/bin/env bash
# Back up a Tsuzuri instance: the database (pg_dump custom format) and the
# local file storage, with checksums and the migration version.
#
#   DATABASE_URL=<owner URL> STORAGE_DIR=/var/lib/tsuzuri deploy/backup.sh /backups/2026-11-30
#
# Not included, keep them separately:
# - TSUZURI_SECRET_KEY. Without it, sealed secrets (2FA, SSO client secrets,
#   AI provider keys) can't be read after a restore.
# - S3-compatible storage. Back the bucket up with its own tooling.
# The transform cache and unfinished uploads are skipped; both are rebuilt.
set -euo pipefail
out=${1:?usage: backup.sh OUTPUT_DIR}
: "${DATABASE_URL:?DATABASE_URL (the owner credential) is required}"
: "${STORAGE_DIR:?STORAGE_DIR is required}"
sum() { if command -v sha256sum >/dev/null; then sha256sum "$@"; else shasum -a 256 "$@"; fi; }

mkdir -p "$out"
if [ -n "$(ls -A "$out")" ]; then echo "backup.sh: $out is not empty" >&2; exit 1; fi
pg_dump --format=custom --no-owner --no-privileges --file="$out/database.dump" "$DATABASE_URL"
tar -C "$STORAGE_DIR" --exclude=private/cache --exclude=private/tus -czf "$out/storage.tar.gz" private
version=$(psql "$DATABASE_URL" -XAtc "SELECT max(version_id) FROM public.tsuzuri_goose_version WHERE is_applied")
(
  cd "$out"
  sum database.dump storage.tar.gz > SHA256SUMS
  printf 'migration %s\ncreated %s\n' "$version" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" > MANIFEST
)
echo "backup written to $out (migration $version)"
