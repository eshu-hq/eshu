# claimplane

HTTP claim-plane RPC clients for the workflow control plane
(`go/internal/workflow`). The package owns transport only: leases,
fencing, and durable mutation stay in the control plane and storage.

## What lives here

- `claim_plane_client.go`: claim-next/heartbeat/release lifecycle and
  `ClaimPlaneErrorCode` (returns the decoded `workflow.v1` envelope code, or
  `""` for transport, decode, and non-envelope errors).
- `claim_plane_commit_facts.go`: bounded fact-byte delivery with planned-ID
  checks and an idempotency key carried for wire symmetry (the generation is
  the retry key).
- `claim_plane_read_client.go`: run/status/completeness reads,
  `ReportRunProgress`, `ParseClaimPlaneURL`, and `NewClaimPlaneClientFromEnv`.
- `claim_plane_control_client.go`: coordinator control calls.
- `claim_plane_observe.go`: closed `ClaimPlaneOutcome` classification set and
  per-outcome duration/count observation hooks.
- `claim_plane_wire.go`: claim-path wire JSON structs and validated enum/type
  converters.
- `claim_redaction.go`: validates `ClaimMutation.FailureOperation` as a
  bounded `[a-z0-9_]` token (`<= 64` chars) to keep error-operation labels
  low-cardinality (does not perform payload logging redaction).

## Ownership and operation

- Owners: workflow control-plane reviewers.
- Callers pass explicit base URLs and `http.Client` values; there is no
  global or default client.
- Callers inspect `ClaimPlaneErrorCode` (and `errors.Is` on
  `workflow.ErrClaimRejected` / `workflow.ErrRunNotFound`) to classify retries
  and fail closed on the rest; `ClaimPlaneOutcome` is delivered solely to the
  optional `Observe` telemetry callback for metrics and is not returned to
  callers.
- Telemetry: observe reporting carries per-outcome counts; keep new RPCs
  behind the same report path.
