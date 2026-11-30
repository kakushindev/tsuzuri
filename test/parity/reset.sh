#!/usr/bin/env bash
# Recreate the reference CMS instance from scratch: schema snapshot,
# deterministic seed. Run from the repository root.
set -euo pipefail
cd "$(dirname "$0")"
docker compose down -v --remove-orphans >/dev/null 2>&1 || true
docker compose up -d >/dev/null 2>&1
for _ in $(seq 1 90); do curl -fsS http://127.0.0.1:18055/server/health >/dev/null 2>&1 && break; sleep 2; done
docker compose exec -T reference npx directus schema apply --yes /fixture/schema.snapshot.json >/dev/null 2>&1
cd ../..
go run ./test/parity/seed >/dev/null
echo "reference instance ready on http://127.0.0.1:18055"
