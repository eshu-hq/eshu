# Repositoryidentity

## Purpose

`repositoryidentity` is the single home for canonical repository identity.
Collectors, fact builders, and graph writers all derive the same
`repository:r_<8-hex>` ID and `org/repo` slug from the same remote URL
plus local path inputs. Keeping these derivations in one package prevents
divergence between the ID used to write graph nodes and the ID recorded in
durable facts.

## Where this fits

```mermaid
flowchart LR
  A["internal/collector\ngit_source.go\ngit_fact_builder.go"] --> B["repositoryidentity.MetadataFor"]
  B --> C["Metadata.ID\nMetadata.RepoSlug"]
  C --> D["Postgres facts\nGraph Repository node"]
```

## Ownership boundary

`repositoryidentity` owns remote URL normalization, slug extraction, and
canonical ID hashing for git-style repos. It does not own fact emission,
graph writes, or collection scheduling. Those belong to `internal/collector`
and `internal/projector`. This package imports only `internal/contract/invariant`
(stdlib-only) and has no runtime state.

## Exported surface

- `Metadata` — canonical repository identity value: `ID`, `Name`, `RepoSlug`,
  `RemoteURL`, `LocalPath`, `HasRemote`.
- `MetadataFor(name, localPath, remoteURL string) (Metadata, error)` — resolves
  `localPath` with `filepath.Abs`, normalizes `remoteURL`, derives the slug
  and ID, and returns a fully populated `Metadata`. Returns an error when
  `filepath.Abs` fails or when `CanonicalRepositoryID` cannot produce an ID.
- `NormalizeRemoteURL(remoteURL string) string` — collapses SSH
  (`git@host:org/repo.git`) and HTTPS (`https://host/org/repo`) forms to
  lowercase `https://host/org/repo`. Strips trailing `.git` and trailing
  slashes.
- `NormalizedRemoteKey(raw string) string` — returns a canonical `host/path`
  key for git remote URLs. Handles the same input classes as
  `NormalizeRemoteURL` plus the `git+` prefix (npm-style) and SCP syntax
  with any `user@` prefix. Returns `""` for empty, unparseable, bare-host,
  and garbage-host inputs.
- `RepoSlugFromRemoteURL(remoteURL string) string` — returns the `org/repo`
  path from the normalized HTTPS form. Returns empty string when the URL is
  empty or cannot be parsed.
- `CanonicalRepositoryID(remoteURL, localPath string) (string, error)` —
  hashes the normalized remote URL when present, falls back to `localPath`.
  Returns an error when both are empty. Format: `repository:r_<8-hex-sha1>`.

See `doc.go` for the godoc contract.

## Dependencies

Standard library (`crypto/sha1`, `encoding/hex`, `fmt`, `net/url`,
`path/filepath`, `strings`) plus `go/internal/contract/invariant` for the
canonical-remote-key assertion in `CanonicalRepositoryID`.

## Telemetry

None. Callers record the derived `ID` in their own structured log fields and
fact payloads.

## Gotchas / invariants

- `CanonicalRepositoryID` requires a non-empty `localPath`
  when `remoteURL` is absent. Passing both empty returns an error rather than
  an empty or zero-value ID. A remote-derived identity in `https://` form
  (matched case-insensitively, so an uppercase `HTTPS://` scheme counts)
  must be a valid host/path remote key (`isValidRemoteKey`); bare-host or
  empty-host remotes that `NormalizeRemoteURL` passes through trip the
  `repositoryidentity.canonical_remote_key_valid` invariant (panic in tests,
  log plus `eshu_dp_runtime_invariant_violations_total` in production).
- `NormalizeRemoteURL` (`identity.go:54`) lowercases the host and path, strips
  `.git` suffix, and drops trailing slashes. SSH `git@github.com:org/repo.git`
  and HTTPS `https://github.com/org/repo.git` produce the same canonical URL.
- The hash is SHA-1 truncated to 8 hex characters. It is identity-stable
  across source builds but not cryptographically authoritative.
- `MetadataFor` resolves `localPath` via `filepath.Abs` (`identity.go:28`).
  Callers must pass paths in the form intended to be canonical: no trailing
  slashes, no relative segments.
- The `ID` prefix `repository:r_` is part of the canonical format. Graph
  node MERGE and fact payload consumers expect this exact prefix.

## Related docs

- `docs/public/architecture.md` — pipeline and ownership table
- `go/internal/collector/README.md` — callers that build `Metadata` during
  repository discovery
