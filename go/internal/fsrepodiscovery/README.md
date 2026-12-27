# Filesystem Repository Discovery

## Purpose

`fsrepodiscovery` provides the pure-stdlib filesystem workspace walker that
discovers repository identifiers under a local directory root. Both
`internal/cli/localsupervisor` (which counts expected projectors for deferred
content-search index readiness) and `internal/collector/githost` (which
discovers repositories in filesystem source mode) share this single walker so
their repository counts and identifiers stay in lockstep without coupling
`localsupervisor` to `internal/collector`.

## Ownership boundary

This package owns filesystem `.git`-priority repository root discovery and
`.git` marker detection. It does not own Git CLI execution, remote host APIs,
repository selection rules, snapshot construction, or workspace supervision.

## Exported surface

- `DiscoverRepositoryIDs(filesystemRoot string) ([]string, error)` — discovers
  sorted, slash-normalized relative repository IDs under `filesystemRoot` (or
  `[]string{"."}` when `filesystemRoot` itself is the sole repository).
- `HasGitMarker(dir string) bool` — reports whether `dir` contains a `.git`
  directory, regular file, or symlink marker.

See `doc.go` for the full godoc contract.

## Dependencies

Go standard library only (`fmt`, `os`, `path/filepath`, `sort`, `strings`).
Zero internal Eshu or third-party module imports.

## Telemetry

None. This is a pure synchronous filesystem helper; callers own logging and
metrics.

## Gotchas / invariants

- **Stdlib-only leaf package.** Never import `internal/collector`,
  `internal/parser`, or third-party libraries here; pure-Go CLI packages depend
  on this package to remain decoupled from collectors and CGO.
- **Hidden dot-directories are pruned.** Subdirectories beginning with `.` are
  skipped during descent so local tool state (such as `.eshu` or `.state`)
  never registers as a repository.
- **`.git` priority preserves group directories.** A parent directory holding
  visible files (such as a `README.md`) alongside git-backed child repositories
  yields the git-backed children rather than collapsing the parent to a single
  repository.
- **Symlinked roots are canonicalized.** `filepath.EvalSymlinks` resolves the
  workspace root before walking so relative path computation stays consistent
  on platforms with symlinked temp directories (such as `/var` -> `/private/var`
  on macOS).

## Related docs

- `go/internal/cli/localsupervisor/README.md`
- `go/internal/collector/githost/README.md`
