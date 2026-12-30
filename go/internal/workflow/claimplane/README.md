# claimplane

HTTP claim-plane RPC clients for the workflow control plane, extracted from
`go/internal/workflow` under #13636. The package owns transport only: leases,
fencing, and durable mutation stay in the control plane and storage.

## What lives here

- `claim_plane_client.go`: claim-next/heartbeat/release lifecycle.
- `claim_plane_commit_facts.go`: bounded fact-byte delivery with idempotency
  keys and planned-ID checks.
- `claim_plane_read_client.go`: coordinator status snapshot reads.
- `claim_plane_control_client.go`: coordinator control calls.
- `claim_plane_observe.go`: outcome reporting per protocol result.
- `claim_plane_wire.go`: construction from environment and shared wiring.
- `claim_redaction.go`: redaction of credential and tenant material from
  logged payloads; error-code classification lives beside the client.

## Ownership and operation

- Owners: workflow control-plane reviewers.
- Callers pass explicit base URLs and `http.Client` values; there is no
  global or default client.
- Retry on retryable error codes, fail closed on the rest. Never log raw
  claim payloads; redaction is part of the contract, not a helper.
- Telemetry: observe reporting carries per-outcome counts; keep new RPCs
  behind the same report path.
