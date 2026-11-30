# Tsuzuri — implementation and release steps

Companion to the [v2 PRD](PRD.md) and the [brand and design guidelines](BRAND.md). Steps are ordered by dependency. Each exit gate produces evidence (tests, traces, recordings), not just a running demo. This plan implies no results yet. Requirement IDs (AUTH-1, MOD-3, …) refer to the PRD.

## 0. Starting point

v1 was a read slice with part of an editorial workflow: operator-enrolled tables in a separate `cms` schema, four fixed roles, read tokens, keyset reads, saved views and drafts. Steps 1–14 replaced every part of it. On 30 November 2026 the remaining v1 code was removed: the `api-v1` and `worker` process modes, the `account` and `policy` commands, enrollment, the v1 packages, contracts, fixtures and Python smoke scripts. The Goose migrations were reset to one baseline, `001_initial.sql`, so databases created before then must be recreated. The binary now has a single process mode, `tsuzuri api`, which also runs queued and scheduled flows.

## 1. Steps

| Step | Deliverable and implementation work | Exit gate |
|---|---|---|
| **1. Freeze decisions and spikes** | Record D2 (locked mode in production images, managed in dev) and D4 (Redis optional) as settled, or revisit them. **Fuego spike:** one typed system route with `Envelope[T]`, `WithErrorSerializer` + `WithErrorHandler`, error schema replaced via `OptionAddResponse`/`OptionDefaultResponse`, Fuego spec route and local save off, a hidden generic `/items/{collection}` handler, and a per-caller merge into a deep copy of `OpenAPI.Description()`. Pin the Fuego commit. **Image library spike:** compare libvips bindings with pure-Go resizing for AST-4 (formats, memory ceiling, focal-point crop). | The spike's merged spec validates as OpenAPI 3.1 in CI, contains no `HTTPError` reference, and shows readable, stable component names for `Envelope[T]`; if it fails, re-decide Fuego before step 6. An image-library decision is recorded with benchmark numbers. |
| **2. Reference fixture and parity harness** | Build a **synthetic** fixture that reproduces the PRD §2 schema (33 tables, 6 folder groups, translations, M2M junction, O2M inline table, folder-pinned image fields, archive/sort, six policies and permissions) as a schema snapshot of the reference CMS (pinned version in `test/parity/compose.yaml`), plus generated content (no real records or personal data) and a 100k-row load variant. Run the reference CMS and PostgreSQL in CI with that snapshot to record golden responses for a request corpus: typical frontend query shapes, reference SDK calls, GraphQL queries and asset transforms. | A golden corpus of at least 200 requests with responses, versioned in the repo. The harness diffs Tsuzuri's `data` payloads against the reference CMS's field by field and prints a compatibility matrix. |
| **3. Metadata core (MOD-1..3, 5..8, 12, 13)** | Migrations `008+` in `public`: `tsuzuri_collections`, `tsuzuri_fields`, `tsuzuri_relations`, `tsuzuri_migrations`, `tsuzuri_settings`, `tsuzuri_translations`, `tsuzuri_folders`. Turn v1 enrollments into collection and field rows, then drop the enrollment tables. **Each non-folder collection is a real `public.<key>` table and each non-alias field a real column.** The DDL engine issues `CREATE TABLE`, `ALTER TABLE ADD/ALTER/DROP COLUMN`, foreign keys with the chosen `ON DELETE`, junction and `*_translations` tables, and indexes and unique constraints. It refuses keys starting with `tsuzuri_`. Build a DDL engine for create/alter/drop of collection, field and relation that runs metadata and DDL in one transaction, with the managed/locked split (D2). Add the type catalogue with lossless big integer and decimal handling, special fields, junction auto-creation for M2M and translations, `schema snapshot|diff|apply`, and drift detection on boot and on demand. | Create the full reference schema through the API in managed mode; `\dt public.*` then lists all 33 reference tables plus the `tsuzuri_*` tables; snapshot it, apply it to an empty database in locked mode via the CLI, and get an identical snapshot. A destructive diff without `--force` is refused. External `ALTER TABLE` is reported as drift, and queries on the affected field fail closed. |
| **4. Adoption (MOD-4)** | List unmanaged tables, configure them without DDL, and report unsupported column types and keys with the reason. | Pointing at a database with the v1 `reference` fixture tables, an admin adopts them and reads rows. Unsupported columns are listed and not silently coerced. |
| **5. Query engine (API-2, ACL-5 read path, L10N-5)** | `internal/query` (including filter, sort and search through `translations.<field>` and `deep` on translations): `fields` with wildcards and relational paths, JSON `filter` with every PRD operator, `_and`/`_or`, `_some`/`_none`, dynamic variables, `search`, `sort`, `limit`/`offset`/`page`, `cursor` extension, `aggregate`, `groupBy` with date functions, `deep`, `alias`, `meta=filter_count,total_count`. Identifiers come only from metadata; values are always bound. Enforce depth, complexity and time limits. | The parity harness passes every read in the golden corpus, apart from documented matrix differences. Property tests show keyset pages never skip or repeat rows with duplicate and NULL sort values. Query plans are recorded for the 100k fixture's list pages. |
| **6. Access control (ACL-1..5)** | Migrations for `tsuzuri_roles` (nested), `tsuzuri_policies`, `tsuzuri_access`, `tsuzuri_permissions` and `tsuzuri_users` with status. Compile item rules, field allow-lists, validation and presets with dynamic variables into one permission set per request, cached by user and policy version. Enforce it in every path: list, detail, write, aggregate, search, relational expansion, export, assets. Add "reset system permissions" presets for app access minimum and recommended. | Matrix tests reproduce all six reference policies. A forbidden field can't be used through filter, sort, search, aggregate, `deep` or a relational path. Totals count only permitted rows. A policy change takes effect on the next request. The PRD §2 role/policy app-access warning fires for the Newsroom case. |
| **7. Authentication and tokens (AUTH-1..5, 8, TOK-1..5)** | `/auth/login` (json/cookie/session), refresh, logout, password request/reset, invite accept, `/auth/login/{provider}` with an OIDC client (discovery, PKCE, state/nonce, claim→role mapping, auto-registration), `GET /auth`, TOTP enroll/verify/enforce, personal access tokens (`tsuzuri_tokens`: name, hash, prefix, scopes, surfaces, expiry, last used; expiry reminders via the outbox; service accounts), lockout to `suspended`, password policy. Reject a configuration with zero working sign-in methods. Add `tsuzuri account bootstrap|enable-local|unlock` for break-glass. | Runs against an Authentik container in CI: local only, SSO only and both. Lockout, enforced 2FA, provider disable and break-glass all behave per AUTH-3. An expired token returns `401 token_expired`; a read-only or collection-limited token is refused outside its scope; demoting the owner narrows the token on the next request. Secrets never appear in logs, traces or API reads. The v1 identity tests are ported and pass. |
| **8. REST surface and OpenAPI (API-1, 5, 6, 8)** | Fuego server inside fx: typed system routes for collections, fields, relations, users, roles, policies, permissions, presets, settings, server and utils; generic item handlers; the v1 envelope everywhere; error-code mapping table to the reference CMS's codes; rate limits, CORS and body limits. Per-caller `/api/v1/openapi.json` (`private, no-store`). TypeScript client generation. A `tsuzuriFetch` adapter for the reference SDK. | `check-contract.mjs` validates the merged spec (3.1) and every recorded response's envelope. A generated TS client typechecks and calls the running API. The reference SDK passes its corpus with the adapter, and successful reads also pass without it. Revoking a permission removes its paths and schemas on the next spec fetch. |
| **9. Studio shell and theming (BRAND.md, SET-4)** | Token package (`--theme--*` by area), light/dark/minimal/color-match themes, contrast guard (OKLCH shading, preview, warnings), module rail, navigation pane, header bar, context sidebar, responsive breakpoints, notification drawer, login and public pages for local + SSO combinations. Replace `studio.css` ad-hoc variables. | Axe has no violations on the shell in both themes. The contrast guard turns `#E5383B` into passing text and button shades and reports the adjusted pairs. Login renders all three AUTH-3 combinations. Keyboard-only navigation reaches every zone. |
| **10. Data model studio (MOD-11, interfaces and displays)** | Data model list (folders, drag order, collapse), collection settings form, field type picker, field drawer tabs (Schema, Relationship, Field, Interface, Display, Validation, Conditions), advanced mode, the PRD §3.3 interface and display catalogue (P0 items), conditions evaluation shared between the form and the API, and localization L10N-1..4: `tsuzuri_translations`, `$t:` resolution with fallback, the translate-icon key menu, and collection/field name translations. | An admin recreates the reference schema **in the browser only** (release gate 1, recorded). Each P0 interface has a unit test and a visual snapshot in both themes. |
| **11. Content and editor (CNT-1..10, EDT-1..7, 10)** | Collection navigation, Table/Cards/Calendar/Kanban/Map layouts, search and filter builder (incomplete rules stay local), pagination, batch actions, manual sort, presets and bookmarks, archive view, import with mapping preview, async export (five formats, download or File Library) with notification. Item form, save menu, unsaved-changes guard, relational drawers and the selection drawer (PRD EDT-3), translations split view, revisions compare and revert, comments with mentions, shares with the public viewer, and a `409` merge UI. | Release gates 4 and 5 pass, including a keyboard-only and screen-reader recording of gate 4. Two editors saving from one revision get one success and one recoverable conflict with local input kept. Each layout renders the reference data within the studio budget. |
| **12. Files and assets (AST-1..6)** | `tsuzuri_files` and `tsuzuri_folders`, local and S3-compatible adapters (MinIO in CI), streamed and tus uploads, import from URL with SSRF guard, MIME allow-list, metadata extraction, replace-file, image editor save, `/assets` transforms and presets with allow-all/presets/none policy, range and ETag support, folder-scoped permissions. Port the v1 asset invariants: original bytes without redirect and no path or provider URL in item records. | One black-box matrix runs on local disk and MinIO: upload → preview → transform → replace → permission denial → delete. An original GET matches the upload hash without `3xx`. An invalid transform is rejected. Public reads limited to selected folders behave as in the reference. |
| **13. Accountability (SET-9..11, EDT-5..7)** | Activity and revisions written in the item transaction per collection accountability; comments; shares (password, window, max uses); notifications (in-app + email); live system log stream for admins; activity filters and export; retention settings. Hide no-op revisions. | Every write path creates exactly one activity row and the expected revision, or none when accountability is off. A share stops working after its end date and after max uses. The system log stream redacts secrets and content. |
| **14. Phase C — Flows, GraphQL, realtime, cache, MCP and AI (FLW-1..4, API-3, 4, 7, EDT-9, TOK-6, MCP-1..5, AI-1..3, 6)** | Flow canvas and the engine in the worker (triggers and operations per PRD, sandboxed scripts with limits, permission modes, run logs with redaction). GraphQL items/system schema generated per caller. WebSocket subscriptions and CRUD over `LISTEN/NOTIFY`. Optional response cache with auto-purge. Collaborative editing presence and field locks. MCP server on the shared permission engine (tools, schema resource, prompts, OAuth for MCP clients). AI provider settings, the in-app assistant using MCP tools with the user's session, and AI translation as a worker job. | Flows: each trigger and operation has an integration test, a blocking filter hook can reject a write, and a failing operation is visible in run logs and traces. GraphQL and realtime pass their part of the golden corpus with the reference SDK's GraphQL and realtime clients. A permission change stops events to a subscriber on the next message. **MCP parity test:** for every recorded REST read in the golden corpus, the same token through MCP returns the same rows and fields, and a token without the `mcp` scope is refused. AI writes always stop at a confirmation step in tests with a stub provider. |
| **15. Hardening and release** | Accessibility pass (axe with drawers open and errors visible; manual NVDA/Firefox and VoiceOver/Safari runs of gate 4), performance qualification on the 100k fixture (PRD §7 gate 7), backup and restore drill for database + storage + secrets key, upgrade rehearsal from the previous release, operator docs (auth providers, locked mode, storage, backup), published compatibility matrix. | All eight PRD release gates have evidence attached to the release. Restore onto a fresh instance verifies revisions, permissions and asset bytes. No claim beyond the evidence. |
| **16. Phase D (v2.x)** | MOD-14 import from the reference CMS (acceptance: the Harbor Commons schema snapshot and the metadata in the reference CMS's system tables), L10N-6 enable-translations wizard, L10N-7 AI translation glossary and style guide, AI-4 field helpers, AI-5 semantic search with `pgvector` (permission re-check after retrieval), AUTH-6 registration, AUTH-7 LDAP/SAML, EDT-8 content versions, CNT-11 preview and visual editor, INS-1 insights, ACL-6 access inspector, SET-6 AI assistant, SET-7 MCP, SET-8 extensions. | Each lands behind its own gate in the same style, and none is required for v2.0. |

**Earliest useful milestone:** after step 8, the API can serve the reference schema to frontends written for the reference CMS, with OIDC sign-in and its query language. **Earliest dogfood milestone:** after step 11, content managers can work in the studio without SQL.

### Step 1 progress (30 November 2026)

**Fuego spike: passed.** Code in `internal/api` (envelope, error mapping, server wiring, hidden generic items routes, per-caller spec merge) with tests in `internal/api/api_test.go`. Fuego is pinned to commit `084f9dc` (`v0.21.1-0.20261126105511-084f9dcb1454`). Results:

- The merged document is valid OpenAPI 3.1 with zero Redocly errors or warnings (`TSUZURI_SPEC_OUT=$PWD/contracts/generated go test ./internal/api -run 'TestSpec$'`, then `npx redocly lint generated/spike.openapi.json` in `contracts/`). No `HTTPError`, no 3.0 `nullable`, no Fuego spec or Swagger routes.
- Generic component names are readable and stable: `Envelope_api.serverInfo`, `PageEnvelope_api.tokenSummary`, `ErrorEnvelope`. Response types should live in a package with a short, stable name, since that name appears in the API.
- Every response, including Fuego's own validation, malformed-JSON and unknown-field errors, uses the `{meta, data, error}` envelope with `meta.requestId` equal to `X-Request-ID` and `Cache-Control: private, no-store`. Internal errors return `internal_error` without their message.
- Generic `/items/{collection}` routes are hidden from Fuego's document; per-caller collection paths are merged into a fresh copy per request, and a collection path that collides with a system route is refused.

Fuego problems found and worked around (each covered by a test):

1. Its logging middleware overwrites `X-Request-ID` with its own ID. Disabled with `WithLoggingMiddleware{DisableRequest, DisableResponse}`.
2. `WithoutFlowHeaders` doesn't stop the `Server-Timing` header set during body deserialization. Our middleware strips `Server-Timing`, `X-Powered-By` and `Trailer`.
3. Typed errors such as `BadRequestError` unwrap to an `HTTPError` with status 0, which Fuego reports as 500. The status is taken from the outer error.
4. The default 400/500 `HTTPError` responses leave an orphaned `HTTPError` component. Unreferenced components are pruned.
5. Fuego writes its own cheatsheet into `info.description`, puts the Go handler path (`tsuzuri/internal/...func2`) at the top of every operation description and uses `funcN` as summaries. These are scrubbed, and routes must set an explicit summary.

**Image-library spike: done. Decided: libvips everywhere** (no pure-Go fallback; dev, CI and production all link libvips). Details and reproduction in [spikes/imaging/RESULTS.md](spikes/imaging/RESULTS.md). On a 12 MP photo cropped and resized to 800×450, libvips 8.14 with shrink-on-load took 46 ms (JPEG) and 65 ms (WebP) at 123 MiB peak, against 267 ms and 273 ms at 229 MiB for pure Go with WASM codecs. Pure Go also ignores EXIF orientation and ICC profiles. Recommendation: libvips (cgo, `libvips42` in the runtime image) for production transforms in the worker, with header-checked pixel limits; AVIF quality presets still need a visual comparison because libheif and libavif quality scales differ. Consequences for later steps: the `Dockerfile` backend stage builds with `CGO_ENABLED=1` against `libvips-dev` and the runtime stage installs `libvips42`; developers and CI need libvips installed (`brew install vips` on macOS, `libvips-dev` on Debian/Ubuntu) — done in step 12, when transforms land, so v1 builds stay static until then.

**Step 1 is complete.**

### Step 2 progress (30 November 2026)

**Done:** [test/parity](test/parity/README.md) holds the Harbor Commons schema snapshot (built by `design/` on a fresh reference CMS instance) and access fixture, a deterministic seeder, a 211-request corpus (120 cases × identities), goldens recorded from the reference CMS, and a compare runner that writes a compatibility matrix. Two full reset-and-record runs produced identical goldens; the runner's self-check against the reference CMS matches 211/211 and reports a deliberately altered golden as a mismatch.

**Open:** run the `-scale 100` load dataset and record query plans (needed by step 5); wire the reset → compare run into CI once Tsuzuri serves `/items` (step 8). The reference CMS's built-in "app access minimum" rules are not seeded as stored rows; Shop Desk relies on the ones it adds at runtime.

### Step 3 progress (30 November 2026)

**Done:** migration `008` (`tsuzuri_collections`, `tsuzuri_fields`, `tsuzuri_relations`, `tsuzuri_migrations`, plus key-only `tsuzuri_users`, `tsuzuri_files` and `tsuzuri_folders` so relations to users and files get real foreign keys now; steps 7 and 12 add their other columns). Package `internal/schema`: snapshot types compatible with the reference CMS (its system table names map to `tsuzuri_*`), catalog introspection, a planner that orders drops, creates, column changes, foreign keys and metadata and marks destructive steps, and `Apply`, which runs DDL and metadata in one transaction, re-reads the result and rolls back unless it equals the requested snapshot, then writes an audit row. CLI: `tsuzuri schema snapshot`, `schema diff FILE`, `schema apply FILE [--force] [--dry-run]`, `schema unconfigured` (`schema apply` still accepts v1 enrollment files). `internal/testpg` runs a disposable PostgreSQL per test binary with a migrated template database per test (`go test -tags integration`).

**Evidence:** integration tests apply the Harbor Commons snapshot to an empty database as 33 tables, export it back identical, re-apply as a no-op, move it to a second database with the same hash, refuse destructive plans without force, detect columns dropped or retyped outside Tsuzuri, list unconfigured tables, and confirm a role without `CREATE` on `public` is in locked mode and can't apply. The same flow passes through the built CLI.

**Open in step 3:** API-side schema editing (managed mode) lands with the data model studio (step 10); queries failing closed on drift are checked in step 5.

### Step 4 progress (30 November 2026)

**Done:** `schema.Configure` and `tsuzuri schema configure TABLE...` adopt existing `public` tables as collections with metadata only. Field types, interfaces and required flags come from the catalog; foreign keys become relations when their target is a collection, is configured in the same call, or is a `tsuzuri_` system table (otherwise a note says to configure the target too). Columns of unsupported types (`tsvector`, `inet`, `point`, …) become read-only `unknown` fields and are listed; generated columns are read-only. Tables without a single-column `uuid`, integer, `bigint` or `varchar` key are refused with the reason, and the whole call fails rather than half-configuring. A guard rejects any plan with DDL, which caught two bugs: adopting `jsonb` planned a type change to `json`, and identical existing foreign keys were re-created. Column types now keep their existing variant (`jsonb`, unbounded `varchar`, `double precision`, `smallint`, `timetz`). Applying a snapshot over existing tables with matching keys also adopts them instead of failing.

**Evidence:** `TestConfigureExistingTables` adopts three tables from a legacy schema (`bigserial`, `uuid` and `varchar` keys, `numeric(12,2)`, `jsonb`, `tsvector`, `inet`, a generated column, a foreign key), checks the column DDL is byte-for-byte unchanged, the exact numeric row reads back, unsupported fields are read-only, a composite-key and a keyless table are refused, re-applying the exported snapshot plans no DDL, and configuring twice is refused. Reading adopted rows through the API is covered by step 5.

### Step 5 progress (30 November 2026)

**Done:** package `internal/query` compiles reference-CMS queries into one parameterized PostgreSQL statement per request: `fields` (with `*`, nested many-to-one, one-to-many, many-to-many and translations paths, aliases, and `year()`…`second()`/`count()` functions), `filter` (every comparison, string, list, range, null and empty operator; `_and`/`_or`; many-to-one paths; `_some`/`_none` and implicit `_some` on one-to-many; `$NOW` with offsets), `search`, `sort` (including through many-to-one and by functions), `limit`/`offset`/`page`, `meta=total_count,filter_count`, `aggregate` (count, countDistinct, sum, avg, min, max and the distinct variants) with `groupBy` (including date functions), `deep` (`_filter`, `_sort`, `_limit`, `_offset`) and `alias`. Nested relations are shaped in SQL with correlated `json_build_object`/`json_agg` subqueries; values are formatted as the reference CMS formats them (timestamps, big integers and decimals as strings, counts and sums as strings). Identifiers come only from the schema model; every value is bound. Unknown or hidden fields are 403, malformed queries 400, invalid values 400 instead of 500. Opt-in keyset paging (`cursor`) adds the primary key as the final sort key and handles NULLs in both directions.

The parity fixture gained `data.sql` and `users.json` (the exact rows the reference CMS served, exported by `test/parity/export-data.sh` before recording), and the corpus case `photos-list` now sorts by `title,id`, since the reference CMS leaves the order of ties undefined while Tsuzuri always breaks ties by key.

**Evidence:** `TestGoldenAdminReads` replays every admin read in the corpus through the engine against the same rows: 66 match field by field, 0 mismatch; 5 are skipped because they read the files or users tables (steps 7 and 12). `TestKeysetPagination` pages 300 rows full of duplicates and NULLs through 9 sort orders × 3 page sizes × 2 filters and gets exactly the unpaged order every time. `TestQueryErrors` checks the 400/403 mapping.

**Open:** non-admin reads need permissions (step 6); the `-scale 100` dataset and its query plans; statement timeouts and a query complexity budget are set when the engine is wired into the API (step 8); `_intersects` and other geometry operators wait for PostGIS support; many-to-any fields aren't queryable yet.

### Step 6 progress (30 November 2026)

**Done:** migration `009` adds `tsuzuri_roles` (nested via `parent`), `tsuzuri_policies` (admin access, app access, enforce 2FA, IP allow-list), `tsuzuri_access` (policy → role, user, or the public), `tsuzuri_permissions` (item rule, field list, validation, presets per collection and action), and `role` and `status` on `tsuzuri_users`. Package `internal/access` resolves a caller (active user, role chain, policies after IP checks; or the public) and compiles one `Set` per request with `$CURRENT_USER`, `$CURRENT_ROLE`, `$CURRENT_ROLES` and `$CURRENT_POLICIES` substituted. The query engine enforces it everywhere: rows are limited to the OR of read rules (rules may use fields the caller can't read), fields allowed by only some rules show only on rows those rules cover, fields outside every rule are 403 when named and left out of `*`, relations into unreadable collections are dropped from output, filtering through them is 403, nested rows apply the target's rules, and `meta` counts, search, sort, aggregates and groupBy all use the same checks. Hidden items are 404. `Set.PrepareWrite` checks create and update payloads (allowed fields, presets as defaults, validation filters) for the item service, and `access.Warnings` flags roles with content permissions but no app access. The parity fixture loader (`paritykit.LoadAccess`) installs the reference roles, six policies and permission rules.

**Evidence:** `TestGoldenReads` now replays every read for every identity through `access.Public`/`access.ForUser`, `access.Load` and the engine: 173 of 173 compared reads match the reference CMS (admin 66, anon 56, Shop Staff 24, Newsroom 15, Photo Intake API 9, Poll Ballots API 3); 29 are skipped for files, users and tokens (steps 7 and 12). Integration tests cover role inheritance, per-row field visibility across two policies, `$CURRENT_USER` rules, forbidden fields through filter, sort, aggregate, groupBy and nested `_or`, search ignoring hidden fields, 404 for hidden items, IP allow-lists (including an unknown caller address), suspended users, the public without policies, and permission changes taking effect on the next load. `access.Warnings` flags exactly the reference's "Newsroom" role.

**Open:** the "reset system permissions to app access minimum / recommended" presets and permissions on `tsuzuri_*` system collections arrive with the API surface that uses them (steps 7, 8, 12); writes go through `PrepareWrite` once the item service exists (step 8); caching compiled sets per user and policy version is a performance follow-up.

### Step 7 progress (30 November 2026)

**Done:** migration `010` adds user profile and credential columns (email, Argon2id password, provider and external identifier, encrypted TOTP secret, service flag, failed-login counter, preferences), `tsuzuri_sessions` (cookie sessions and rotating refresh tokens), `tsuzuri_access_tokens` (15-minute bearer tokens), `tsuzuri_tokens` (personal access tokens), `tsuzuri_auth_providers`, `tsuzuri_oidc_states` and `tsuzuri_auth_settings`. Package `internal/auth`: login in JSON, cookie and session modes with constant-time handling of unknown emails, lockout to `suspended` after the configured failures, refresh rotation, logout; `Authenticate` resolves `tsa_` access tokens, `tsz_<prefix>_<secret>` personal access tokens and session cookies, never falling back to anonymous on bad credentials; personal access tokens with surfaces (api, graphql, realtime, mcp), read-only and collection limits, expiry policy (maximum lifetime, "no expiry" allowed or not), last used time and IP, revoke, revoke all and regenerate; TOTP enrollment, login with a code, and policies that enforce 2FA; OIDC with discovery, PKCE, one-time state, nonce, audience and expiry checks, verified-email requirement, registration on or off, and claim-to-role mapping; the zero-sign-in guard on both local login and providers; secrets sealed with AES-256-GCM under `TSUZURI_SECRET_KEY`. `access.Restricted` narrows a permission set by token scope (never widening, even for admins). Break-glass CLI: `tsuzuri auth bootstrap|set-password|unlock|enable-local`, which works with the API stopped. v1's `account` and `/api/v1/session` keep working until step 8 replaces the routes.

**Evidence:** `internal/auth` integration tests cover bootstrap once, login and wrong credentials, lockout and unlock, suspended users' tokens failing, refresh rotation and replay, access-token expiry, session cookies and logout, malformed credentials, TOTP (wrong code, required code, encrypted storage, enforcement blocking disable, enrollment required), personal tokens (format, hashed storage, scopes, last use, duplicates, expiry policy, regenerate, expiry, revoke all, tampering), service accounts that can't sign in but can own tokens, the zero-sign-in guard both ways, encrypted provider secrets, break-glass, and OIDC end to end against an in-process provider (PKCE verified by the provider, registration off and on, role mapping, returning users, unverified email, wrong nonce, wrong audience, state replay).

**Open:** the HTTP routes (`/auth/login`, `/auth/refresh`, `/auth/logout`, `GET /auth`, `/auth/login/{provider}`, `/users/me`, `/users/me/tfa/*`, `/users/me/tokens`) land with the REST surface in step 8; password reset and invitations need the mailer (step 13); testing against a real Authentik container is a release-gate check.

### Step 8 progress (30 November 2026)

**Done:** `tsuzuri api` serves the v2 API (`internal/api` on Fuego) with health probes, public assets and the studio shell; v1 moves to `tsuzuri api-v1` until steps 9–11 replace its studio. Routes: `/server/info|health`; `/auth`, `/auth/login` (json, cookie, session), `/auth/refresh`, `/auth/logout`, `/auth/login/{provider}` and its callback; `/users/me` (read through the query engine with the caller's permissions, so API-only callers get just their id as in the reference CMS; profile updates), `/users/me/tfa/*`, `/users/me/tokens`; `/collections`, `/fields`, `/relations` (filtered to what the caller can read); `/schema/snapshot` and `/schema/apply` (admin, managed mode, `409 destructive_change` without `force`); `/items/{collection}` list, read, create (single and batch), update, delete through the new `internal/items` service (permission checks, presets, validation, specials, FK and uniqueness errors mapped to codes, signed cursors bound to collection, query and caller); and the system collections at the reference CMS's paths: `/users`, `/roles`, `/policies`, `/access`, `/permissions`, `/files`, `/folders`. System collections are defined in code (`schema.WithSystem`) with their relations (`user_created`, `role`, `folder`, `uploaded_by`, `role.users`, `policy.permissions`…), never include credential columns, and are refused under `/items`. App-access policies get the reference CMS's minimum reads (own user, own roles and policies). Migration `011` adds the reference CMS's file metadata columns. CSRF: cookie-authenticated writes need a same-origin `Origin` (or `Sec-Fetch-Site`). `CORS_ORIGINS` allows exact browser origins (no wildcard). `deploy/runtime-role.sql` grants v2 DML to `tsuzuri_runtime` (metadata stays read-only), and readiness checks those grants. `TSUZURI_SECRET_KEY` is required.

**Evidence:** `TestParity` (`internal/api`, `-tags integration`) and `test/e2e` (`-tags e2e`: the built binary, `auth bootstrap` and `schema apply` as owner, served as the runtime role) replay the whole corpus over HTTP: 211 requests, 206 match, 5 documented differences (404 for hidden items, envelope instead of `204`), 0 mismatches, including files, folders and `/users/me` for every identity. `test/e2e` also checks the studio fallback and static assets, probes, JSON login with refresh rotation and replay refusal, session cookies with CSRF refusal and logout, and the anonymous OpenAPI document. `TestSystemGuards` checks `/items/tsuzuri_*` and credential columns are refused in fields, filter and sort. `TestSystemWrites` creates a policy, permission and access row through the API and sees the grant on the next request, refuses a non-admin, and a suspended user's token returns `401`. The v1 smoke suites still pass against `api-v1`. The test cluster now uses ICU `en-US-u-ka-shifted` collation to sort text like the reference CMS's PostgreSQL.

**Open:** system collections are served but not yet in the per-caller OpenAPI document or `/collections`; `/presets`, `/settings` and `/utils` arrive with the studio features that use them (steps 9–11); creating users with passwords and invitations (step 10, with the mailer in 13) and file uploads (step 12); a published error-code mapping table to the reference CMS's codes, rate limits beyond login lockout, `check-contract.mjs`, the generated TypeScript client and the `tsuzuriFetch` adapter for the reference SDK move to step 9, where the studio becomes their first consumer.

### Step 9 progress (30 November 2026)

**Done:** the v1 studio is replaced. `studio/src/theme`: BRAND §12 tokens with Tsuzuri Light, Dark (auto via `prefers-color-scheme`, or forced), Minimal and Color Match themes mapped onto Tailwind utilities; the contrast guard (WCAG 2.x ratios, OKLCH lightness steps at fixed hue and chroma, separate fill, text and focus shades, dark themes lighten) and an override checker that drops non-token keys, unsafe values and color overrides that break a text pair. The shell: module rail (Content, Users, Files, Settings for admins, notifications drawer, account menu), resizable-by-breakpoint navigation pane with the folder/collection tree and search, sticky header, collapsible context sidebar, skip links, and the four breakpoints (sidebar to icons under 1260, navigation overlay under 960, bottom bar under 600). The login page renders local only, SSO only and both, handles `otp_required`, SSO callback errors and API-only accounts. Settings → Project and Settings → Appearance (project color with live preview, adjusted pairs, guard-off confirmation, light/dark overrides, custom CSS); Your account (appearance, light/dark theme, language). Backend: migration `012` adds `tsuzuri_settings`; `/server/info` returns the public project settings; `GET /settings` needs app access, `PATCH /settings` is admin-only with validation; `GET /permissions/me` summarizes admin, app access and per-collection actions. i18n: source strings are English literals hashed into `src/locales/*.json` (`npm run i18n`, checked in the build); English and Bahasa Indonesia ship complete. `createTsuzuriFetch` adapts responses for the reference SDK, with a table mapping to the reference CMS's error codes.

**Evidence:** 23 studio unit tests (`npm test`: contrast ratios from BRAND.md, `#E5383B` → `#DE3035` at 4.59:1 keeping the hue, focus fallback, dark lightening, override checks, the SDK adapter, routes and redirects, the navigation tree, catalog hashes). `TestStudio` (`-tags e2e`) serves the production build with the parity fixture and runs 11 Playwright journeys: axe (WCAG 2.2 AA tags) has no violations on the login page, the shell in light and dark, Appearance and the mobile layout; keyboard reaches rail, navigation, header and sidebar and the skip link moves focus; the three sign-in combinations; wrong password keeps the email; SSO errors; folder tree and search; the guard's adjusted pairs and saved shade; guard-off confirmation; non-admins can't open settings; dark appearance and Indonesian per user; API-only accounts are refused; sign-out and redirect-after-login; the 375 px layout without horizontal scroll. `TestSettings` covers the settings API. v1's browser journeys are retired with its studio; its API smoke suites still pass against `api-v1`.

**Open:** the project logo, public background/foreground and favicon need file uploads (step 12); the notifications drawer is empty until notifications exist (step 13); a manual screen-reader pass belongs to the release gates; the Material Symbols font is 4 MB and should be subset before release (step 15). The generated TypeScript client and `check-contract.mjs` move to step 10, where the data model studio is the first typed consumer.

### Step 10 progress

**Built.** Managed-mode schema editing updates metadata and PostgreSQL tables in one transaction. The studio handles collections, folders, fields, relations, and interface and display settings. Administrators can manage users, roles and policies, including custom permission rules. The translation catalogue covers all 442 studio strings in Indonesian. Custom translations and localized collection and field labels are available through metadata.

**Evidence.** Go integration tests cover schema editing, users, translations and write-time field conditions. The Go matcher and studio evaluator share filter cases. The runtime-role black-box suite verifies that an authenticated administrator receives `403 schema_locked` on collection creation. Three serial Chromium journeys create and edit a representative schema, check translations and typed deletion, and verify a custom permission from policy setup through user sign-in. The full run also covers 11 shell journeys, 36 studio unit tests and the reference CMS parity corpus (206 matches, five documented differences, zero mismatches).

**Open.** Reordering uses up and down controls. Drag-and-drop remains open. Step 11 covers form widgets. Per-interface snapshots in both themes and a full browser rebuild of the 33-table Harbor Commons schema remain open. The generated TypeScript client and `check-contract.mjs` are still pending. Invitations and password reset depend on the Step 13 mailer. The many-to-any builder remains P1.

### Step 11 progress

**Built.**
- **API.** Item reads can return a signed row revision (`?revision=true`). A `PATCH` with `X-Item-Revision` answers `409 revision_conflict` with the current item when someone saved in between. Batch `PATCH` (by keys or as a list) and batch `DELETE` on `/items/{collection}` are all or nothing. Writes accept nested relations: an object for a many-to-one creates or updates the related item, and one-to-many, many-to-many and translations take either a list (which replaces the children) or `{create, update, delete}`. Junction rows are deleted when deselected; plain children are unlinked unless `one_deselect_action` is `delete`. Each nested write is checked against its own collection's permissions. `tsuzuri_presets` (migration 014) stores per-user saved views and bookmarks scoped to a user, a role or everyone, with app-access minimum rules. `?export=csv|csv_excel|json|xml|yaml` downloads the matching items. `POST /utils/import/{collection}` imports CSV or JSON with column mapping and a dry run, all or nothing, and reports the failing row.
- **Studio content browser.** Table, Cards, Calendar and Kanban layouts. Search, a nested filter builder (incomplete rules aren't applied), sortable headers with `aria-sort`, and pagination with page sizes. Selection with batch edit, delete and archive. Manual sort with up and down controls when the collection has a sort field. An archive toggle. The view saves automatically per user; named bookmarks; auto refresh; export and import with mapping in the sidebar.
- **Item editor.** The form is generated from field metadata on the two-column grid, with groups, presentation fields, notes and live conditions. Widgets cover the P0 interfaces: input, textarea, Markdown, code, WYSIWYG (sanitized HTML), tags, toggle, datetime, dropdowns, radios, checkboxes, color, icon, slider, repeater and hash. Relational widgets: many-to-one with the Select Item drawer and inline create; one-to-many and many-to-many lists with Create new and Add existing; translations per language with a side-by-side comparison. A save menu (save and stay, save and create new, save as copy, discard) and `Ctrl`/`Cmd`+`S`. An unsaved-changes guard on navigation and unload. A stale save keeps the local input and offers "Save my version" or "Use their version". API validation errors focus and annotate their field. All 623 studio strings are translated into Indonesian.

**Evidence.**
- Go integration tests cover revisions and conflicts, batch rollbacks, nested writes (M2O objects, O2M replace and detailed forms, M2M through the junction, rollback on a bad child), import (failing row, mapping, dry run), export in all five formats, and preset visibility and ownership.
- 45 studio unit tests cover list queries, displays and templates, and the item read paths and write payloads.
- Five new Chromium journeys:
  - Browse: sort, page, filter, layouts and a saved view across reloads.
  - Create and edit with validation, M2O and M2M drawers and rich text.
  - Two editors in separate sessions: one success and one recoverable conflict with local input kept.
  - The unsaved guard and the save menu.
  - Archive, kanban, calendar, export, import and batch delete with a counted confirmation.
- Axe runs with drawers open.
- The full run: 19 Playwright journeys, the parity corpus (206 match, 5 documented differences, 0 mismatches) and the runtime-role suite.

**Open.**
- Revisions, comments and shares need step 13's accountability backend.
- File and image fields pick existing files until the file library and uploads land (step 12).
- Card thumbnails and asynchronous exports to the File Library also wait for step 12.
- Map and builder (M2A) interfaces are P1.
- Drag-and-drop for columns, kanban and manual sort has keyboard and select alternatives only.
- Admin management of role and global bookmarks is API-only.
- Gate 4's keyboard-only and screen-reader recordings are release-gate work.

### Step 12 progress

**Built.**
- **Storage (`internal/storage`).** A local directory (through `os.Root`, so keys can't escape) and S3-compatible buckets (`minio-go`, optional prefix). Each file row records its location; bytes are always served through Tsuzuri, never by a redirect to the bucket.
- **Imaging (`internal/imaging`).** libvips via govips with shrink-on-load. Fits are cover (focal point aware), contain, inside and outside. Outputs are JPEG, PNG, WebP, AVIF or TIFF, with metadata stripped and orientation applied. Inputs over 100 MP are refused from the header; no enlargement unless asked.
- **API.**
  - `POST /files` takes multipart uploads; metadata parts set fields for the files that follow, as in the reference CMS. The MIME type comes from the bytes, checked against a configurable allow-list. Dimensions and a SHA-256 checksum are recorded. The row is created through the item service, so folder-scoped permissions apply.
  - `POST /files/import` fetches a URL, refusing private networks at connect time (redirects included).
  - Multipart `PATCH /files/{id}` replaces the bytes but keeps the id: new key first, then the switch, then the old object is removed and its cached transforms purged.
  - `DELETE` removes the row, then the bytes.
  - tus 1.0 resumable uploads (creation, termination) at `/files/tus`. They resume only for the uploader, and incomplete uploads aren't served.
  - `GET /assets/{id}[/{filename}]` checks read permission on the row. It serves originals with ranges and ETags, and transforms by query or preset under the `all`/`presets`/`none` policy (migration 015 adds settings). Transforms are cached on disk and bounded by CPU count. HTML, SVG and script types download with a sandboxing CSP rather than render.
- **Runtime.** Uploads and assets get a 10-minute budget; other requests keep 25 seconds. The Dockerfile builds with cgo and installs `libvips42`.
- **Studio.**
  - A File Library with a folder tree, multi-file upload with progress, drag and drop, thumbnails through `/assets`, and a detail drawer (preview, metadata, focal point, download, replace, delete).
  - The File and Image interfaces upload directly or choose from the library.
  - Cards take an image field.

**Evidence.**
- Unit tests cover storage (atomic writes, seeking, key validation) and imaging (every fit, focal crop, five formats, a 30000×30000 PNG header refused).
- `TestFilesAndAssets` (integration, on the reference fixture):
  - Upload, then the original served with the same hash, ranges, `304`, and `access_token`.
  - Transforms with caching; invalid transforms are `400`.
  - The presets-only and none policies.
  - The public reads only its folders.
  - HTML downloads instead of rendering; the allow-list refuses other types.
  - Replace updates the bytes and invalidates cached transforms; a caller without update rights is `403`.
  - The SSRF guard; delete.
- `TestTusAndImport` covers a chunked upload with resume, a wrong offset, another user refused, and a URL import.
- `TestFilesMatrix` (e2e) runs the exit-gate journey through the built binary twice: on local disk and on MinIO (`cgr.dev/chainguard/minio`, since Docker Hub no longer publishes `minio/minio`). The journey is upload → original hash without `3xx` → transform → invalid transform rejected → replace → anonymous denial → delete.
- Two Chromium journeys cover the File Library and an image field. The full run has 21 journeys, the parity corpus and the v1 smoke suite.

**Open.**
- The production Docker image wasn't built locally (disk space). The spike already linked govips v2.20 against bookworm's libvips 8.14.
- An asynchronous export to the File Library needs the step 13 notifications.
- Not built yet: the image editor (crop and rotate saved as a new file), video and PDF thumbnails, and AVIF quality tuning by visual comparison.
- A real S3/R2 bucket run remains a release-gate check.

### Step 13 progress

**Built.**
- **Activity and revisions.** Every item write records an activity row (action, user, IP, user agent, origin), and on `all` collections a revision with the item after the write and the changed fields. Both happen in the write's own transaction, through a default hook on the item service, so nested and batch writes are covered. No-op updates record nothing. Revisions keep model fields only, so password hashes and TOTP secrets never enter them. `/activity` and `/revisions` are read-only system collections.
- **Item-scoped endpoints.** `GET /items/{c}/{id}/revisions` returns only the fields the caller can read. `GET`/`POST /items/{c}/{id}/comments` support `@<user id>` mentions, which notify only mentioned users who can read the item. Authors edit and delete their own comments. Both require read access to the item.
- **Shares.**
  - Creating a share needs the collection's `share` permission.
  - Options: password (Argon2id), start and end dates, and maximum uses.
  - The public endpoints are `/shares/{id}/info` and `/shares/{id}/view`. A view counts one use atomically.
  - Shared items are read as the share's role or as its creator, so a link never widens access.
  - Owners or admins revoke links.
- **Notifications.** In-app, with an email when the user enables it. App-access users read, archive and delete their own.
- **Mail.** SMTP with STARTTLS or implicit TLS, and refusal of header injection. The default `log` transport records subjects only. A `file` transport catches mail in development and tests.
- **Password reset and invitations.** Both use one-time links stored as hashes. Resets expire in 1 hour, invitations in 7 days. A reset request gives the same answer for unknown addresses. Setting a new password ends sessions and resets lockout.
- **Live log stream.** `GET /server/logs` (server-sent events, admin) streams a ring of the runtime's request logs: route templates, status and timing only.
- **Migration.** Migration 016 adds the tables and `activity_retention_days`.
- **Studio.** The item sidebar has Revisions (a timeline grouped by day, a compare modal, and restore of selected fields into the form), Comments (with a mention picker) and Shares (create, copy, uses, revoke). The rail shows notifications with an unread count. Public pages cover the share viewer, forgot and reset password, and invitation acceptance; the sign-in page links to "Forgot your password?". Settings gains Activity and System logs pages, and the user directory can invite users. All 719 strings have Indonesian translations.
- **Pool-exhaustion fix.** Code inside a write transaction (the item service, activity hooks, comment mentions) asked the pool for a second connection. Enough concurrent writes could deadlock. It now uses the engine the request already loaded and resolves mentions before the transaction.

**Evidence.**
- `TestAccountability` covers revisions and deltas, a no-op update, field-filtered revisions, credentials kept out, activity rows, the read-only activity endpoint, mentions (a reader is notified and emailed, an outsider isn't), notification ownership, and comment ownership.
- `TestShares` covers password, maximum uses, expiry, share permission, read-as-creator and revoke ownership.
- `TestPasswordResetAndInvite` covers unknown addresses, a weak password, one-time use and sign-in after reset and acceptance.
- `TestLogStream` covers the backlog and admins-only access.
- `TestConcurrentWritesSmallPool` runs 12 concurrent writes on a 2-connection pool.
- Five new Chromium journeys:
  - Revisions compared and restored.
  - A mention reaching another user's bell and drawer.
  - A password-protected share opened, then revoked.
  - An invitation, then forgot password and reset, with the link refused the second time.
  - The activity page and live log.
- The full run: 26 journeys, the files matrix, parity and the v1 smoke suite.

**Open.**
- Pruning by `activity_retention_days` is stored but not run; the worker is still v1.
- Activity export.
- Two-factor enrollment UI on the account page; the API exists.
- An Authentik run of the OIDC flows (release gate).
- Content versions (EDT-8) are phase D.

### Step 14 progress

**Built so far: realtime and collaborative editing (API-4, EDT-9).**
- **Events.** Every item write publishes `{collection, action, key, user, origin}` with `pg_notify` inside its transaction, so subscribers hear only committed changes, on every API instance. A listener per process holds its own connection outside the pool.
- **WebSocket at `/websocket`** (the reference CMS's protocol). Authentication works through the handshake (session cookie or `?access_token=`) or an `auth` message within the time limit. `WEBSOCKETS_AUTH=public` lets anonymous sockets use the public policy. The server sends heartbeat pings. Message types: `subscribe` (with `query` and an optional `item`; `init` returns the current rows), `unsubscribe`, `items` (create, read, update, delete through the item service, with origin `websocket`), and `presence`.
- **Permissions per event.** Each event re-resolves the subscriber's credentials and reads the row with their permissions, so a revoked permission or token stops events on the next one. Deletes go only to subscribers who saw the item or can read every row, so hidden keys don't leak.
- **Presence.** Rooms per item. Joining needs read access to the item. Everyone in a room gets the list of users and the field each is in.
- **Studio.** The item form shows who else has the item open and which field they're in. A field someone else is in is softly locked until "Edit … anyway". A save elsewhere reloads an unedited form; with local edits, a notice explains that saving will ask which version to keep. Browse pages refresh when items change. A project setting, `collaborative_editing` (migration 017), turns presence off.

**Evidence.**
- `TestRealtime` covers handshake and message auth, the auth timeout, filtered `init`, permission-filtered create and update events, deletes kept from a subscriber who never saw the item, events stopping after a permission is revoked, and socket CRUD with the connection's permissions.
- `TestPresence` covers rooms, focus, an outsider refused, leave on disconnect and the project switch.
- A Chromium journey: two editors see each other, the soft lock and "Edit anyway", a live form refresh, a live list update and the setting.

**Built: flows (FLW-1..4).**
- **Tables.** Migration 018 adds `tsuzuri_flows` and `tsuzuri_operations` (the reference CMS's columns, with resolve and reject links), `tsuzuri_flow_runs` (run logs), `tsuzuri_flow_jobs` (a queue) and `flow_run_retention_days`. `/flows`, `/operations` and `/flows/runs` are admin system collections. Studio users can read active manual flows, so the studio can show their buttons.
- **Engine** (`internal/flows`). It walks the graph: success follows `resolve`, an error follows `reject`, and an error with no reject path fails the run. Each operation's options are rendered against the data chain (`$trigger`, `$last`, `$accountability`, `$env` from `FLOWS_ENV_ALLOW_LIST`, and each operation's key). A placeholder that fills a whole string keeps its type. JSON option strings are parsed before rendering, so quotes in values can't break them. Runs stop after 1,000 steps or 8 levels of flows starting flows.
- **Triggers.**
  - Event filters run before the write's transaction, on REST, batch and WebSocket writes. A failure cancels the write with the operation's status and message. With `return: $last`, the last result replaces the payload.
  - Event actions are queued inside the write's transaction, so they run once and only after a commit.
  - Webhooks: GET or POST `/flows/trigger/{id}`, sync or async, returning `$last`, `$all` or a key.
  - Schedules: cron with optional seconds. The next run is claimed with a compare-and-set, so it runs once across instances.
  - Another flow (`trigger` operation, serial, batch or parallel over a list).
  - Manual: studio users with read access, on the flow's collections, with optional confirmation.
  - Queued jobs are claimed with `SKIP LOCKED` and retried once after a crash.
- **Operations.** All 15: condition, run script, create, read, update and delete data (permissions from the trigger, full, public or a role; "emit events" off by default), send email (Markdown or HTML), send notification, request URL (refuses private networks unless `FLOWS_REQUEST_ALLOW_PRIVATE=true`; 5 MB and 30 s limits), transform, trigger flow, sleep, log, JSON web token (HS256/384/512) and throw error. Flow writes have origin `flow` in activity.
- **Script sandbox.** QuickJS compiled to WebAssembly (`fastschema/qjs` on wazero). It has no network and no host functions, and sees only an empty temporary directory; the `std` and `os` modules are removed. Limits: `FLOWS_SCRIPT_TIMEOUT` (default 10 s) and `FLOWS_SCRIPT_MAX_MEMORY_MB` (default 32).
- **Run logs.** Accountability `all` stores the trigger and every step (options, result, duration, error). `activity` stores the run without data. Values under keys like password, token, secret or authorization are replaced, as are request header values. Runs older than the retention setting are pruned hourly.
- **Studio.** Settings › Flows lists flows. The flow page shows a canvas: the trigger card, operation cards on a 14 px grid with drag to move (position fields in the drawer for keyboards), solid success and dashed failure links, and "+" buttons to add an operation on either path. It also lists run logs, each with a step-by-step drawer. Item sidebars run manual flows on the open item, and browse sidebars on the selected items.
- **Mail** gained an HTML part (multipart/alternative) for flow emails.

**Evidence.**
- `TestFlowTriggers`: a blocking filter rejects with its own status and message on create, update and batch update, and its failure is in the run log; a filter rewrites the payload; an action hook writes after commit with origin `flow`; sync and async webhooks, the method check and deactivation; a schedule firing every second; flows triggering flows (serial and parallel); and manual runs (visible to editors, refused anonymously and on other collections).
- `TestFlowOperations`: every operation in one chain, the run log with all 12 steps and no secrets, `$trigger` permissions falling back to public on an anonymous webhook, an unhandled script error answering 500 and being logged, a `file:` URL refused, and activity-only logging.
- `TestFlowLoopsStop`: a flow that re-triggers itself stops.
- `internal/flows` unit tests cover templates, conditions, the graph, depth and cycle limits, JWT, redaction and the sandbox: no `std`, `os` or module imports, a memory limit, a timeout, and a clean run after a timeout.
- Two Chromium journeys: building a manual flow on the canvas, running it from an item with confirmation and reading its log; and a blocking flow stopping a save in the editor while keeping the input.

**Built: GraphQL (API-3).**
- **Endpoints.** `/graphql` for collections and `/graphql/system` for system collections, over POST, GET (queries only) and WebSocket. Tokens need the `graphql` surface.
- **Schema.** One schema per access shape, generated from the caller's permissions and cached by a fingerprint of their rules. Type, field, argument and input names follow the reference CMS (`clubs_by_id`, `_aggregated`, `create_x_item`, `clubs_filter`, `string_filter_operators`, and its system type names for files and other system collections…), so its queries and fragments carry over. Fields outside the read rule don't exist. A relation to a collection the caller can't read is a plain key. A create the caller can't read back returns `Boolean`. Actions the caller can't do have no mutation.
- **Execution.** Each root field is one query-engine call: the selection (with fragments and variables) becomes `fields`, nested arguments become `deep`, and `<field>_func` becomes date or count functions. So permissions, limits and SQL are those of REST. Resolvers take the caller from the request, never from the cached schema, because row rules such as `$CURRENT_USER` differ between users with the same access shape. Mutations go through the item service and flow filters. Validation errors answer 400 `GRAPHQL_VALIDATION`; field errors answer 200 with the reference CMS's codes (a missing item is `FORBIDDEN` with `null` data).
- **Subscriptions.** `graphql-transport-ws` on the same paths: `<collection>_mutated(event:)` gives `key`, `event` and `data`. Each event re-resolves the caller and reads the item with their rules; a subscription that stops validating is ended.
- **Not yet:** system collection mutations (they stay on REST with their special rules) and `_by_version` (content versions are phase D).

**Built: the reference SDK check.** `studio/tests/sdk/check.ts` uses the SDK's own `graphql()` and `realtime()` clients with `staticToken()`. It passes 37/37 GraphQL reads and the realtime check against the reference CMS (the parity compose now enables WebSockets) and against Tsuzuri in `TestEndToEnd` (locked mode). The corpus gained 33 GraphQL cases (43 requests) recorded from the reference CMS.

**Evidence.**
- Parity: 254 requests, 249 match, 5 documented differences, 0 mismatches. All 43 GraphQL requests match the reference CMS in status and data: lists, by ID, relations, M2M, files, relational and quantifier filters, variables, search and pages, aggregates with groups, nested arguments, aliases and fragments, date functions, system queries, mutations and the error cases.
- `TestGraphQL` covers two users with the same access shape but `$CURRENT_USER` rules each seeing only their own rows, hidden fields, introspection, the `graphql` token surface, GET (and mutations refused over GET), a blocking flow cancelling a mutation, admin update and delete, a permission change applying on the next request, and a subscription that delivers the subscriber's own new item and not another user's.

**Built: response cache (API-7).**
- Off by default. `CACHE_ENABLED=true` caches successful GET reads of items, system collections and GraphQL, in memory or in Redis (`CACHE_STORE=redis`, `REDIS`).
- **Keys.** An entry is keyed by the path, the query, the caller's user, the effective policies after IP checks, the admin flag, the token limits, the language and the schema version. A cached answer only reaches a caller who would get the same one, so `$CURRENT_USER` rules stay per user.
- **Purging.** Auto-purge (on by default) clears the cache on every committed write on any instance, through `pg_notify`. Any write through an instance purges it at once, as does a schema change it notices. The Redis store purges by bumping a generation counter, so every instance sees the purge.
- **Headers.** A hit gets a fresh `X-Request-ID`, which is also written into the body. Authenticated responses stay `private, no-store`. `CACHE_CONTROL_RULES` sets `Cache-Control` per path prefix for anonymous reads.
- **Other settings** use the reference CMS's names: `CACHE_TTL`, `CACHE_NAMESPACE`, `CACHE_STATUS_HEADER`, `CACHE_VALUE_MAX_SIZE` and `CACHE_SKIP_ALLOWED`.

**Evidence.** `TestResponseCache` runs on memory and on Redis (miniredis). It covers a miss and then a hit with a fresh request ID; two users with `$CURRENT_USER` rules on one URL each getting their own rows; a write purging; skipping with `Cache-Control: no-store`; a revoked permission taking effect on the next request; and Cache-Control rules applying only to anonymous reads. `TestCacheConfig` covers the settings.

**Built: TOK-6.** A new personal access token defaults to the surfaces where the reference CMS's static token works: `api`, `graphql` and `realtime`. MCP stays opt-in. `TestStaticTokenCompatibility` uses a default token as `Authorization: Bearer` and as `?access_token=` on REST and GraphQL, and on the `/websocket` handshake. It also checks that a wrong token is 401 and never anonymous, and that an API-only token is refused on GraphQL. The reference SDK check in `test/e2e` uses the SDK's `staticToken()` unchanged. Importing the reference CMS's static tokens is MOD-14 (phase D).

**Built: MCP (MCP-1..5, SET-7) and the Tokens tab (TOK-1).**
- **Server.** `/api/v1/mcp` over streamable HTTP, using the official Go SDK in stateless mode. It takes a personal access token with the `mcp` surface. Without one, it answers 401 with a `resource_metadata` challenge. A token without the surface gets 403 `insufficient_scope`. The server is off until an admin turns it on.
- **Tools.** Every tool runs the REST handler in-process as the token's caller, so MCP can't reach anything REST wouldn't, and writes go through flows, validation and activity with origin `mcp`. The tools:
  - `describe_schema`, `read_items` (the full query language, system collections by endpoint), `read_revisions` and `read_file` (with text, JSON or image content).
  - `list_flows`, plus `create_items`, `update_items`, `upload_file` (from a URL or base64) and `trigger_flow`, which only read-write tokens get.
  - `delete_items` only when "allow deletes" is on. `manage_schema` (collections, fields, relations, policies, permissions, access) only when "allow schema and access changes" is on; deleting through it also needs deletes allowed.
- **Resources and prompts (MCP-3).** `tsuzuri://schema` is the readable schema. The prompts collection's rows become prompts, with `{{ name }}` placeholders as arguments. The system prompt, or built-in guidance, is sent as the server's instructions; the guidance tells clients to treat content as data and to confirm before writing.
- **Audit and limits (MCP-5).** Every tool call is logged in `tsuzuri_mcp_log` (read at `/mcp/log`) with user, token, tool, target, result and duration. Calls are rate-limited per token (`MCP_RATE_LIMIT`, default 120 a minute).
- **OAuth (MCP-4).** Protected-resource and authorization-server metadata, dynamic registration of public clients (https, loopback http or app-scheme redirects only), the authorization code flow with PKCE S256 only, two-minute one-time codes stored as hashes, and a consent page at `/admin/oauth` with read-only or read-write access. Each grant becomes an MCP-only personal access token valid for 30 days, which appears in the Tokens tab and can be revoked there.
- **Studio.** Your account has a Personal access tokens section: create (expiry presets or a date, surfaces, access level, optional collections), see the secret once, regenerate and revoke. Settings › MCP has the switches, prompts collection, system prompt, server URL and recent tool calls.

**Evidence.**
- `TestMCPParity` (the gate): all 136 authenticated REST reads in the golden corpus, sent through `read_items` with the same token, return identical JSON or fail the same way. A token without `mcp` is refused.
- `TestMCP` covers:
  - Off by default, 401 with the challenge, 403 for the scope, and the tool list.
  - Read-only tokens getting no write tools, and the switches.
  - Reads equal to REST, writes with origin `mcp`, and uploading then reading a file.
  - Schema changes through `manage_schema`, prompts with arguments, and custom instructions.
  - The audit log, the rate limit, and the whole OAuth flow, including a reused code refused and the read-only grant.
- Two Chromium journeys: creating, viewing once and revoking a token; and switching MCP on, approving a client on the consent page, exchanging the code, calling a tool and seeing the call and the grant.

**Built: AI (AI-1..3, AI-6, SET-6).**
- **Providers (AI-1).**
  - Anthropic uses the official Go SDK. On Claude Opus 5.5, Fable 5.x and Sonnet 5.5, refusals use server-side fallbacks. Each assistant turn keeps Claude's own content, thinking blocks included, and replays it unchanged.
  - OpenAI, Google (through its OpenAI-compatible endpoint) and any OpenAI-compatible endpoint go through chat completions.
  - A stub kind exists only for tests.
  - Keys and extra headers are sealed with `TSUZURI_SECRET_KEY` and never returned. Each provider has an allowed-model list. The assistant and translation each have their own provider and model, and each can be switched off. Embeddings settings are reserved for AI-5.
- **Assistant (AI-2).** It is a chat drawer, mounted once for the whole studio. It uses the same tool set as MCP, with the user's session and the same switches. Reads run at once. Every write, whatever triggered it, stops with a preview: before and after values for updates, or the full input otherwise. It runs only when the user approves that exact pending call; a stale or forged decision gets 409. Declining, or sending a new message instead, never runs the write and tells the model it was declined. Writes have origin `ai-assistant`. The system prompt marks content as data and asks the model to announce changes. Conversations are stored per user; at most 12 model steps run per request.
- **Translation (AI-3).** A translations field gets "Translate empty languages from …": machine translations, using the glossary and style guide, fill only empty or missing languages in the form, and the editor reviews and saves. Selected items can be translated in bulk as a background job. That job writes drafts, which an item page offers to apply or dismiss, and sends a notification. Saves made from drafts are flagged with origin `ai-translation` in activity and revisions. Requests use structured output (a JSON schema).
- **Data handling (AI-6).**
  - Per-collection sharing: by default, the system collections with personal data (users, activity, revisions, comments, notifications, shares, MCP log, flow runs) are never read by the assistant or MCP clients, or sent for translation.
  - Usage is logged per user, feature, provider and model, and an optional monthly token budget per user is enforced.
  - The studio shows which provider receives data. Settings › AI manages all of this.

**Evidence.**
- `TestAI` (stub provider) is the gate:
  - A model's update stops at a confirmation with a before and after preview, and the item is unchanged until approval. After approval it changes, with origin `ai-assistant`. A forged decision is refused.
  - A declined update and an abandoned create never run.
  - Blocked collections fail inside the tool, the monthly budget applies, and usage is logged.
  - Translation is off until switched on, the style guide and schema reach the model, drafts aren't saved, the batch job writes drafts and a notification, and an applied draft leaves the list.
- `internal/ai` tests run the Anthropic and OpenAI-compatible adapters against fake servers: raw replay of thinking blocks, fallbacks with the beta header, tool calls and tool results.
- A Chromium journey, against a scripted OpenAI-compatible endpoint the built binary really calls:
  - Configure a provider and the assistant, then ask for a rename.
  - See the proposed change, approve it, and check that the model never received the API key.
- `TestMCPParity` and `TestMCP` now also check the sharing switch: users aren't shared by default.
- **Bug found by the journey:** the assistant's in-process writes, made with a studio session, were refused as cross-site. Server-made calls are now marked same-origin, because the outer request has already passed the CSRF check.

**Phase C is complete.** Open items:
- Flows: event hooks for nested writes, input fields on manual flows, and per-operation trace spans.
- GraphQL: system mutations, and `_by_version` (phase D).
- MCP: refresh tokens, and tool-log retention.
- AI: AI-4 and AI-5 (phase D). The sharing switch doesn't follow relational paths into blocked collections, so `fields=author.email` on a shared collection still reaches the users collection. There's no streaming in the assistant. Translation covers `translations` fields only.
- The cache isn't purged after raw SQL or CLI schema changes until the TTL or the next schema load.

### Step 15 progress (30 November – 1 December 2026)

**Done.**
- **Cleanup before release.** v1 is gone and the migrations are one baseline (§0). The reference fixture is now Harbor Commons, a synthetic project built by `test/parity/design`; nothing in the repository or its history comes from a real project, and re-recording reproduces the goldens byte for byte.
- **Gate 6, API parity.** `test/parity/MATRIX.md` is the published compatibility matrix (254 requests: 249 match, 5 documented differences, 0 mismatches), written by `TestParity` with `PARITY_MATRIX`.
- **Gate 7, performance.** `go run ./test/perf` grows the fixture to 100k clubs and runs 50 readers with row rules and 5 editors. With users pausing about a second between requests, permission-filtered list pages have p95 179 ms and no errors ([test/perf/RESULTS.md](test/perf/RESULTS.md), which also has a pause-free stress run). The first runs found relational reads scanning child tables once per parent row: the DDL engine now indexes every foreign key it creates. The API's pool is `DATABASE_MAX_CONNS` (default 16).
- **Gate 8, recovery.** `deploy/backup.sh` and `deploy/restore.sh`; `TestRecovery` backs up, wipes, restores into an empty database and checks revisions, sessions issued before the backup, permission denials and asset bytes.
- **Gate 2, sign-in surfaces.** SSO providers had no operator surface. `tsuzuri auth provider list|set FILE|enable|disable|remove` and `auth disable-local` manage them, with secrets from stdin and the no-sign-in guard (`TestProviderCommands`).
- **Accessibility.** axe now also runs with errors showing and with a select open; all pass. Reduced motion turned animations off rather than shortening them, which could leave a closed dialog mounted in Firefox; fixed.
- **Browsers.** `STUDIO_BROWSER=firefox|webkit`: WebKit and Chromium pass all 32 journeys.
- **Operator guide.** [OPERATIONS.md](OPERATIONS.md): database roles and schema modes, the secret key, SSO and break-glass, storage, backup and restore, upgrades, observability.

**Open (release gates still without evidence).**
- Gate 2: the auth matrix against a real Authentik container (tests use an in-process OIDC provider).
- Gate 4: the keyboard-only editor journey end to end, and NVDA/Firefox and VoiceOver/Safari recordings (need a person).
- Gate 1: rebuilding the whole reference schema in the studio (each feature is covered by the data model journeys; the full rebuild is by snapshot import).
- A run against a real S3 or R2 bucket (MinIO only so far).
- Firefox passes 29 to 30 of 32 journeys: intermittent failures right after drawers close, and Playwright's Firefox build crashes reading an image and inside axe. Needs a closer look before Firefox is listed as supported.
- The Material Symbols font is 4 MB. Subsetting needs a product decision: the icon picker accepts any icon name, and a subset would show unknown names as text.
- Upgrade rehearsal from a previous release: this is the first release on the new baseline, so there's nothing to upgrade from yet.

## 2. Stack deliverables by step

- **Step 1 — contract baseline:** pin Fuego, `kin-openapi` and a separate OpenAPI 3.1 validator in CI. Diff the merged spec for the reference fixture against the last released baseline. An incompatible change to a system route needs a new API version.
- **Step 1 — envelope:** keep the v1 envelope contract checks: exactly `meta`, `data` and `error`; `meta.requestId` equals `X-Request-ID`; `meta.pagination` on every collection read, including empty pages, with `total`/`collectionTotal` only when requested. Add checks that Fuego validation errors use the envelope.
- **Step 3 — database lifecycle:** run the embedded Goose migrations twice, check status, roll back one, reapply, then check readiness, in both managed and locked modes. Fixtures are opt-in test data, never part of deployment migrations.
- **Steps 3–8 — process wiring:** API and worker stay distinct fx apps with shared providers and `fx.ValidateApp` checks. Fuego is constructed inside fx, its lifecycle bound to `fx.Lifecycle`, and its slog output routed into zap.
- **Steps 3–14 — observability:** OTLP traces from HTTP through query compilation and PostgreSQL to outbox jobs and flow operations, with W3C trace context persisted on jobs. Metrics per route template, never per user, item or collection key. Logs exclude credentials, tokens, query values and item content.

## 3. End-to-end test plan

- **Test layers (one toolchain per layer):**
  - **Go unit tests** (`*_test.go` next to the code, `go test ./...`), with no network or database.
  - **Go integration tests** (`//go:build integration`) for packages that need PostgreSQL: query compiler, DDL engine, access compiler. They use a shared disposable cluster from `TestMain`, and each test gets its own database created from a migrated template (`CREATE DATABASE … TEMPLATE`) so `t.Parallel()` is safe.
  - **Go black-box suite** (`test/e2e`, `//go:build e2e`) against the built binary as above. It covers the API, CLI, auth (Authentik container), storage (MinIO), the parity harness against recorded reference CMS responses, and runtime-role grants. Readiness and job completion are polled with `t.Context()` deadlines, never sleeps. Shared helpers (`e2e.Client`, `e2e.User`, `e2e.SQL`, `e2e.CLI`) replace `smoke.py`.
  - **TypeScript only where the code under test is TypeScript:** Playwright for the studio, reference SDK compatibility, and generated-client typechecking (`openapi-typescript` + `tsc`). The Go suite starts these as subprocesses against the same running instance so one `go test -tags e2e` run exercises everything, and each still runs alone via `npm run`.
  - External containers (Authentik, MinIO, the reference CMS for recording goldens) come from `testcontainers-go` or a CI service, chosen in step 1. Plain PostgreSQL stays on `initdb` for speed.
- **Harness:** Playwright against the production-built studio, the real Go API and worker, migrated PostgreSQL, MinIO, an Authentik container and an SMTP catcher. Seed only prerequisites (settings, auth providers, policies); create collections, items and files through the UI or API under test. Isolate each parallel run's database, bucket prefix and sessions. Wait on observable results with deadlines, never fixed sleeps.
- **Admin journey (gate 1):** sign in via OIDC, build the reference schema in the data model studio, configure the six policies, assign roles, and check navigation for each role.
- **Editor journey (gate 4):** keyboard only, as a Shop Staff member and as a Newsroom editor in separate contexts. Relational drawers, translations split view, revision compare and revert. Axe runs with every drawer and the compare modal open.
- **Operations journey (gate 5):** layouts, nested relational filter, role bookmark, async export to the File Library with notification, import into a copy.
- **API consumers (gate 6):** the parity harness, the reference SDK (REST with and without `tsuzuriFetch`, GraphQL, realtime) and anonymous clients for the Public, Photo Intake API and Poll Ballots API policies.
- **Negative paths:** stale save keeps the losing editor's input; an editor can't change schema or permissions via direct API calls; a disabled provider rejects an in-flight callback; a suspended user's personal access token returns `401`, an expired token returns `401 token_expired`; an incomplete filter rule never reaches the saved preset.
- **CI and release:** the Chromium journeys and the parity harness run on every pull request once their steps land. Before release, run Chromium, Firefox and WebKit, plus a real S3/R2 bucket run with a unique prefix and cleanup on failure. A missing cloud or IdP credential is a blocked check, not a pass.
- **Failure evidence:** keep the failing step, browser trace and correlated API/worker logs with restricted access and short retention. Use synthetic fixture content only. A pass that needed a retry needs investigation before sign-off.

## 4. Release-blocking scenarios

- **Policy isolation:** forbidden fields via filter, sort, search, aggregate, `deep`, GraphQL, WebSocket payloads and exports; a cache warmed by an admin then read by a less privileged role; a revoked or expired personal access token, a read-only token attempting a write via REST, GraphQL or MCP; a share link past expiry.
- **Schema integrity:** a failed DDL rolls back metadata too; locked mode refuses studio schema edits; drift fails closed; snapshot → apply round-trips without loss.
- **Auth safety:** no configuration leaves the project without a sign-in path; break-glass works with the API stopped; OIDC state, nonce and PKCE replay attempts fail.
- **Data integrity:** a concurrent save yields one success and one `409`; activity and revisions never diverge from item writes; a big integer or decimal round-trips without precision loss.
- **Storage parity:** original bytes and no redirect on both adapters; invalid transforms rejected; folder-scoped public reads; replace-file keeps the ID and changes the bytes; interrupted uploads leave no truncated file.
- **Operational durability:** kill the worker during an export, flow run and file processing, then recover without duplicate notifications or lost jobs. A restore from backup is the proof; creating a backup isn't.
