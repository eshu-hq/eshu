# Remote Claim Client

## Purpose

This package is the remote claimed-service client seam for the
extension-host extraction (`eshu-hq/eshu#8877`, `#9381`). It speaks the
`workflow.v1` protocol table from `eshu-hq/eshu-workflow`: claim via
`ClaimNext`, commit via `ValidateAndPinClaimForCommit` plus the
claim-lifecycle operations, and live producer-grant re-read via a
`GrantReader`. `go/cmd/collector-component-extension/cutover.go` imports
it behind the default-off `ESHU_EXTENSIONHOST_CUTOVER_ENABLED` gate.

## Ownership boundary

This package owns the HTTP claim/commit client, the default-off
`Cutover` gate, and the grant-authority check under a construction-time
holder identity. It explicitly does not own fact commit (core-owned
ingestion stays core-side), grant issuance or storage, claim dispatch,
or the extension runner. `go/cmd/collector-component-extension/cutover.go`
imports this package directly behind the default-off
`ESHU_EXTENSIONHOST_CUTOVER_ENABLED` gate: when disabled, the in-tree
`ClaimedService` and registry `LiveGrants` path remains unchanged; when
enabled, `buildRemoteCutover` binds `Client` behind `Cutover` and
`service.go` routes live-grant re-read (`cutover.ReadLiveGrants`) through
it, while enabled claim and commit-fence traffic runs on
`go/internal/collector/claim/store` (`claimStore.Store` and
`claimStore.Pinner`). `Cutover`'s grant-decision operations are exercised by
`go/cmd/collector-component-extension` tests; its claim and commit
operations are exercised by this package's `wiring_test.go`.

## Exported surface

- `Config`, `NewClient`, `Client` — seam construction and the claim,
  commit, and grant operations
- `ClaimNext`, `Heartbeat`, `Complete`, `Release`, `FailRetryable`,
  `FailTerminal`, `PinForCommit` — protocol operations
- `GrantReader`, `RegistryGrantReader`, `ReadLiveGrants`,
  `AuthorizeEmission`, `VerifyWiring`, `DeclaredEmission` — live-grant
  re-read and single-holder authority
- `Observer`, `Decision`, `DecisionStage`, `StageWiring`,
  `StageEmission` — grant-decision observation (never changes outcomes)
- `CallError`, `PacedError`, `DenyError` — typed failures: stale fence,
  pacing deferral, and grant denial
- `DefaultMaxResponseBytes`, `CodeResponseTooLarge` — response bound
- `CutoverConfig`, `Cutover`, `NewCutover`, `ErrCutoverDisabled` —
  default-off cutover gate (Box 1, `#9381`): flag-on routes claim,
  commit, and live-grant re-read through the Client; flag-off keeps the
  in-tree path with no wire, grant-read, or observer side effects

See `doc.go` for the full godoc contract.

## Dependencies

- `github.com/eshu-hq/eshu-workflow/workflowv1` — merged protocol table
  (pinned at `v0.2.0` in `go/go.mod`); tests also import
  `github.com/eshu-hq/eshu-workflow/server` for the contract proof, with a
  stubbed storage interface (no database)
- `go/internal/component` — `ProducerGrant`, `EvaluateEmission`,
  `ClassifyEmission`, deny reasons (single authority implementation,
  reused not reimplemented)

## Telemetry

This package emits no metrics, spans, or logs directly.

Grant-decision observation is exposed through `Observer`, which
`go/cmd/collector-component-extension/cutover.go` adapts to the worker's
`component.GrantObserver` when `ESHU_EXTENSIONHOST_CUTOVER_ENABLED` is
enabled. Today `Observer` callbacks fire only from `VerifyWiring` and
`AuthorizeEmission` (exercised in `go/cmd/collector-component-extension`
tests); `service.go` calls `cutover.ReadLiveGrants` (which does not
invoke `Observer`), so production grant decisions continue to surface
through `extensionhost.Source`'s `GrantObserver`.

When the Box 1 cutover gate (`wiring.go`, `#9381`) is off, every plane
operation reports `ErrCutoverDisabled` with no wire, grant-read, or
observer side effects; when enabled, it delegates to the `Client` proven
above.

## Gotchas / invariants

- Holder identity is fixed at construction. `AuthorizeEmission` takes no
  producer argument by design: a tampered server response cannot reassign
  the holder.
- Every response body is strictly decoded (unknown fields and trailing
  data rejected) and every grant-bearing response is validated before
  use. A lifecycle operation (heartbeat, complete, release, fail) succeeds
  only on the exact `{"ok":true}` acknowledgement the pinned server writes;
  an empty body, `ok:false`, an unknown field, or trailing data fails
  closed. `contract_test.go` runs the Client against the pinned
  `eshu-workflow/server` handler so these shapes come from the satellite,
  not from the test fake.
- An issued grant must match the requested selector (claim id, owner id,
  collector kind, collector instance id); a mismatch fails closed.
- A 429 `paced` answer without `retry_after_seconds` yields a zero
  `PacedError.RetryAfter` (the field is optional in the table). The caller
  applies its own backoff floor.
- The default clock reads the wall clock on every call, so an expired grant
  denies even when `Config.Clock` is nil.
- The merged table declares no `CheckClaimPacing` response body and no
  empty-queue signal: pacing consults stay out of the seam (paced flow is
  covered via `ClaimNext` deferrals and 429s), and `ClaimNext` maps 404
  `not_found` to the empty-queue signal. Both are recorded cutover gaps.
- The bearer token travels as an `Authorization` header only and is
  scrubbed from every surfaced error, including hostile-server echoes.
- Errors carry identifiers and short reasons only, bounded to 512 bytes on
  a rune boundary after the bearer is scrubbed (scrub first, then bound).
  This covers the pin-refusal text and the pacing domain in `PacedError`.
  Never add payloads, bodies, paths, or credentials.

## Related docs

- `replay_test.go` (replayed #8877 hostile-input mapping table)
- `go/internal/collector/extensionhost/README.md` (host contract)
- `docs/public/reference/local-testing.md` (gate source of truth)
