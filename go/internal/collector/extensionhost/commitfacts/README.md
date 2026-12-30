# commitfacts

Extension-host HTTP layer that commits claimed facts to the claim plane,
extracted from `go/internal/collector/extensionhost` under #13636.

## What lives here

- `commit_claim_facts_handler.go`: validates bounded result bytes, planned
  IDs, fenced committers, and scope mirroring before delivering facts.
- `commit_claim_facts_router.go`: binds the handler to the protocol route
  table.
- `commit_claim_facts_admission.go`, `commit_claim_facts_errors.go`: which
  generations may commit, and closed error classification.
- `claim_plane_dial.go`: one shared HTTP client per claim-plane base URL.
- Mirror fixtures (`commit_test_fixtures_test.go`) pin the scope and
  freshness contracts against the parent package: if the parent's mapping
  changes, update the mirrors here in the same change.

## Ownership and operation

- Owners: extension-host reviewers.
- The parent package owns the `Source` lifecycle; the claim plane owns
  fencing and storage. Do not add collection, scheduling, or durable claim
  state here.
- Handler bounds stay under proxy timeouts; the bounds and fence-equality
  tests pin them.
- Telemetry: none in this package. Commit outcomes surface through the
  parent `Source` instruments.
