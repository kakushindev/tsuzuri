#!/usr/bin/env bash
# Build the Harbor Commons reference schema on a fresh reference CMS from
# design/main.go and export it to fixture/schema.snapshot.json. Run from the
# repository root. Only needed when the schema itself changes.
set -euo pipefail
cd "$(dirname "$0")"
docker compose down -v --remove-orphans >/dev/null 2>&1 || true
docker compose up -d >/dev/null 2>&1
for _ in $(seq 1 90); do curl -fsS http://127.0.0.1:18055/server/health >/dev/null 2>&1 && break; sleep 2; done
(cd ../.. && go run ./test/parity/design)
docker compose exec -T reference npx directus schema snapshot --yes --format json /tmp/schema.snapshot.json >/dev/null
docker compose cp reference:/tmp/schema.snapshot.json fixture/schema.snapshot.json >/dev/null
docker compose down -v >/dev/null 2>&1
echo "wrote fixture/schema.snapshot.json"
