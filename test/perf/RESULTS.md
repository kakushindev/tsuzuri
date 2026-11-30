# Performance qualification results

Release gate 7 (PRD §7): 100k items, 50 concurrent readers and 5 editors, p95 ≤ 250 ms for permission-filtered list pages. Produced by `go run ./test/perf` (see its doc comment) against the Harbor Commons fixture grown to 100,000 clubs with 200,000 translations and about 200,000 tag links. Readers have a row rule (six of twelve districts, or the Sports category); editors update clubs in those districts. The API runs as the restricted runtime role. `clubs.name` and `clubs.code` are indexed, as an admin would mark sort fields in the data model; foreign keys carry the indexes Tsuzuri adds when it creates a relation.

Measured on 30 November 2026 with `DATABASE_MAX_CONNS=32`, on one laptop that also ran PostgreSQL 18 and the load generator, so these are lower bounds for a deployment with a separate database host.

## Users (the gate)

Each user pauses about a second between requests, as people do between pages.

100000 clubs, 50 readers and 5 editors for 2m1s, 1s ± 50% pause between each user's requests, against http://127.0.0.1:8090. Go go1.27.4 on darwin/arm64, 10 CPUs; API, PostgreSQL and the load generator on the same machine.

**Permission-filtered list pages: p95 178.7 ms (target ≤ 250 ms): PASS.** 5729 reads, 0.00% errors, 47 reads/s.

| Request | Count | Errors | p50 | p95 | p99 | max |
|---|---|---|---|---|---|---|
| read: filter by district, deep page | 1162 | 0 | 19.4 ms | 33.0 ms | 36.3 ms | 43.3 ms |
| read: list sorted, relational fields, count | 1182 | 0 | 11.1 ms | 18.5 ms | 22.9 ms | 29.3 ms |
| read: o2m _some filter | 1181 | 0 | 20.4 ms | 34.8 ms | 40.9 ms | 51.6 ms |
| read: search | 1124 | 0 | 138.3 ms | 217.0 ms | 226.8 ms | 243.7 ms |
| read: translations with deep | 1080 | 0 | 1.4 ms | 2.7 ms | 5.5 ms | 15.3 ms |
| write: update a club | 596 | 0 | 2.0 ms | 3.5 ms | 9.2 ms | 16.2 ms |

## Stress (no pause)

The same 55 clients send requests back to back, which keeps 55 queries in flight. This finds the ceiling rather than the gate: PostgreSQL saturates the machine at about 130 list pages a second, and search dominates.

100000 clubs, 50 readers and 5 editors for 1m1s, no pause between requests (stress), against http://127.0.0.1:8090. Go go1.27.4 on darwin/arm64, 10 CPUs; API, PostgreSQL and the load generator on the same machine.

**Permission-filtered list pages: p95 1076.4 ms (target ≤ 250 ms): FAIL.** 8087 reads, 0.00% errors, 133 reads/s.

| Request | Count | Errors | p50 | p95 | p99 | max |
|---|---|---|---|---|---|---|
| read: filter by district, deep page | 1608 | 0 | 237.8 ms | 328.9 ms | 366.1 ms | 420.2 ms |
| read: list sorted, relational fields, count | 1637 | 0 | 212.5 ms | 296.1 ms | 350.4 ms | 464.9 ms |
| read: o2m _some filter | 1637 | 0 | 261.7 ms | 344.7 ms | 385.0 ms | 487.5 ms |
| read: search | 1571 | 0 | 1039.8 ms | 1142.9 ms | 1186.2 ms | 1330.9 ms |
| read: translations with deep | 1634 | 0 | 131.2 ms | 199.3 ms | 239.0 ms | 302.9 ms |
| write: update a club | 1763 | 0 | 166.2 ms | 250.0 ms | 299.7 ms | 384.8 ms |

## Notes

- Search is the slowest page: an `ILIKE` over every text field of 100k rows plus the filter count. For large collections, add `pg_trgm` GIN indexes on the searched columns (an operator step: the extension needs a privileged role).
- Without foreign key indexes the same run reached p95 1.1 s with a pause-free load; translations and `_some` filters scanned their child tables once per parent row. Tsuzuri now indexes every foreign key it creates.
- `DATABASE_MAX_CONNS` sets the API's pool (default 16). A pool of 8 gave more throughput than 32 in the pause-free run, because PostgreSQL was CPU-bound on the same host; size it to the database host's cores.
