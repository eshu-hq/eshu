# NornicDB: `ORDER BY`/`LIMIT` After An Aggregate Is Silently Ignored

This page re-measures the "`OPTIONAL MATCH` + Aggregate" pitfall in
[NornicDB Pitfalls](pitfalls.md#pitfall-optional-match-aggregate-collapses-every-zero-match-group-into-one-row)
on the compose pin of that time (NornicDB 1.3.3) and records a different defect
the same statement shape hits.

## Measured results

The zero-match row collapse depends on the statement's shape. Measured live
for #5167 on the compose pin of that time
(`nornicdb-amd64-cpu:fix-500-e022384c@sha256:74a8ed7b...`, NornicDB 1.3.3). The
compose pin is now `nornicdb-amd64-cpu:v1.5.2-hotfix@sha256:ece888de...`; these
results were not re-measured on it:

- `OPTIONAL MATCH (p)-[:HAS_VERSION]->(v) RETURN p.uid, count(v)` (the direct
  form the package-registry browse route used) **still collapses**: 3 packages,
  1 row, the two-version package's count on the first package's id
  (`eshu-api`'s TestLivePackageRegistryListPackagesReturnsZeroVersionPackages and its
  scoped twin capture it).
- `OPTIONAL MATCH ... WITH p, count(v) AS version_count RETURN ...` (the shape
  the code bundles read used) does **not** collapse: two zero-version packages
  and one two-version package returned 3 rows, counts 0, 0, 2, each on its own
  id. Do not cite the collapse as the reason for that shape; its defect is the
  one below.

What the same shape does still get wrong is the tail of the statement. With
`WITH p, count(v) AS version_count RETURN ... ORDER BY p.ecosystem,
p.normalized_name, p.uid LIMIT $limit`, the measured build ignores both the
`ORDER BY` and the `LIMIT`: `LIMIT 51` over a 3,000-package ecosystem returned
all 3,000 rows in storage order. A handler that then cuts `rows[:limit]`
serves an arbitrary page, and its `truncated` flag is meaningless.
`POST /api/v0/code/bundles` shipped that statement until #5167 and is now the
same anchor-only read plus a page-bound, index-backed version count as the package-registry
browse route (`registry.VersionCountsByPackageID`). Keep `ORDER BY` and
`LIMIT` directly on the anchor `RETURN`, where this build honours them, and
resolve aggregates for the returned page in a second statement. Proof:
TestLiveSearchBundlesHonoursOrderByAndLimit in `eshu-api`
go/internal/query/codequery/registry_bundles_live_test.go
(an env-gated live test that skips unless its live-proof environment gate is
set), and
(#5167).

A second trap surfaced by the same work: this build **silently ignores a
syntactically invalid `WHERE` predicate and returns every row**. A guard test
that only checks the statement text proves nothing; assert row membership
against a live seed.

## Timing caveat: the read result cache

The measured build has a server-side read result cache keyed on statement text
and params, so a benchmark that repeats identical params measures cache hits.
Give every measured run a unique unused `$nonce` param (or a unique value in an
id list) and interleave the shapes being compared.
