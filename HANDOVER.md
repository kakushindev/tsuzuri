# Handover: Tsuzuri, phase C complete

Updated 30 November 2026 for the next agent. Steps 1–14 are done: phases A, B and C. Phase C (step 14) was committed in pieces: realtime, flows, GraphQL, the response cache, TOK-6, MCP and AI. Commit at each boundary.

## Read first

- `IMPLEMENTATION.md`: the step table with exit gates, and "Step N progress" for steps 1–14 (each lists what's open).
- `PRD.md`: §3.5 for assets (AST), §3.9 and §3.10 for activity, revisions, comments and shares (SET/EDT).
- `BRAND.md` for UI, and `spikes/imaging/RESULTS.md` for libvips.

## Rules the user set

- **Never add `Co-Authored-By` or any Claude attribution line to commits.** Use plain commit messages. Push only if asked.
- **Studio i18n uses English literals:** `t("…", {vars})`. Run `npm run i18n` in `studio/`, then fill `src/locales/id.json`.
  - The build fails while the catalogs are stale.
  - Keep id.json complete; BRAND requires both languages.
  - Data labels must be thunks: `() => t("…")`.
- Org rule: verify facts and never assume. If a resource can't be accessed, stop and ask.
- Keep the `{meta, data, error}` envelope with the reference CMS's paths and query DSL. Use Fuego, Go tests, Solid 2 with Kobalte 2 and Tailwind 4, and `public` with the `tsuzuri_` prefix. Use **libvips everywhere** for image transforms.

## State

Steps 1–14 are committed. v1 is gone: one process mode (`tsuzuri api`), and the migrations were reset to a single `001_initial.sql` baseline, so databases created before the reset must be recreated. Step 15 (hardening and release) is in progress; see its section in IMPLEMENTATION.md for what's done and the release gates still open.

**Every build links libvips (cgo).** On macOS, run `brew install vips pkg-config`, then:

```bash
export PKG_CONFIG_PATH="$(brew --prefix libarchive)/lib/pkgconfig"
```

**Run the tests from the repo root:**

```bash
go vet ./... && go vet -tags integration ./... && go vet -tags e2e ./...
```

```bash
go test ./...
```

```bash
LC_ALL=C go test -tags integration ./...
```

```bash
(cd studio && npm test && npm run build)
```

```bash
LC_ALL=C go test -tags e2e ./test/e2e/ -count=1
```

- The e2e suite runs the parity corpus (254 requests, 43 GraphQL), the reference SDK's GraphQL and realtime check, the runtime-role checks and 32 Playwright journeys. It needs `studio/dist` and Playwright's Chromium.

## What's open

Each step's "Open" list in IMPLEMENTATION.md says what's left; step 14 ends with phase C's list. The main items:
- Activity retention pruning.
- The 2FA enrollment UI.
- The image editor.
- Drag-and-drop with the existing keyboard alternatives.
- The generated TypeScript client and `check-contract.mjs`.
- A production Docker image build.
- Release-gate runs: Authentik, a real S3 bucket, screen-reader recordings and the 100k-row performance check.

## Gotchas

- **Solid 2 batches signal writes.** Call `flush()` before reading a value you just set (see `session.ts` and `Item.tsx` `resolve`). `<For>` children get plain items. Use `createEffect(compute, effect)`.
- **Widgets** need `aria-labelledby` (the `aria()` helper); a `<label for>` doesn't name groups or contenteditable regions.
- **WYSIWYG HTML must go through `lib/sanitize.ts`.** It's shared between users, so unsanitized HTML is stored XSS.
- **The unsaved guard** (`router.guardNavigation`) blocks `navigate()`. Mark the form clean before redirecting after a save.
- **Schema edits:** the edit defaults must match the DB defaults. Apply with `Lenient`. FK drops run first.
- **Node 22:** TS tests use `--experimental-strip-types`, which rejects parameter properties.
- **macOS PostgreSQL** needs `LC_ALL=C`. The test cluster uses ICU `en-US-u-ka-shifted`.
- **Studio e2e** runs the API as the DB owner (managed mode). `TestEndToEnd` uses the locked runtime role.
- **MinIO:** Docker Hub no longer serves `minio/minio`. The files matrix uses `cgr.dev/chainguard/minio` (override with `MINIO_IMAGE`).
- **Axe in Playwright** waits for animations; drawers fade in.
- **Never take a second pool connection inside a write transaction.** Use `App.CurrentEngine()` and resolve lookups before `BeginFunc`; `TestConcurrentWritesSmallPool` guards this.
- **Studio e2e reads mail** from `E2E_MAIL_DIR` (`EMAIL_TRANSPORT=file`).
- **Events** go out with `pg_notify` inside the write transaction (`internal/events`). The listener opens its own connection outside the pool; holding a pool connection starved `TestConcurrentWritesSmallPool`.
- **WebSocket tests** read through a background goroutine (`dial` in `realtime_integration_test.go`). Cancelling a `coder/websocket` read context closes the connection.
- **Live forms:** an unedited item form reloads when someone else saves it, so a conflict test must leave unsaved input in the second editor first.
- **Read-only widgets render `disabled`,** so they can't take focus.
- **Flow filters run before the write transaction** (`runFilters` in every write handler) because their operations read and write through the pool. Action flows are queued inside the transaction (`enqueueActions` in `activityHooks.Written`) and never query the pool there.
- **`fastschema/qjs` panics** on every call after a context timeout closes the module. `flows.script` recovers and reports `script_timeout`. Each run gets a fresh runtime and an empty temporary directory, since the library mounts its working directory at `/`.
- **GraphQL resolvers must read the caller from the context** (`gqlCallerKey`), never from the builder: schemas are shared between callers with the same access shape.
- **The reference SDK's realtime generator drops messages** that arrive while no `next()` is pending; `tests/sdk/check.ts` arms the wait before each write.
- **Cache keys** include the caller's effective policies and `App.version` (the schema version). Hits replace a marker in the stored body with a new request ID.
- **MCP tools call REST in-process** (`App.internalCall` on `App.inner`, the API without the cache). New REST behaviour reaches MCP automatically, and parity holds by construction.
- **OAuth metadata lives at the root** (`/.well-known/oauth-*`); `internal/runtime/server.go` routes it to the API.
- **AI providers:** the `stub` kind works only with `App.AIStub` (tests). Studio e2e uses a scripted OpenAI-compatible server instead.
- **In-process calls set `Sec-Fetch-Site: same-origin`** (`internalCall`). Without it, assistant writes made with a session cookie fail the CSRF check.
- **`TestLatestMatchesNewestFile`** (`db/migrate_test.go`) must be bumped with each migration. New migrations start at `002`.
