# Environment Alias Contract

## Purpose

Centralizes environment naming across the Eshu platform. Before this package,
environment tokens, aliases, and normalization rules were duplicated across
three reducer/query locations with inconsistent case handling.

## Ownership boundary

Owns the canonical environment-alias table, the single normalization rule,
the known-token set for artifact-path detection, and the closed evidence-class
and state vocabularies. Does not own fact emission, environment admission, or
the USES edge exact-join (documented follow-on).

## Exported surface

- `Normalize(raw string) string` — trim + lowercase, the platform normalization rule.
- `Canonical(raw string) string` — normalize + alias-map; unknown values pass through normalized.
- `IsKnownToken(token string) bool` — 12-token union for artifact-path detection.
- `EvidenceClass` — closed typed string for evidence provenance classes.
- `State` — closed typed string for environment binding states.
- `NamespaceLabelKeys` / `FromNamespaceLabels(labels)` — the Kubernetes
  namespace label keys checked for an environment declaration, and the
  decision for one label set. Shared by the namespace-environment reducer and
  the topology `BINDS_LIVE_WORKLOAD` bridge so both read the same binding.
- `FromPath(relativePath string) string` — the canonical environment a
  repository-relative path declares through an `overlays/<env>/`,
  `environments/<env>/`, or `envs/<env>/` directory, or `""`. The IaC and
  GitOps parsers use it to set `environment` on their entity rows.

See `doc.go` for the full godoc contract.

## Dependencies

No internal Eshu dependencies. Standard library only (`fmt`,
`path/filepath`, `strings`).

## Gotchas / invariants

- Unknown values pass through normalized — never rejected, never invented.
- The alias table maps only production→prod, staging→stage, development→dev.
- `IsKnownToken` is case-sensitive (callers must normalize first).
- The package is a pure data contract; it does not read config, files, or
  the network.
- `FromPath` takes the directory name as the evidence. It is not gated by
  `IsKnownToken`, so `overlays/platform-qa/` and `overlays/retail-qa/` stay two
  environments and neither becomes `qa`; only the alias table folds
  (`overlays/production/` is `prod`).
- `FromPath` answers `""` instead of choosing when a path has no marker
  directory, when the segment after the marker is the file itself
  (`environments/values.yaml`), or when two markers name different
  environments (`environments/prod/k8s/overlays/us-east-1/`).
- `FromPath` must be given a path relative to the repository root. The
  directories above a checkout are the operator's choice, not the author's,
  and would otherwise label every entity in a clone kept under
  `.../environments/prod/`. The singular `env/` is not a marker: it is also
  the usual name of a Python virtualenv.

## Related docs

`docs/public/reference/environment-alias-contract.md` — the full contract doc.

## Telemetry

Pure string functions with no new I/O. All consumers surface their environment results through existing pipeline signals (reducer execution counters, query handler spans, HTTP route attribution).
