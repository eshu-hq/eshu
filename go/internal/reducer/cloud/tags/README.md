# internal/reducer/cloud/tags

`reducer/cloud/tags` owns canonical stack/service tag key normalization and
per-cloud-intent-scope 1:1 bipartite matching (`NormalizeTagKey`,
`NormalizeCanonicalTags`, `MatchStateToCloudByTags`) used by Terraform state
to cloud resource tag correlation.

## Purpose

Normalize raw Terraform state and cloud resource tags into a closed canonical
key vocabulary (`terraform_stack`, `workspace`, `terraform_workspace`,
`service`, `environment`) and compute unambiguous 1:1 candidate correlations
(`TAG_CORRELATED_WITH`) within one cloud intent scope.

## Ownership boundary

- Owns: canonical tag key normalization and per-cloud-intent-scope 1:1
  bipartite matching (`matcher.go`).
- Uniqueness & account boundary: `MatchStateToCloudByTags` enforces strict 1:1
  bipartite uniqueness per reducer batch (one active cloud intent scope against
  candidate active state scopes). Because `terraform_state_resource` facts
  withhold standalone `account_id`, any canonical tag collision across multiple
  state stacks or multiple cloud targets within a batch fails closed via
  `AmbiguousRefused`, while separate AWS account/region intent scopes run
  independently.
- Does not read or write Postgres or the graph. Callers
  (`go/internal/reducer/cloud/tfstate`) supply candidate slices and materialize
  any returned matches.

## Exported surface

The godoc contract is in `doc.go`.

- Constants: `ProvenanceTierTagCandidate`, `ResolutionModeTagExact`,
  `ResolutionModeTagMultiKey`, `MatchCardinalityUnique`, `ConfidenceTagExact`,
  `ConfidenceTagMultiKey`.
- Types: `StateTagCandidate`, `CloudTagCandidate`, `TagCorrelationMatch`,
  `TagMatchResult`.
- Functions:
  - `NormalizeTagKey` — maps raw tag key spellings onto canonical keys.
  - `NormalizeCanonicalTags` — normalizes a raw tag map into canonical key/value
    pairs, dropping conflicting case-variant keys fail-closed and ignoring
    redacted markers.
  - `MatchStateToCloudByTags` — enforces strict per-cloud-intent-scope 1:1
    bipartite matching over symmetric canonical distinguishing keysets
    (`confidence < 0.80`), refusing ambiguous or partial-key pairs.

## Dependencies

- `go/internal/security/redact` — redacted-value detection so placeholder markers never
  act as correlation keys.

## Telemetry

The package does not emit metrics or spans. Callers record telemetry from
`TagMatchResult.MatchedUnambiguous` and `TagMatchResult.AmbiguousRefused`.

## Gotchas / invariants

- **Candidate confidence stays below exact ARN truth** — `ConfidenceTagExact`
  (`0.65`) and `ConfidenceTagMultiKey` (`0.75`) are bounded below `0.80`;
  tag matches never claim exact ARN `APPLIED_AS` provenance.
- **Conflicting case-variant keys fail closed** — if a single resource carries
  two case variants of the same canonical key with different values, both are
  dropped rather than picking an arbitrary winner.
- **Symmetric distinguishing keys only** — `environment` alone is not an
  identifying key; a match requires at least one distinguishing key
  (`service`, `terraform_stack`, `terraform_workspace`, or `workspace`) and
  fails closed on any ambiguity.

## Related docs

- `docs/public/architecture.md`
- `go/internal/reducer/README.md`
