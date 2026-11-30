#!/usr/bin/env bash
# Export the seeded rows of a running reference instance (after reset.sh)
# into fixture/data.sql and fixture/users.json, so Tsuzuri can load exactly
# the data the goldens were recorded against. Run from the repository root.
set -euo pipefail
cd "$(dirname "$0")"
C=$(docker compose ps -q postgres)
tables=$(python3 -I -c '
import json
d = json.load(open("fixture/schema.snapshot.json"))
print(" ".join("-t public." + c["collection"] for c in d["collections"] if c.get("schema")))')
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
# shellcheck disable=SC2086
docker exec "$C" pg_dump -U reference -d reference --data-only --column-inserts --rows-per-insert=200 --no-owner --no-privileges $tables > "$tmp/rows.sql"
docker exec "$C" psql -U reference -d reference -At -F, -c "SELECT id, email, coalesce(first_name, ''), coalesce(last_name, '') FROM directus_users ORDER BY id" > "$tmp/users.csv"
docker exec "$C" psql -U reference -d reference -At -F, -c "SELECT id, coalesce(folder::text, ''), coalesce(type, ''), filename_download FROM directus_files ORDER BY id" > "$tmp/files.csv"
python3 -I - "$tmp" <<'PY'
import json, sys
tmp = sys.argv[1]
acc = json.load(open("fixture/access.json"))
users = [l.strip().split(",") for l in open(tmp + "/users.csv") if l.strip()]
files = [l.strip().split(",") for l in open(tmp + "/files.csv") if l.strip()]
folders, done = [], set()
while len(folders) < len(acc["folders"]):
    for f in acc["folders"]:
        if f["id"] not in done and (f["parent"] is None or f["parent"] in done):
            folders.append(f); done.add(f["id"])
q = lambda s: "'" + s.replace("'", "''") + "'"
out = ["-- Seeded rows of the parity reference dataset, exported from the reference CMS",
       "-- by export-data.sh (synthetic data only). Load after applying schema.snapshot.json.",
       "BEGIN;",
       "INSERT INTO public.tsuzuri_users (id, email, first_name, last_name, status) VALUES " + ", ".join(
           "(%s, %s, %s, %s, 'active')" % (q(u), q(e), q(fn), q(ln)) for u, e, fn, ln in users) + ";",
       "INSERT INTO public.tsuzuri_folders (id, name, parent) VALUES " + ", ".join(
           "(%s, %s, %s)" % (q(f["id"]), q(f["name"]), q(f["parent"]) if f["parent"] else "NULL") for f in folders) + ";",
       "INSERT INTO public.tsuzuri_files (id, folder, type, filename_download) VALUES " + ", ".join(
           "(%s, %s, %s, %s)" % (q(i), q(fo) if fo else "NULL", q(t) if t else "NULL", q(fd)) for i, fo, t, fd in files) + ";"]
for line in open(tmp + "/rows.sql"):
    line = line.rstrip("\n")
    if not line or line.startswith(("--", "SET ", "\\", "SELECT pg_catalog.set_config")):
        continue
    out.append(line)
out.append("COMMIT;")
open("fixture/data.sql", "w").write("\n".join(out) + "\n")
json.dump({email: uid for uid, email, _, _ in users}, open("fixture/users.json", "w"), indent=2)
print("wrote fixture/data.sql (%d users, %d files)" % (len(users), len(files)))
PY
