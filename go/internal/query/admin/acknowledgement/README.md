# Collector terminal failure acknowledgement

The operator acknowledgement of a collector terminal failure (issue #8830):
`POST /api/v0/admin/collector-failures/acknowledge` marks one failure on one
collector instance and scope as known and expected, and
`POST /api/v0/admin/collector-failures/acknowledgements/query` is the admin-only
read that returns the operator's reason, and `POST /api/v0/admin/collector-failures/query`
is the admin-only discovery read that lists the failed scopes of one instance.

## Ownership

This leaf owns the request contract only:

- `handler.go` - the `Handler`, route `Mount`, request validation, the admin
  (all-scopes) authorization gate, the replay idempotency ledger claim, the
  200/400/403/404/409/422/500/503 answers, the outcome counter, and the
  governance audit events. The two read routes
  (`acknowledgements/query`, `collector-failures/query`) delegate to
  `apilib/admin` (`ServeAcknowledgementsQueryGated`,
  `ServeCollectorFailuresQueryGated`) so the external api serves the same
  bytes; the handler supplies the all-scopes gate and the span record of a
  store fault (`markStoreFault`, via `tracing.ServerFailureEnvelope`).
- `refusals.go` - the 404, 422, and 500 answers for a store refusal, including
  the consumed-key text a refusal after the ledger claim carries.
- `outcome.go` - the encoding of a recorded acknowledgement in the ledger's
  outcome list, and the 200 body.
- `admission.go` - the versioned `TerminalFailureAdmission` port,
  `TerminalFailureAdmissionContractVersion`, and the core-store
  compile-time assertion.
- `terminal_failure_read_admission.go` - the versioned #9669 D1
  `TerminalFailureReadAdmission` read port (D3 consumer),
  `TerminalFailureReadAdmissionContractVersion`, and the core-store
  compile-time assertion. The same two methods are the apilib
  `TerminalFailureReadStore` port the read handlers serve through.

The acknowledgement table (migration 231), `TerminalFailureAckStore`, and the
status read that consumes the rows live in `go/internal/storage/postgres`
(`collector_terminal_failure_ack.go`, `workflow_terminal_failure_status.go`).
This leaf never writes SQL. It is constructed from the API writer in
`go/cmd/eshu-local-api/wiring_router.go` and mounted through the query `APIRouter`. It is a
leaf, not a route in package `admin`, because the admin tree's rule is one leaf per
route family; it follows the replay/reopen contract by using the admin Store's
ledger methods.

`MountAcknowledge` registers only the acknowledge write behind
`admin.RequireSharedPrincipal` for a host that does not run core's
middleware route policy: no auth context answers 503 and any principal
other than the shared all-scopes one answers 403, before the body is read
or anything is audited. The two reads stay on `Mount`, which stays
unguarded for core; never mount both on one mux.

## Behavior

The caller names `collector_kind`, `instance_id`, `scope_id`, a `reason` of at
most 512 characters, and an `idempotency_key`. Every expected refusal happens before the ledger claim, so it leaves the
key unconsumed: an unknown, mismatched, or inactive instance (404), a scope with no
unresolved failure inside the instance's window (422
`ack_refused_no_terminal_failure`). The exceptions are concurrent changes that
land between the pre-claim resolve and the acknowledgement transaction: the
re-resolve inside the transaction can then refuse with the same 422 (a
resolution landed) or with a 404 (the instance was disabled or deactivated).
Either way the key is consumed (the ledger row stays in progress), and a retry
with the same key answers 409 until either a fresh key is used or the 1h
claim-time CAS expiry (`admin.DefaultInProgressExpiry`) elapses and a
same-fingerprint retry atomically reclaims the stale `in_progress` row
(#11765), as in the reopen and replay ledger contract. The 422 `detail` says
which case applied; the post-claim
404 body keeps its `error` and `detail` and adds `key_consumed` and `key_detail`.
The same key and
target replays the stored outcome (`status` duplicate); the same key with another
target answers 409. A scoped token gets 403; unauthenticated dev mode stays open.

`collector-failures/query` takes `collector_kind` and `instance_id` (both required),
`limit` (scopes per page, default 100, at most 500), and `cursor`. It lists the
newest unresolved failure per scope and acknowledged state inside the instance's
window, built by the store from the same predicates the status read uses, so what
it lists is what status counts and every listed unacknowledged scope is
acknowledgeable. No status surface carries a scope id; it names an org,
repository, or account, and the status payloads reach callers outside the admin
gate. It returns bounded tokens only (never a failure message or the reason) and
writes no audit event.

An acknowledged instance reads promotion `partial`, never healthy or failed,
and health at least `partial` (a stale source or another scope's degraded
failure keeps the higher health), with the
failure kept as a separate `acknowledged_failure` object. A completed work item
on the scope, or a failure of another raw class, reports the failure again with
no further write. See
`docs/public/reference/http-api/collector-terminal-failure.md`.

## Telemetry and audit

- Counter `eshu_dp_collector_terminal_failure_acknowledgements_total{outcome}`:
  `acknowledged`, `duplicate`, `refused`. A server fault, a malformed body, an
  unconfigured service, and a key still in progress are not counted; they are
  on the request span, and a store fault also records the audit event
  `ack_failed`.
- Shared counter `eshu_dp_admin_replay_ledger_outcomes_total{operation="acknowledge",outcome}`:
  `claimed`, `duplicate`, `in_progress`, `key_reuse`, `expired_reclaimed`
  (#11779, #11765).
- Shared gauge `eshu_dp_admin_replay_ledger_stranded_in_progress`: updated
  opportunistically on claim to report stale `in_progress` ledger rows older
  than the 1h claim-time expiry (#11765).
- INFO log `collector terminal failure acknowledged` with the bounded kind,
  instance, and class.
- WARN log `admin_recovery.idempotency_claim_reclaimed` when a same-fingerprint
  retry atomically reclaims a stale `in_progress` claim (carries only bounded
  operation, route, correlation id, and `expiry_seconds`; #11765).
- One `admin_recovery_action` governance audit event per decision with a bounded
  reason code (`ack_recorded`, `ack_idempotent_replay`,
  `ack_idempotency_claim_reclaimed`, `ack_refused_*`,
  `ack_idempotency_key_reused`, `ack_failed`) and the hashed actor. The
  operator's reason text is never put in the audit event.
- Gauge `eshu_runtime_coordinator_collector_terminal_failure_acknowledged_instances`
  counts instances with an acknowledged failure by kind and class on the status
  scrape.
