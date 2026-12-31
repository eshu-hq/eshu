# Correlation Pack Contract Validator

## Purpose

`go/tools/internal/correlation/pack/contract` is the shared build-time static
validator for `correlation-pack/v1` YAML/JSON rule packs. It is consumed by
`go/tools/cmd/fact-kind-registry`, `go/tools/internal/payloadusage`, and
`go/tools/internal/replaycoverage` so every contract gate evaluates packs with
one set of rules.

## Ownership boundary

- Owns: canonical pack discovery (`DiscoverPacks`, `DefaultPacksDir`),
  fact-kind/schema-version checks, JSON Schema payload field path resolution,
  graph label / complete identity-key-group / edge-type / truth-ceiling
  validation, and retractable node-label / edge-type extraction.
- Does not own: pack decoding or structural bounds (`go/internal/correlation/pack`),
  runtime evaluation (`go/internal/correlation/pack/evaluator`), or generated
  registry output rendering (`go/tools/cmd/fact-kind-registry`).

## Exported surface

- `DefaultPacksDir(repoRoot)` — canonical repo path for first-party bundled packs
  (`go/internal/correlation/pack/bundled`).
- `DiscoverPacks(repoRoot, packsDir)` — recursively loads, strictly decodes,
  and deduplicates `correlation-pack/v1` files.
- `FactKindInfo`, `RegistryFromFacts()`, `LoadRegistryYAML(path)`.
- `ValidatePacks(packs, opts)` — runs registry, JSON Schema field path, graph
  schema, and truth-ceiling checks, returning sorted `[]Violation`.
- `RetractableSurfaces(packs)` — sorted, deduplicated node labels and edge types
  emitted by packs.

## Dependencies

`go/internal/correlation/pack`, `go/internal/facts`, `go/internal/graph`,
`go/internal/graph/edgetype`, `golang.org/x/mod/semver`, and `gopkg.in/yaml.v3`.

## Telemetry

None. This is a static CI/build-time validator under `go/tools/`.

## Gotchas / invariants

- Identity-key validation checks exact set equality against ONE complete key
  group returned by `graph.IdentityKeyGroupsForLabel(label)`, never a partial
  subset or cross-group mix.
- `optional_semantic` inputs cap the pack's effective truth ceiling at
  `partial` (`pack.TruthLevelPartial`), below `pack.CoreTruthCeiling` (`derived`).
- Any `attributes.<path>` read against a fact kind with no registered
  `payload_schema` fails closed rather than skipping validation.
