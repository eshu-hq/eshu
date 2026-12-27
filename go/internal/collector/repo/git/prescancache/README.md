# prescancache

## Purpose

`go/internal/collector/repo/git/prescancache` stores per-file pre-scan results
atomically under `<ReposDir>/.eshu-prescan-cache/<repo-key>.json` so delta
snapshots re-scan only changed files (plus Kotlin package siblings on `.kt`
changes and Go Pass 5 package files only when `InterfaceReturnsDigest` changes)
while rebuilding byte-identical `ImportsMap` and `GoPackageSemanticRoots` in
memory.

## Where this fits

```
sync -> discover -> pre-scan -> parse -> emit facts -> enqueue -> reducer -> projection
                       ^
                 this package
```

`git` (`snapshot_native.go`) calls into this leaf package during repository
snapshotting. This package delegates actual parsing and aggregation back to
`go/internal/parser` and never imports `git`.

## Exported surface

- `SchemaVersion`, `CacheDirName` — cache version and directory constants.
- `RepoCache`, `ImportScanResult`, `GoSemanticScanResult` — persisted cache
  record (keyed by schema version, repo root, `go.mod` digest, and
  `ParserVersion`) and incremental pre-scan outputs.
- `RepoKey`, `CachePath`, `ComputeGoModDigest`, `InterfaceReturnsDigest` —
  keying and digest helpers.
- `Load`, `Save` — atomic JSON persistence (`CreateTemp` + `Sync` + `Rename`).
- `RunImportPreScan`, `RecordDerivedImports`, `BuildImportsMap` — full and
  incremental import-map pre-scan with Kotlin sibling invalidation and
  parse-derived language support.
- `RunGoSemanticPreScan` — full and incremental Go Pass 1 + Pass 5 semantic
  pre-scan gated by per-package `InterfaceReturnsDigest`.

## Verification

```bash
cd go && go test -race -count=1 ./internal/collector/repo/git/prescancache/...
```
