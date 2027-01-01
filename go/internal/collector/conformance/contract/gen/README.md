# contract-gen

## Purpose
Reads `specs/collector_fact_contract.v1.yaml` and emits
`go/internal/collector/conformance/contract/data.go`. Pass `-from-registry` to
generate that YAML from `specs/fact-kind-registry.v1.yaml`. Pass `-check` to
verify the committed output is current without writing.

## Usage
```bash
# Write mode (regenerate from spec):
scripts/generate-contracttest.sh

# Check mode (verify no drift):
scripts/verify-contracttest.sh
```

## Ownership boundary
This command owns the YAML-to-Go contract code generation. It does not own the
contract types (`CollectorContract`, `FactKindShape`) — those are defined in the parent
`contract` package. It does not own the YAML spec — that is owned by Epic A
 and governed by the collector contract spec process.

## Invariants
- Generated output is committed to the repo.
- `-check` mode must exit non-zero when the committed output does not match
  what the generator would produce from the current spec.
- The generator must produce deterministic output (same spec → same bytes).
- No runtime imports (database, HTTP, queue, graph).

## Dependencies
- `gopkg.in/yaml.v3` — YAML spec parsing.
- Parent `contract` package — contract types are consumed by generated code.

## Related docs
- `specs/fact-kind-registry.v1.yaml` — source of truth for fact kinds.
- `specs/collector_fact_contract.v1.yaml` — generated collector contract.
- `go/internal/collector/conformance/contract/README.md` — parent package docs.
