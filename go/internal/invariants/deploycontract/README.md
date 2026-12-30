# deploycontract

Non-Go deploy contract tests, evicted from `go/internal/runtime` under
#13636. The package has no production code: every test pins a file outside
the Go tree (Compose YAML, Helm charts, deploy checkout pins, workflow
YAML, Dockerfiles, deployment docs) and fails closed on drift.

## What lives here

- `compose_*_test.go`: Docker Compose defaults, document shape, Neo4j image
  and replay tier, Postgres connection budget, and remote-E2E wiring,
  hosted registration, representative corpus, and scanner SBOM preflight.
- `helm_*_test.go`: chart contract plus component, GCP collector, reducer
  four-plus-one, satellite, scanner, and schema-bootstrap activation
  contracts (seed images, commands, grants, values shape).
- `deploy_checkout_test.go`: deploy checkout root pin (needs
  `ESHU_DEPLOY_CHECKOUT`; fails with the setup instruction when unset).
- `linter_workflow_test.go`: go-core linter workflow and fact-kind
  registry gate contracts.
- `remote_e2e_verifier_test.go`: remote-E2E runtime state verifier script
  contract.
- `scanner_worker_binary_contract_test.go`: scanner-worker and satellite
  binaries built from satellite sources, not in-tree binaries.

## Ownership and operation

- Owners: runtime/deploy reviewers. Test changes that widen a budget or
  pin need a reviewer from the owning deploy area.
- Paths resolve from the repository root passed as an explicit `root`
  argument (`../../../..` from this directory, one deeper than the former
  `go/internal/runtime` home). Prefer the shared `readRepositoryFile`
  helper; do not hard-code new `../..` chains.
- No network in the default run: tests needing a live checkout fail with
  the setup instruction instead of hanging.
- Telemetry: none. These are file-contract tests; the failure message
  names the file and the expected pin.
