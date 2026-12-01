# Operating Tsuzuri

This guide is for whoever runs a Tsuzuri instance: deploying it, signing people in, storing files, backing up, and upgrading. Settings that only change behavior (cache, email, flows, MCP, AI) are listed in the [README](README.md#run-the-current-build-locally).

## Processes and the database

Tsuzuri is one binary with one long-running process, `tsuzuri api`. It serves the REST, GraphQL, WebSocket and MCP APIs, the studio, assets, and runs queued and scheduled flows. Several instances can share a database: flow jobs are claimed with `SKIP LOCKED`, so each runs once.

It uses two PostgreSQL credentials:

- **Owner:** owns the tables and runs migrations, schema changes and the operator commands (`tsuzuri migrate`, `tsuzuri schema`, `tsuzuri auth`). Keep it out of the API's environment in production.
- **Runtime (`tsuzuri_runtime`):** what the API connects with. `deploy/runtime-role.sql` creates it with `TSUZURI_RUNTIME_PASSWORD`. It can read and write data, but not change the schema or the schema metadata.

Probes: `/healthz` answers while the process is up. `/readyz` answers 200 only when the database is on the newest migration, the runtime grants are in place, the storage directory is writable and the studio build is present.

`DATABASE_MAX_CONNS` sets the API's pool (default 16). About twice the database host's cores is a good start; see [test/perf/RESULTS.md](test/perf/RESULTS.md).

### Schema modes

Who may change the schema follows from the database role, not from a setting:

- **Managed:** the API connects as a role with `CREATE` on `public` (the owner, typically in development). Admins create and change collections, fields and relations in the studio.
- **Locked:** the API connects as `tsuzuri_runtime`. Schema edits in the studio and API are refused. Changes go through snapshots, applied with the owner credential:

```sh
tsuzuri schema snapshot > schema.json          # from the instance that has the change
tsuzuri schema diff schema.json                # what would change here
tsuzuri schema apply schema.json [--dry-run]   # destructive steps also need --force
```

Every foreign key Tsuzuri creates gets an index (`<table>_<column>_fk_index`); snapshots don't list these. Index other fields you sort or filter by often (`is_indexed` in the data model). Tables adopted with `tsuzuri schema configure TABLE…` are never changed: add indexes to them yourself.

## Secrets

`TSUZURI_SECRET_KEY` (32 bytes, or base64 of 32 bytes) seals 2FA secrets, SSO client secrets and AI provider keys, and derives the key that signs pagination cursors. The API doesn't start without it. Keep it in a secret store and back it up separately from the database: a restored database is unreadable in those places without the same key. There is no key rotation yet.

## Signing in

Local email and password sign-in is on by default. Create the first administrator once, before anyone can sign in (the password is read from standard input):

```sh
printf '%s\n' "$PASSWORD" | tsuzuri auth bootstrap admin@example.com
```

### SSO (OpenID Connect)

Providers are managed with the operator CLI. Describe one in a JSON file, without the client secret:

```json
{
  "key": "harbor",
  "label": "Harbor ID",
  "enabled": true,
  "issuer_url": "https://id.example.com/application/o/tsuzuri/",
  "client_id": "tsuzuri",
  "scopes": ["openid", "profile", "email", "groups"],
  "identifier_key": "sub",
  "allow_public_registration": false,
  "default_role": null,
  "role_mapping": {"cms-editors": "<role id>"},
  "require_verified_email": true
}
```

```sh
printf '%s\n' "$CLIENT_SECRET" | tsuzuri auth provider set harbor.json   # an empty line keeps the stored secret
tsuzuri auth provider list
tsuzuri auth provider disable harbor
tsuzuri auth provider remove harbor
```

- Register `PUBLIC_ORIGIN/api/v1/auth/login/<key>/callback` as the redirect URI at the identity provider. `PUBLIC_ORIGIN` must be the browser-visible origin.
- Discovery, PKCE, state and nonce are always used. `require_verified_email` refuses unverified `email` claims.
- With `allow_public_registration`, unknown users are created on first sign-in with `default_role`. Values in the `groups` or `roles` claim that appear in `role_mapping` choose the role instead (map claim values to role IDs).
- `tsuzuri auth disable-local` turns email and password sign-in off once a provider is enabled.

Tsuzuri refuses any change that would leave no way to sign in: disabling local sign-in without an enabled provider, or disabling or removing the last provider while local sign-in is off.

### Break-glass

These work with the API stopped, using the owner credential:

```sh
tsuzuri auth enable-local                                   # turn email and password sign-in back on
printf '%s\n' "$PASSWORD" | tsuzuri auth set-password EMAIL
tsuzuri auth unlock EMAIL                                   # after too many failed sign-ins
```

## File storage

Uploads go to `STORAGE_DIR/private` on local disk, or to S3-compatible storage with `STORAGE_S3_BUCKET`, `STORAGE_S3_ENDPOINT`, `STORAGE_S3_REGION`, `STORAGE_S3_ACCESS_KEY`, `STORAGE_S3_SECRET_KEY` and optionally `STORAGE_S3_PREFIX`. `STORAGE_DEFAULT=s3` sends new uploads to S3; files already on disk stay readable. `FILES_MAX_UPLOAD_MB` (default 100) bounds each upload. Originals are always served by Tsuzuri (never a redirect to the bucket), with permission checks; transformed images are cached under `STORAGE_DIR/private/cache` and can be deleted at any time.

`STORAGE_DIR` must be outside `STUDIO_DIR`, and `private` must be a real directory, not a link.

Image transforms run in libvips, whose memory isn't bounded by Go's `GOMEMLIMIT`. Each process runs at most `GOMAXPROCS` transforms at once, which follows the container's CPU limit; `ASSETS_TRANSFORM_CONCURRENCY` sets another bound. Large originals (several thousand pixels, AVIF output) can take a few hundred MB per transform, so leave the container memory for that on top of the API's own. To serve public images from a CDN, give the Public policy read access to their folder, set `CACHE_CONTROL_RULES='{"/assets":"public, max-age=2592000"}'` (it applies to anonymous 200 responses only), and make `/assets/` cacheable at the CDN.

## Backup and restore

`deploy/backup.sh` writes a backup directory: the database (`pg_dump` custom format), local storage (without the transform cache and unfinished uploads), checksums and the migration version.

```sh
DATABASE_URL=<owner URL> STORAGE_DIR=/var/lib/tsuzuri deploy/backup.sh /backups/2026-11-30
```

It doesn't include `TSUZURI_SECRET_KEY` or S3-compatible storage; back those up with your secret store and the bucket's own tooling.

To restore, create an empty database (same collation as before; see the README), then:

```sh
DATABASE_URL=<owner URL of the empty database> STORAGE_DIR=/var/lib/tsuzuri \
TSUZURI_RUNTIME_PASSWORD=... deploy/restore.sh /backups/2026-11-30
```

The script verifies the checksums, refuses a non-empty database or storage directory, restores, and grants the runtime role again. Start the API with the same `TSUZURI_SECRET_KEY`. Sessions and personal access tokens issued before the backup keep working. `TestRecovery` (`go test -tags e2e ./test/e2e -run TestRecovery`) runs this drill end to end: back up, wipe, restore, then check revisions, permissions and file bytes.

## Upgrading

1. Back up.
2. Run the new binary's migrations with the owner credential: `tsuzuri migrate up` (`tsuzuri migrate status` lists them). `tsuzuri migrate down` rolls back the newest migration; while `001_initial.sql` is the only one, that drops every table, so restore a backup instead.
3. Replace the API processes. An instance reports not ready until the database is on the migrations it was built with, so an old database never gets served by a newer binary by mistake.

Migrations start from `001_initial.sql`; databases created by builds before 30 November 2026 used an earlier migration history and must be recreated.

## Observability

Set `OTEL_EXPORTER_OTLP_ENDPOINT` to send traces and metrics over OTLP/HTTP. `deploy/` has a Collector, Prometheus, Tempo and Grafana setup (`docker compose --profile observability up -d`). Logs are JSON on standard output with route templates, status and duration. They never contain credentials, tokens, query values or item content.
