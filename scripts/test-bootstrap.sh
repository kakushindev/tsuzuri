#!/usr/bin/env bash
# Run as a non-root user. All database, file and process state is disposable.
set -euo pipefail
cd "$(dirname "$0")/.."
export PATH="$(pg_config --bindir):$PATH"
# libvips (cgo): Homebrew keeps libarchive, a vips dependency, out of pkg-config's path.
if command -v brew >/dev/null 2>&1 && brew --prefix libarchive >/dev/null 2>&1; then
  export PKG_CONFIG_PATH="$(brew --prefix libarchive)/lib/pkgconfig${PKG_CONFIG_PATH:+:$PKG_CONFIG_PATH}"
fi
tmp=$(mktemp -d)
api= worker=
cleanup() {
  status=$?
  if (( status != 0 )); then for f in "$tmp"/{api,worker}.log; do [[ ! -f $f ]] || tail -40 "$f" >&2; done; fi
  for p in "$api" "$worker"; do if [[ -n $p ]]; then kill "$p" 2>/dev/null || true; wait "$p" 2>/dev/null || true; fi; done
  pg_ctl -D "$tmp/pg" -m immediate -w stop >/dev/null 2>&1 || true
  rm -rf "$tmp"
}
trap cleanup EXIT
initdb -A trust --no-locale -U tsuzuri -D "$tmp/pg" >/dev/null
pg_ctl -D "$tmp/pg" -o "-k $tmp -c listen_addresses=''" -l "$tmp/postgres.log" -w start >/dev/null
export DATABASE_URL="postgresql:///postgres?user=tsuzuri&host=$tmp"
export STORAGE_DIR="$tmp/assets" STUDIO_DIR="$PWD/studio/dist"
export HTTP_ADDR="127.0.0.1:${TSUZURI_TEST_PORT:-18082}"
export BASE_URL="http://$HTTP_ADDR"
unset OTEL_EXPORTER_OTLP_ENDPOINT
mkdir -p "$STORAGE_DIR"
go build -o "$tmp/tsuzuri" ./cmd/tsuzuri
bin="$tmp/tsuzuri"
"$bin" migrate up
"$bin" migrate up
migrations=$("$bin" migrate status | tee /dev/stderr | grep -c applied)
for ((i=0;i<migrations;i++)); do "$bin" migrate down; done
[[ $(psql "$DATABASE_URL" -Atc "SELECT to_regnamespace('cms') IS NULL") == t ]]
"$bin" migrate up
[[ $(psql "$DATABASE_URL" -Atc "SELECT to_regnamespace('reference') IS NULL") == t ]]
psql "$DATABASE_URL" -Xq -v ON_ERROR_STOP=1 -f db/fixtures/editorial.sql
psql "$DATABASE_URL" -Xq -v ON_ERROR_STOP=1 -f db/fixtures/articles-bulk.sql
[[ $(psql "$DATABASE_URL" -Atc 'SELECT count(*) FROM reference.publications p JOIN reference.articles a ON a.id=p.article_id WHERE NOT a.restricted') == 1 ]]
export TSUZURI_RUNTIME_PASSWORD=isolated-test-password
grant_runtime() { psql "$DATABASE_URL" -Xq -v ON_ERROR_STOP=1 -f deploy/runtime-role.sql; }
grant_runtime
runtime_url="postgresql:///postgres?user=tsuzuri_runtime&host=$tmp"
DATABASE_URL="$runtime_url" "$bin" api-v1 >"$tmp/api.log" 2>&1 & api=$!
DATABASE_URL="$runtime_url" "$bin" worker >"$tmp/worker.log" 2>&1 & worker=$!
for ((i=0;i<100;i++)); do
  kill -0 "$api" "$worker"
  if curl -fsS "$BASE_URL/readyz" >/dev/null 2>&1; then break; fi
  sleep 0.1
done
curl -fsS "$BASE_URL/readyz" >/dev/null
python3 scripts/test-enrollment.py "$bin" "$runtime_url"
export E2E_EDITOR_EMAIL=editor@example.test E2E_EDITOR_PASSWORD=editor-password-0001
export E2E_PUBLISHER_EMAIL=publisher@example.test E2E_PUBLISHER_PASSWORD=publisher-password-01 TMPDIR_IDENTITY="$tmp"
python3 scripts/test-identity.py "$bin" "$runtime_url" "$tmp/api.log"
python3 scripts/test-content.py "$bin" "$runtime_url"
python3 scripts/test-editorial.py "$bin" "$runtime_url"
kill -TERM "$worker"; wait "$worker"; worker=
"$bin" migrate down
[[ $(curl -sS -o /dev/null -w '%{http_code}' "$BASE_URL/readyz") == 503 ]]
"$bin" migrate up
grant_runtime
curl -fsS "$BASE_URL/readyz" >/dev/null
kill -TERM "$api"; wait "$api"; api=
echo 'PASS: Goose lifecycle, least-privilege runtime, enrollment, policy, identity, content reads, editorial workflow and graceful shutdown (v1 API; studio journeys run in test/e2e)'
