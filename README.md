# Tsuzuri by KakushinDev

Tsuzuri is a self-hosted data platform for PostgreSQL. Point it at a database and, without writing code, you get:

- a **data studio** where admins create collections, fields and relations in the browser (each collection is a real table in `public`), shape the editing form with interfaces, dividers, groups, conditions and validation, and manage roles, access policies, users and sign-in providers;
- a **content API** (REST, GraphQL, WebSockets and an MCP server for AI tools) that follows the Directus 11 query language and enforces the same permissions on every path;
- **files and assets** with folders, transforms and S3-compatible storage, plus revisions, comments, shares, translations, flows and insights.

Directus is the product reference: Tsuzuri aims to match its capabilities and API so Directus projects (starting with Harbor Commons Console) can move over, while keeping its own response envelope, brand and personal access tokens.

## Status

**In development.** The documents below describe v2, the target. **The code in this repository still implements the v1 slice** (operator-enrolled tables, fixed roles, read API, drafts), which v2 replaces step by step. Nothing in v2 is built yet.

| Document | Contents |
|---|---|
| [PRD.md](PRD.md) | v2 product requirements, the Harbor Commons reference audit, release gates, decisions, and the Directus type system and option reference (Appendices A and B) |
| [IMPLEMENTATION.md](IMPLEMENTATION.md) | v2 build order: what carries forward from v1, 16 steps with exit gates, test plan |
| [BRAND.md](BRAND.md) | Brand, themeable palette, contrast guard, studio layout and components, design tokens |

Key v2 decisions, summarized from the PRD:

- **Database:** PostgreSQL only. System tables live in `public` with a reserved `tsuzuri_` prefix; every collection is a real `public.<key>` table, and folders and presentation fields (dividers, groups) are metadata only.
- **API:** Directus endpoint paths, query language (`fields`, `filter`, `deep`, `aggregate`…), auth endpoints, GraphQL and realtime protocol, under `/api/v1` with the Tsuzuri `{meta, data, error}` envelope. The Directus SDK works for successful calls; a small `tsuzuriFetch` adapter maps errors.
- **Sign-in:** local email/password and any number of OIDC providers, each enabled or disabled independently, with a break-glass CLI.
- **Tokens:** GitHub-style personal access tokens with expiry and scopes (API, GraphQL, realtime, MCP), replacing Directus's single static token.
- **Stack:** Go (`net/http`, `pgx`, fx, zap, OpenTelemetry) with Fuego for typed system routes and a runtime OpenAPI generator for collections; studio in Solid 2 + TypeScript + Vite with Kobalte 2 primitives styled with Tailwind and the BRAND.md tokens.
- **Tests:** Go unit, integration and black-box suites; TypeScript only for Playwright and the Directus SDK checks.

## Run the current build locally

These instructions run the **v1** code that's in the repository today. With Docker and Compose v2, from this directory:

```sh
export TSUZURI_DB_PASSWORD="$(openssl rand -hex 24)"      # save and reuse for this volume
export TSUZURI_RUNTIME_PASSWORD="$(openssl rand -hex 24)" # separate from the database owner password
export GRAFANA_ADMIN_PASSWORD="$(openssl rand -hex 24)"   # optional local observability profile
docker compose up --build -d
```

Open `http://localhost:8080/`. `/readyz` checks the database, migrations, runtime grants and storage. PostgreSQL and files use named volumes. The API and worker run as a separate, restricted `tsuzuri_runtime` login; only the migration and operator steps use the owner credential. This is a workstation deployment, not a production security profile.

The session cookie is `Secure`. Browsers accept it on `http://localhost`; for any other hostname serve the studio over HTTPS and set `PUBLIC_ORIGIN` to the browser-visible origin.

Create the first administrator once (the password is read from standard input):

```sh
printf '%s\n' "$ADMIN_PASSWORD" | docker compose run --rm -T migrate account bootstrap admin@example.com
```

Migrations run once via the `migrate` service (`tsuzuri migrate up`). Check them with `docker compose run --rm migrate migrate status`. To enable local telemetry, set `OTEL_EXPORTER_OTLP_ENDPOINT=http://collector:4318` and run `docker compose --profile observability up -d`; Grafana is on `localhost:3000` with Prometheus and Tempo data sources.

### Current (v1) behavior that v2 changes

| Today (v1) | In v2 |
|---|---|
| Tables are enrolled with `tsuzuri schema apply FILE` from the operator CLI; nothing is created from the studio | Admins create collections and fields in the studio; existing tables can be adopted |
| Fixed roles `anonymous`, `editor`, `publisher`, `admin`, with per-collection policy JSON (`tsuzuri policy apply`) | Admin-defined nested roles and access policies with item, field, validation and preset rules |
| System tables in a separate `cms` schema | System tables in `public` as `tsuzuri_*`; migration `008` adds the v2 metadata tables, and `cms` tables move over as their replacements land |
| `POST /api/v1/session`, read tokens (`tsz_…`, read-only) | Directus-style `/auth/*`, OIDC, TOTP, personal access tokens with scopes and expiry |
| `filter[field][op]=`, `expand=`, `count=true`, keyset `cursor` | Directus JSON `filter`, `fields`/`deep`, `meta=filter_count`; `cursor` stays as an extension |
| Draft/publish workflow under `/api/v1/studio/{collection}/drafts` | Revisions and stale-save `409` for every item; content versions in a later phase |
| Python and Bash smoke scripts in `scripts/` | Go black-box suite in `test/e2e` |

The REST envelope stays as it is: every JSON response has exactly `meta`, `data` and `error`, `meta.requestId` matches `X-Request-ID`, and collection reads include `meta.pagination`.

## Develop and test (current build)

Use Go (version in `go.mod`), Node 24/npm, PostgreSQL server and client binaries including `pg_config`, Python 3, Bash and curl. From the project root:

```sh
(cd studio && npm ci && npm run build && npx --no-install playwright install --with-deps chromium)
go test ./...
go test -tags integration ./...   # v2 packages against a disposable PostgreSQL (needs initdb/pg_ctl)
bash scripts/test-bootstrap.sh
```

On macOS, run the PostgreSQL-based commands with `LC_ALL=C` set (Homebrew PostgreSQL refuses to start without a valid locale); `internal/testpg` sets it for integration tests.

`test-bootstrap.sh` starts a disposable PostgreSQL, migrates as owner, serves the API and worker as the restricted runtime role, and runs the enrollment, identity, content and editorial smoke suites plus the studio's Playwright tests. Run it as a non-root user; `TSUZURI_TEST_PORT` overrides the default port 18082. No shared database or cloud storage needed. Python and these scripts are removed once the Go `test/e2e` suite lands (IMPLEMENTATION.md step 8 onward).
