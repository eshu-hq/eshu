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

- `Resolve` / `ResolveDefault` — one declared runtime, Java vendor build, or
  curated framework version to an `Answer` (`supported`, `eol`,
  `support-ending`, `unknown`) with `MaintenanceStatus`, `EOLDate`,
  `SupportDate`, `Reason`, snapshot age, and staleness.
- `ResolveVersion` / `ResolveProduct` / `ResolveFramework` /
  `ResolveMavenCoordinate` — string-version, vendor-aware Java, framework, and
  Maven group/artifact coordinate resolvers backed by `Snapshot` and
  `frameworks/frameworks.json`.
- `ParseSnapshot` — vendored files plus date to a `Snapshot`; fails on
  malformed input rather than vendoring data the join would misread.
- `LoadSnapshot` / `DefaultSnapshot` — loads the embedded snapshot + catalog;
  `DefaultSnapshot` caches via `sync.Once`, preserves any load error in
  `Snapshot.Err()` + structured `slog.Error` signal, and fails closed with
  `StatusUnknown` and `embedded eol snapshot unavailable` reason.
- `RefreshWindowDays` (30) — the freshness window behind `Answer.Stale`.
- `ResolveFrameworkEOL` — one framework or servlet-container version
  (tomcat, struts, spring-framework, jboss-seam, jboss-eap, laravel, symfony)
  to a `FrameworkAnswer` from the curated catalog (`framework.go`).
- `ResolveJavaEOL` — one Java major version for a vendor build (oracle,
  temurin, corretto) to a `FrameworkAnswer`; majors at 7 and below are EOL
  on every tracked line, while lines whose support varies by vendor stay
  `unknown` for unmapped builds instead of guessed.

## Contract rules

| Input | Result |
| --- | --- |
| `node` 22, `go` 1.24, rolling `eol: false` | `supported` (`active`) |
| Past `eol` day | `eol` (`eol`, or `unmaintained` for retired lines) |
| Past `support`, before `eol` | `support-ending` (`security-only`; no `support` field: `supported` until `eol`) |
| `java` / `corretto` / `temurin` / `openjdk` / `oracle` (`1.6`, `1.7`, `1.8.0_292`, `8u382`, `11.0.20`, `17`, `21`, `25`) | Normalized to canonical Java major cycle (`6`..`25`) via `snapshots/java.json` + vendor overrides (`Resolve`, `ResolveProduct`) |
| Curated frameworks (`tomcat`, `seam`, `struts`, `shindig`, `spring-framework`, `spring-boot`, `jetty`, `jboss-as`, `wildfly`) and their Maven coordinates | Resolved via `frameworks/frameworks.json`; retired lines (`seam`, `shindig`, `struts` 1.x, `jboss-as`) report `eol` + `unmaintained` |
| `swift`, unmapped token, missing cycle | `unknown` |
| Bare major that spans cycles (`python` 3, `tomcat` 8, `java` 1) | `unknown` (ambiguous, never guessed) |
| Range, wildcard, alias, placeholder (`>=17`, `11-17`, `1.8.x`, `${java.version}`) | `unknown` |
| `tomcat` 8.5, `struts` 2.5, `laravel` 10, `jboss-seam` 2.x | `eol` (curated catalog, `ResolveFrameworkEOL` in `framework.go`) |
| `tomcat` 9.0, `laravel` 12, `symfony` 7.4 | `supported` (`ResolveFrameworkEOL` in `framework.go`) |
| Java 7 any build, Java 8 oracle | `eol` (`ResolveJavaEOL` vendor-build table; fallback answers cite `java (oracle)`) |
| Java 8 temurin/corretto, Java 11 corretto | `supported` (`ResolveJavaEOL` vendor-build table) |
| Java 8 unmapped build | `unknown` (`ResolveJavaEOL`: vendor line varies, never guessed) |

Dates are inclusive last days: a cycle is `eol` the day after its eol date,
and `support-ending` the day after its support date.

## Curated entries

`snapshots/java.json` and `frameworks/frameworks.json` carry curated Java vendor
and framework/Maven lifecycle metadata used by `Resolve`, `ResolveProduct`,
`ResolveFramework`, and `ResolveMavenCoordinate`. The companion `framework.go`
tables behind `ResolveFrameworkEOL` and `ResolveJavaEOL` are curated from an
endoflife.date fetch on 2026-12-07, and every `FrameworkAnswer` carries the
source product in `FrameworkAnswer.Source`. For archived JBoss Seam (no
endoflife.date product; last release 2.3.1.Final, 2012), entries are marked
`unmaintained` and resolve `eol`.

## Snapshot refresh

`scripts/refresh-eol-snapshot.sh` re-fetches the eight upstream
endoflife.date product files (`nodejs`, `go`, `python`, `ruby`, `php`, `rust`,
`terraform`, `dotnet`), writes `snapshot_date`, runs the package tests to
validate the fetch, and prints the size for the PR description.
`snapshots/java.json` and `frameworks/frameworks.json` are curated in-repo and
preserved across refreshes. The refresh opens as a normal PR so review sees
the data diff. Query code reads only the vendored files, so offline
deployments behave identically modulo staleness.
