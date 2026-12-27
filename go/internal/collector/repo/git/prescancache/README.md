# prescancache

## Purpose

`go/internal/collector/repo/git/prescancache` stores per-file pre-scan results
atomically under `<ReposDir>/.eshu-prescan-cache/<repo-key>.json` so delta
snapshots re-scan only changed files (plus same-directory `.kt`/`.kts` siblings
on Kotlin changes or deletions, and Go Pass 5 package files only when
`InterfaceReturnsDigest` changes) while rebuilding byte-identical `ImportsMap`
and `GoPackageSemanticRoots` in memory.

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

- `SchemaVersion`, `CacheDirName` — cache version (v2) and directory constants.
- `FileStat`, `RepoCache`, `ImportScanResult`, `GoSemanticScanResult` —
  persisted cache record (keyed by schema version, `ScopeID`, repo root,
  `go.mod` digest, `ParserVersion`, and `DiscoveryConfigDigest`) with capped
  SHA-256 file stats, `HasSymlinks`, `DiscoveredPreScanRelPaths`, and
  `GoModRelPaths`.
- `RepoKey`, `CachePath`, `ExtractGoModRelPaths`, `ComputeGoModDigest`,
  `ComputeGoModDigestForRelPaths`, `InterfaceReturnsDigest` — keying and digest
  helpers.
- `NewEmpty`, `Load`, `LoadForDelta`, `LoadForFencedFastPath`, `Save` —
  validation (including strict non-empty `HeadCommitSHA` checks on fenced
  deltas and `HasSymlinks == false` plus `GoModRelPaths` digest verification on
  the warm fenced fast path) and atomic JSON persistence (`CreateTemp` + `Sync`
  + `Rename`).
- `(*RepoCache).SetDiscoveredPreScanAbsPaths`,
  `(*RepoCache).UpdateDiscoveredPreScanRelPaths`,
  `(*RepoCache).DiscoveredPreScanAbsPaths`, `(*RepoCache).EvictDeleted` —
  incremental path-set maintenance and deletion eviction.
- `RunImportPreScan`, `RecordDerivedImports`, `BuildImportsMap` — full,
  unfenced (stat + capped SHA-256 mtime-drift healing), and warm fenced
  fast-path (zero `O(N)` `os.Stat` loop) import-map pre-scan with `.kt`/`.kts`
  sibling invalidation on changes or deletions and parse-derived language
  support.
- `RunGoSemanticPreScan` — full, unfenced, and fenced fast-path Go Pass 1 +
  Pass 5 semantic pre-scan gated by per-package `InterfaceReturnsDigest`.

## Verification

```bash
cd go && go test -race -count=1 ./internal/collector/repo/git/prescancache/...
```
