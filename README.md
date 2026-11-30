# Tsuzuri by KakushinDev

Tsuzuri is a self-hosted data platform for PostgreSQL. Point it at a database and, without writing code, you get:

- a **data studio** where admins create collections, fields and relations in the browser (each collection is a real table in `public`), shape the editing form with interfaces, dividers, groups, conditions and validation, and manage roles, access policies, users and sign-in providers;
- a **content API** (REST, GraphQL, WebSockets and an MCP server for AI tools) that follows the reference CMS's query language (`fields`, `filter`, `deep`, `aggregate`…) and enforces the same permissions on every path;
- **files and assets** with folders, transforms and S3-compatible storage, plus revisions, comments, shares, translations, flows and insights.

An existing open-source headless CMS, called "the reference CMS" in these docs, is the product reference: Tsuzuri aims to match its capabilities and API so existing projects on the reference CMS can move over, while keeping its own response envelope, brand and personal access tokens.

## Status

**In development.** Phases A–C are complete (Steps 1–14 of the plan); step 15 (hardening and release) is in progress. The studio at `/admin` includes the data model studio, the content browser and the item editor. Administrators can define collections, fields and relations in managed mode, and manage policies, users and custom translations. Editors can browse, filter, import and export items, and edit them with relational drawers, translations and stale-save protection. The File Library stores uploads on disk or S3 and serves `/assets` with libvips transforms. Items keep activity and revisions, take comments with mentions and share links, and users get notifications, password reset and invitations by email. Phase C adds automation, realtime and AI: item changes stream over WebSockets, the item editor shows who else is editing, flows automate work from events, webhooks, schedules and buttons, GraphQL serves queries, mutations and subscriptions, an MCP server lets AI assistants work with each user's permissions, and an in-app assistant and machine translation use configured AI providers, always asking before changes. `tsuzuri api` serves the API and the studio. [Implementation progress](IMPLEMENTATION.md#step-14-progress)

| Document | Contents |
|---|---|
| [PRD.md](PRD.md) | Product requirements, the Harbor Commons reference workload, release gates, decisions, and the reference CMS's type system and option reference (Appendices A and B) |
| [IMPLEMENTATION.md](IMPLEMENTATION.md) | Build order: 16 steps with exit gates, progress, test plan |
| [BRAND.md](BRAND.md) | Brand, themeable palette, contrast guard, studio layout and components, design tokens |
| [OPERATIONS.md](OPERATIONS.md) | Running an instance: database roles and schema modes, secrets, SSO providers and break-glass, storage, backup and restore, upgrades |

Key decisions, summarized from the PRD:

- **Database:** PostgreSQL only. System tables live in `public` with a reserved `tsuzuri_` prefix; every collection is a real `public.<key>` table, and folders and presentation fields (dividers, groups) are metadata only.
- **API:** the reference CMS's endpoint paths, query language (`fields`, `filter`, `deep`, `aggregate`…), auth endpoints, GraphQL and realtime protocol, under `/api/v1` with the Tsuzuri `{meta, data, error}` envelope. The reference SDK works for successful calls; a small `tsuzuriFetch` adapter maps errors.
- **Sign-in:** local email/password and any number of OIDC providers, each enabled or disabled independently, with a break-glass CLI.
- **Tokens:** GitHub-style personal access tokens with expiry and scopes (API, GraphQL, realtime, MCP), replacing the reference CMS's single static token.
- **Stack:** Go (`net/http`, `pgx`, fx, zap, OpenTelemetry) with Fuego for typed system routes and a runtime OpenAPI generator for collections; studio in Solid 2 + TypeScript + Vite with Kobalte 2 primitives styled with Tailwind and the BRAND.md tokens.
- **Tests:** Go unit, integration and black-box suites; TypeScript only for Playwright and the reference SDK checks.

## Run the current build locally

With Docker and Compose v2, from this directory:

```sh
export TSUZURI_DB_PASSWORD="$(openssl rand -hex 24)"      # save and reuse for this volume
export TSUZURI_RUNTIME_PASSWORD="$(openssl rand -hex 24)" # separate from the database owner password
export TSUZURI_SECRET_KEY="$(openssl rand -base64 32)"    # encrypts 2FA and SSO secrets; back it up with the database
export GRAFANA_ADMIN_PASSWORD="$(openssl rand -hex 24)"   # optional local observability profile
docker compose up --build -d
```

Open `http://localhost:8080/admin`. `/readyz` checks the database, migrations, runtime grants and storage. PostgreSQL and files use named volumes. The API runs as a separate, restricted `tsuzuri_runtime` login; only the migration and operator steps use the owner credential. This is a workstation deployment, not a production security profile.

The session cookie is `Secure`. Browsers accept it on `http://localhost`; for any other hostname serve the studio over HTTPS and set `PUBLIC_ORIGIN` to the browser-visible origin.

Create the first administrator once (the password is read from standard input), then sign in with `POST /api/v1/auth/login`:

```sh
printf '%s\n' "$ADMIN_PASSWORD" | docker compose run --rm -T migrate auth bootstrap admin@example.com
```

Studio strings are English literals in the code; after adding one, run `npm run i18n` in `studio/` and translate the new entries in `src/locales/id.json` (the build fails while catalogs are stale).

