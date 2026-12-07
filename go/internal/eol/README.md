# eol

## Purpose

`go/internal/eol` vendors an endoflife.date snapshot
and joins it against declared runtime versions, so a read path can report
whether a repository's runtime is still supported without any network access
(issue #9163, research in
(#8820)).

One fact is one answer: a declared runtime plus major/minor version resolves
to `supported`, `eol`, `support-ending`, or `unknown`, and every answer
carries the snapshot date, its age in days, and whether the snapshot is past
its refresh window. Missing data is never read as supported.

## Where this fits

```text
refresh job -> snapshots/*.json + snapshot_date -> go:embed -> Resolve
                                                          (read path)
```

`Resolve` is a pure function of the snapshot, the declared runtime and
version, and the query clock. The declaration package
(`go/internal/collector/repo/runtime/declaration`) stays the producer of
`runtime_declaration.version` facts; this package owns the EOL side of the
join and has no collector, reducer, or query imports. It lives directly
under `go/internal` rather than beside the producer because it is a
dependency-free library, not a pipeline stage: nothing here performs
collection, projection, queue work, or graph writes.

## Exported surface

- `Resolve` — one declared version to an `Answer` (`supported`, `eol`,
  `support-ending`, `unknown`) with snapshot age and staleness.
- `ParseSnapshot` — vendored files plus date to a `Snapshot`; fails on
  malformed input rather than vendoring data the join would misread.
- `LoadSnapshot` — the embedded snapshot; the read path calls it once.
- `RefreshWindowDays` (30) — the freshness window behind `Answer.Stale`.
- `ResolveFrameworkEOL` — one framework or servlet-container version
  (tomcat, struts, spring-framework, jboss-seam, jboss-eap, laravel, symfony)
  to a `FrameworkAnswer` from the curated catalog.
- `ResolveJavaEOL` — one Java major version for a vendor build (oracle,
  temurin, corretto) to a `FrameworkAnswer`; majors at 7 and below are EOL
  on every tracked line, while lines whose support varies by vendor stay
  `unknown` for unmapped builds instead of guessed.

## Contract rules

| Input | Result |
| --- | --- |
| `node` 22, `go` 1.24, rolling `eol: false` | `supported` |
| Past `eol` day | `eol` |
| Past `support`, before `eol` | `support-ending` (no `support` field: `supported` until `eol`) |
| `java`, `swift`, unmapped token, missing cycle | `unknown` (runtime `Resolve`; `ResolveJavaEOL` has its own rows below) |
| Bare major that spans cycles (`python` 3) | `unknown` (ambiguous, never guessed) |
| Range, alias, unresolved specs | `unknown` (callers do not pass version parts for these) |
| `tomcat` 8.5, `struts` 2.5, `laravel` 10, `jboss-seam` 2.x | `eol` (curated catalog, `framework.go`) |
| `tomcat` 9.0, `laravel` 12, `symfony` 7.4 | `supported` (curated catalog) |
| Java 7 any build, Java 8 oracle | `eol` (`ResolveJavaEOL` vendor-build table; fallback answers cite `java (oracle)`) |
| Java 8 temurin/corretto, Java 11 corretto | `supported` (`ResolveJavaEOL` vendor-build table) |
| Java 8 unmapped build | `unknown` (`ResolveJavaEOL`: vendor line varies, never guessed) |

Dates are inclusive last days: a cycle is `eol` the day after its eol date,
and `support-ending` the day after its support date.

## Curated entries

The framework and Java vendor-build tables in `framework.go` are curated from
an endoflife.date fetch on 2026-12-07, and every answer carries the source
product in `FrameworkAnswer.Source`. One entry has no endoflife.date product:
JBoss Seam was archived upstream with no maintained successor (last release
2.3.1.Final, 2012), so its entry is curated from the archive note, marked
`unmaintained`, and every cataloged cycle resolves `eol`.

## Snapshot refresh

`scripts/refresh-eol-snapshot.sh` re-fetches the eight product files, writes
`snapshot_date`, runs the package tests to validate the fetch, and prints
the size for the PR description. The refresh opens as a normal PR so review
sees the data diff. Query code reads only the vendored files, so offline
deployments behave identically modulo staleness.
