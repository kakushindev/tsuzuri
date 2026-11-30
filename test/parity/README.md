# Directus parity harness

Step 2 of [IMPLEMENTATION.md](../../IMPLEMENTATION.md). It records how Directus 11.16.1 answers a fixed request corpus against the Harbor Commons reference schema, so Tsuzuri can be compared with it field by field (PRD API-8).

| Path | Contents |
|---|---|
| `fixture/schema.snapshot.json` | Harbor Commons Console's Directus schema snapshot (11.16.1): 39 collections, 189 fields, 41 relations. No content rows. |
| `fixture/access.json` | Harbor Commons's folders, roles, policies and permission rules (user IDs removed). |
| `seed/` | Deterministic synthetic content for every collection, the policies and permissions, files, and one user per corpus identity. `-scale N` multiplies row counts (`-scale 100` is the load dataset). |
| `corpus.json` | 153 cases, 254 requests (43 GraphQL) across `anon`, `admin`, `shop`, `newsroom`, `gallery`, `voting` and an invalid token: every filter operator, relational paths, `deep`, translations, aggregates, date functions, files, errors and writes. |
| `golden/directus/` | One normalized response per request, recorded from Directus. |
| `fixture/data.sql`, `fixture/users.json` | The seeded rows exactly as Directus held them when the goldens were recorded, for loading into Tsuzuri (`internal/query` golden test). |
| `paritykit/` | Shared IDs, identities, corpus expansion and normalization. |
| `record/`, `compare/` | Record goldens; replay the corpus against a target and write the compatibility matrix. |

All data is synthetic. Primary keys are derived from stable names, so Directus and Tsuzuri hold identical rows. Tokens and passwords are local test values for a disposable instance.

## Record goldens

Needs Docker. From the repository root:

```sh
bash test/parity/reset.sh          # fresh Directus 11.16.1 + Postgres, snapshot applied, seeded
bash test/parity/export-data.sh    # fixture/data.sql + users.json: the rows Directus is about to serve
go run ./test/parity/record        # writes test/parity/golden/directus (write cases change state, so export first)
docker compose -f test/parity/compose.yaml down -v
```

Recording is deterministic: two full reset-and-record runs produce identical goldens. Re-record only when the corpus or seed changes, and commit the result.

## Compare a target

Write cases change state, so reset the target before each run.

```sh
go run ./test/parity/compare -target directus                     # harness self-check: 211/211 match
go run ./test/parity/compare -target tsuzuri -url http://127.0.0.1:8080 -tokens tokens.json -matrix test/parity/MATRIX.md
```

Tsuzuri personal access tokens have their own format, so for a manually started Tsuzuri pass `-tokens`, a JSON object mapping identity names (`admin`, `shop`, `newsroom`, `gallery`, `voting`) to tokens created for the fixture users. The automated runs do this themselves: `TestParity` in `internal/api` (in-process, `-tags integration`) and `test/e2e` (the built binary as the runtime role, `-tags e2e`) both load the fixture, mint tokens and fail on any mismatch. Current result: 254 requests, 249 match, 5 documented differences, 0 mismatches.

`go run ./test/parity/sdkcases` writes the GraphQL reads with placeholders expanded, for `studio/tests/sdk/check.ts`, which replays them with `@directus/sdk`'s GraphQL client and checks its realtime client (Directus runs with `WEBSOCKETS_ENABLED`). `test/e2e` runs it against Tsuzuri.

The goldens sort text with Directus's PostgreSQL collation (glibc `en_US.UTF-8`, which ignores punctuation at the first level: "Totebag" before "T-Shirt"). The test cluster uses ICU `en-US-u-ka-shifted` for the same order.

For Tsuzuri the runner prefixes `/api/v1`, reads `data` from the `{meta, data, error}` envelope, and classifies deliberate differences (for example 404 instead of Directus's 403 for hidden or missing items) as "documented difference" rather than mismatch. Error codes are compared by status only, since Tsuzuri uses its own codes. The command exits non-zero on any mismatch.

## What the goldens already show about Directus

- Hidden and missing items, unknown collections and unknown fields all return 403 `FORBIDDEN`.
- `meta.total_count` counts only rows the caller may read (Photo Intake API sees 30 of 60 submissions).
- A create the caller can't read back returns 204 with no body (Photo Intake API creating a pending submission).
- Filtering through a relation the caller can't read is 403 (Public filtering files by `folder.name`).
- `_contains` on a JSON field is 400 `INVALID_QUERY`.
- Aggregates return counts as strings (`{"count": "200"}`), and date functions appear as `<field>_<function>` keys (`published_at_month`).
