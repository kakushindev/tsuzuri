# Handover: Tsuzuri v2, after step 12

Updated 30 November 2026 for the next agent. The user's instruction is **"finish until phase B"**: finish IMPLEMENTATION.md step 13, and commit at each step boundary.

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

Steps 1–12 are committed; step 12 (files and assets) is the latest commit.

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

```bash
LC_ALL=C bash scripts/test-bootstrap.sh
```

- The e2e suite runs the parity corpus, the runtime-role checks and 19 Playwright journeys. It needs `studio/dist` and Playwright's Chromium.
- `test-bootstrap.sh` runs the v1 smoke tests.

## Step 13: accountability (next)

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
- **MinIO:** Docker Hub no longer serves `minio/minio`. The files matrix uses `cgr.dev/chainguard/minio` (override with `MINIO_IMAGE`).
- **Axe in Playwright** waits for animations; drawers fade in.
