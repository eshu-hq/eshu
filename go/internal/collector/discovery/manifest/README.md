# fsmanifest

## Purpose

`go/internal/collector/discovery/manifest` persists per-repository filesystem
manifests (`<ReposDir>/.eshu-fs-manifest.v2/<repo-key>.json`) and performs
stat-first file diffing so single-file edits in filesystem mode avoid full
workspace wipes and full-repository re-parses.

## Where this fits

```
sync -> discover -> parse -> emit facts -> enqueue -> reducer -> projection -> query
 ^
this package
```

Both `githost/fscopy` (the pure-Go satellite host path) and `repo/git` call
into this leaf package during filesystem synchronization. This package uses
only the Go standard library and never imports `internal/parser` or other
repository packages.

## Exported surface

- `SchemaVersion`, `ManifestDirName`, `DiscoveredReposFileName`,
  `LegacyFixtureManifestName`, `FallbackTouchRatio` — manifest layout and
  threshold constants.
- `RepoManifest`, `FileEntry`, `ObservedFile`, `DiffOptions`, `DiffResult` —
  persistent manifest schema and stat-first diff contracts.
- `RepoKey`, `ManifestPath`, `LoadRepoManifest`, `SaveRepoManifest`,
  `RemoveLegacyFixtureManifest` — atomic per-repo manifest persistence and
  legacy `.eshu-fixture-manifest` cleanup.
- `UpdateDiscoveredReposDigest` — shard-0 pre-shard repository membership
  digest tracking (`.eshu-fs-discovered-repos.v2.json`).
- `ComputeIgnoreDigest`, `HashFileSHA256`, `DiffObservedFiles` — stat-first
  change detection with mtime-only refresh and 50% full-sync fallback.
- `RemoveStaleRepoDirs`, `PruneEmptyParentDirs` — incremental managed-workspace
  cleanup without wiping unchanged repositories.

## Verification

```bash
cd go && go test -race -count=1 ./internal/collector/discovery/manifest/...
```
