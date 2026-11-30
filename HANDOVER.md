# Handover: Tsuzuri v2, after step 11

Updated 30 November 2026 for the next agent. The user's instruction is **"finish until phase B"**: finish IMPLEMENTATION.md steps 12 and 13, and commit at each step boundary.

## Read first

- `IMPLEMENTATION.md`: the step table with exit gates, and "Step N progress" for steps 1–11 (each lists what's open).
- `PRD.md`: §3.5 for assets (AST), §3.9 and §3.10 for activity, revisions, comments and shares (SET/EDT).
- `BRAND.md` for UI, and `spikes/imaging/RESULTS.md` for libvips.

## Rules the user set

- **Never add `Co-Authored-By` or any Claude attribution line to commits.** Use plain commit messages. Push only if asked.
- **Studio i18n uses English literals:** `t("…", {vars})`. Run `npm run i18n` in `studio/`, then fill `src/locales/id.json`.
  - The build fails while the catalogs are stale.
  - Keep id.json complete; BRAND requires both languages.
  - Data labels must be thunks: `() => t("…")`.
- Org rule: verify facts and never assume. If a resource can't be accessed, stop and ask.
- Keep the v1 envelope `{meta, data, error}` with Directus paths and DSL. Use Fuego, Go tests, Solid 2 with Kobalte 2 and Tailwind 4, and `public` with the `tsuzuri_` prefix. Use **libvips everywhere** for image transforms.

## State

The steps are committed in this order: 1–9, then 10 (`611943a`), the step 11 backend (`f9e6465`), and the step 11 studio (the latest commit).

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

```bash
LC_ALL=C bash scripts/test-bootstrap.sh
```

- The e2e suite runs the parity corpus, the runtime-role checks and 19 Playwright journeys. It needs `studio/dist` and Playwright's Chromium.
- `test-bootstrap.sh` runs the v1 smoke tests.

## Step 12: files and assets (next)

- **Already there:**
  - The `tsuzuri_files` columns (migration 011).
  - The `/files` and `/folders` system collections. POST `/files` is not routed yet.
  - The Directus parity goldens for files and folders, which pass.
  - The studio "File" and "Image" widgets: they reuse the many-to-one picker on `tsuzuri_files` (`FileField` in `studio/src/interfaces/Widgets.tsx`).
- **To build:**
  - **Storage:** local and S3-compatible adapters, with MinIO in CI.
  - **Uploads:** streamed multipart `POST /files`, tus, and import from URL with an SSRF guard. Add a MIME allow-list, metadata extraction (dimensions, filesize, checksum) and replace-file.
  - **`/assets/{id}`:** transforms and presets through libvips (govips). Moving to a **CGO build** means changing the Dockerfile and checking `go build` flags. Add range and ETag support, folder-scoped permissions (the read rules on `tsuzuri_files`) and an allow-all/presets/none transform policy.
  - **Studio:** the File Library module at `/admin/files` (currently a "Later" placeholder in `App.tsx`), upload widgets in the File/Image/Files interfaces, and card thumbnails.
  - **Exit gate:** one black-box matrix runs on local disk and on MinIO: upload → preview → transform → replace → permission denial → delete. An original GET matches the upload hash without a `3xx`, and an invalid transform is rejected.

## Step 13: accountability

- `items.Hooks.Written` already exists, and every write path takes `h Hooks` (currently nil). Implement activity and revisions in the item transaction according to the collection's accountability setting. Collection meta `accountability` is `all`, `activity` or null.
- Add comments (with mentions), shares (password, window, max uses, public viewer), notifications (in-app plus email), the system log stream, and the mailer for password reset and invites (AUTH-1).
- Studio: the revisions timeline and compare modal, comments, shares and the notifications drawer (an empty state exists in `shell/Shell.tsx`). Add sidebar sections on the item page (`pages/Content.tsx` `ItemView`).

## Gotchas

- **Solid 2 batches signal writes.** Call `flush()` before reading a value you just set (see `session.ts` and `Item.tsx` `resolve`). `<For>` children get plain items. Use `createEffect(compute, effect)`.
- **Widgets** need `aria-labelledby` (the `aria()` helper); a `<label for>` doesn't name groups or contenteditable regions.
- **WYSIWYG HTML must go through `lib/sanitize.ts`.** It's shared between users, so unsanitized HTML is stored XSS.
- **The unsaved guard** (`router.guardNavigation`) blocks `navigate()`. Mark the form clean before redirecting after a save.
- **Schema edits:** the edit defaults must match the DB defaults. Apply with `Lenient`. FK drops run first.
- **Node 22:** TS tests use `--experimental-strip-types`, which rejects parameter properties.
- **macOS PostgreSQL** needs `LC_ALL=C`. The test cluster uses ICU `en-US-u-ka-shifted`.
- **Studio e2e** runs the API as the DB owner (managed mode). `TestEndToEnd` uses the locked runtime role.