Files: uploads go to local disk under `STORAGE_DIR` unless S3-compatible storage is configured with `STORAGE_S3_BUCKET`, `STORAGE_S3_ENDPOINT`, `STORAGE_S3_REGION`, `STORAGE_S3_ACCESS_KEY`, `STORAGE_S3_SECRET_KEY` and optionally `STORAGE_S3_PREFIX`; `STORAGE_DEFAULT=s3` sends new uploads there. `FILES_MAX_UPLOAD_MB` (default 100) bounds each upload. Asset transforms, presets and the MIME allow-list are project settings.

Email (password reset, invitations, mentions): `EMAIL_TRANSPORT=smtp` with `EMAIL_SMTP_HOST`, `EMAIL_SMTP_PORT` (587 STARTTLS or 465 TLS), `EMAIL_SMTP_USER`, `EMAIL_SMTP_PASSWORD` and `EMAIL_FROM`. The default `log` transport only records subjects. `file` with `EMAIL_FILE_DIR` writes messages to a folder for development. Links in emails use `PUBLIC_ORIGIN`.

GraphQL: `/api/v1/graphql` and `/api/v1/graphql/system`, generated per caller, with the reference CMS's type names; subscriptions use `graphql-transport-ws` on the same paths. Tokens need the `graphql` surface.

Response cache: `CACHE_ENABLED=true` caches reads in memory, or in Redis with `CACHE_STORE=redis` and `REDIS=redis://…`. `CACHE_TTL` defaults to `5m`. Writes purge it unless `CACHE_AUTO_PURGE=false`. `CACHE_STATUS_HEADER` names a HIT/MISS header. `CACHE_CONTROL_RULES` maps path prefixes to `Cache-Control` values for anonymous reads, for example `{"/items/articles": "public, max-age=60"}`. Authenticated responses are always `private, no-store`.

AI: add providers (Anthropic, OpenAI, Google or OpenAI-compatible) under Settings › AI, then switch on the assistant and machine translation and choose which collections may be shared. Keys are encrypted with `TSUZURI_SECRET_KEY`.

MCP: switch it on under Settings › MCP, then add `https://<host>/api/v1/mcp` to an MCP client as a remote server. Clients sign in with OAuth, or use a personal access token that includes MCP. `MCP_RATE_LIMIT` caps tool calls per token per minute (default 120).

Realtime: `/websocket` speaks the reference CMS's realtime protocol. Sockets sign in with the session cookie, `?access_token=` or an `auth` message; `WEBSOCKETS_AUTH=public` also lets anonymous sockets read what the public policy allows.

Flows: `FLOWS_SCRIPT_TIMEOUT` (default `10s`) and `FLOWS_SCRIPT_MAX_MEMORY_MB` (default 32) limit Run Script; `FLOWS_ENV_ALLOW_LIST` names environment variables flows may read as `$env`; `FLOWS_REQUEST_ALLOW_PRIVATE=true` lets Request URL reach private networks. Every API instance runs queued and scheduled flows; each runs once.

Other settings: `DATABASE_MAX_CONNS` (the API's connection pool, default 16; about twice the database host's cores), `CORS_ORIGINS` (comma-separated exact origins allowed to call the API from a browser; bearer tokens only, since session cookies are refused cross-site), `HTTP_ADDR`, `STORAGE_DIR`, `STUDIO_DIR`. Sorting follows the database collation: create the database with a glibc `en_US.UTF-8` or ICU `en-US-u-ka-shifted` collation to order text like the reference CMS (the Compose PostgreSQL image already does).

Migrations run once via the `migrate` service (`tsuzuri migrate up`). Check them with `docker compose run --rm migrate migrate status`. To enable local telemetry, set `OTEL_EXPORTER_OTLP_ENDPOINT=http://collector:4318` and run `docker compose --profile observability up -d`; Grafana is on `localhost:3000` with Prometheus and Tempo data sources.

The REST envelope: every JSON response has exactly `meta`, `data` and `error`, `meta.requestId` matches `X-Request-ID`, and collection reads include `meta.pagination`.

## Develop and test (current build)

Use Go (version in `go.mod`) with cgo, libvips 8.14 or newer and `pkg-config` (image transforms link libvips in every build), Node 24/npm, PostgreSQL server and client binaries including `pg_config`, and Docker (for the MinIO leg of the files tests). On macOS: `brew install vips pkg-config`, and point pkg-config at Homebrew's keg-only libarchive before building:

```sh
export PKG_CONFIG_PATH="$(brew --prefix libarchive)/lib/pkgconfig"
```

From the project root:

```sh
(cd studio && npm ci && npm test && npm run build && npx --no-install playwright install --with-deps chromium)
go test ./...
go test -tags integration ./...   # packages against a disposable PostgreSQL (needs initdb/pg_ctl)
go test -tags e2e ./test/e2e/     # parity and locked-mode checks, then managed-mode studio Playwright journeys
```

On macOS, run the PostgreSQL-based commands with `LC_ALL=C` set (Homebrew PostgreSQL refuses to start without a valid locale); `internal/testpg` sets it for integration tests.

The `test/e2e` suite builds the binary and checks probes, authentication, CSRF, OpenAPI, locked-mode schema editing and all 254 parity requests (43 of them GraphQL) as `tsuzuri_runtime`, plus the reference SDK's GraphQL and realtime check. It also runs the Playwright journeys against the production studio build on a separate managed-mode instance. The three data model journeys run in sequence because they share the schema created by the first journey.
