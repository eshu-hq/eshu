# coreserve v0.3.0 surface

Moved out of [README.md](README.md) to keep that file under 500 lines.

## v0.3.0 (tagged)

`go/coreserve/v0.3.0` is the annotated tag on merge commit `945e87d9266c`
(eshu-hq/eshu#11832). v0.3.0 adds 46 names (63 in the v0.2.0 tag, 109
there) and changes no v0.2.0 name or signature.

- `postgres.go`: `NewBoundedConnector`, a one-line forwarder over core's
  bounded Postgres connector (`go/internal/storage/postgres/boundederr`),
  the wrapper core's writer pool uses. Pass it a pgx stdlib connector and
  hand the result to `sql.OpenDB`: each driver failure reaches the caller
  as one fixed text per failure class (no user, database, or host), and
  the driver error stays behind `Unwrap` for `errors.Is` and `errors.As`.
  A nil logger uses `slog.Default`. The caller owns DSN parsing and pool
  sizing. The pool emits core's existing `postgres.store.error` record
  once per bounded failure on that logger, except a caller-canceled
  request, which logs nothing. The record's level and detail are those of
  `go/internal/storage/postgres/boundederr` at the pinned parent commit
  (its `README.md` there). `github.com/jackc/pgx/v5` is
  a direct require because the tests drive the real pgx connector.
- `mutation.go`: the admin mutation foundation over
  `go/internal/core/admin/mutation`. Types `AdminMutationDeps`,
  `AdminMutationGrant` (its `Statement` method renders one GRANT and runs
  no SQL), `AdminMutationPrivilege`, `AdminMutationObjectKind`,
  `AdminMutationOperation`, `AdminMutationOperationID`; the privilege and
  object-kind constants; `AdminMutationOperations`;
  `GovernanceAuditAppendGrants`; and four operations, each an operation
  ID constant plus a mount that registers core's own route on the
  caller's mux behind core's shared-principal guard. In registry order:

  | Operation ID constant | Mount | Route | Manifest rows |
  | --- | --- | --- | --- |
  | `AdminMutationWorkflowRetireUnclaimed` | `MountAdminWorkflowRetireUnclaimed` | POST /api/v0/admin/workflow-retire-unclaimed (eshu-hq/eshu-api#336) | 7 |
  | `AdminMutationCollectorFailuresAcknowledge` | `MountAdminCollectorFailuresAcknowledge` | POST /api/v0/admin/collector-failures/acknowledge (#320) | 9 |
  | `AdminMutationReplay` | `MountAdminReplay` | POST /api/v0/admin/replay (#331) | 8 |
  | `AdminMutationReopen` | `MountAdminReopen` | POST /api/v0/admin/reopen (#330) | 12 |

  Every mount refuses a nil mux and registers nothing, answers 503 when
  the request carries no auth context, answers 405 to other methods, and
  panics in `http.ServeMux` when mounted twice on one mux; all four fit
  on one mux. With a nil `DB` a shared principal gets 503 ("collector
  terminal failure acknowledgement is not configured" from acknowledge,
  "admin store not configured" from the others). Replay and reopen share
  the `admin_replay_requests` idempotency ledger: a key one of them used
  answers 409 on the other.
- `reader.go`: `NewCollectorFailureReader`, core's read-only store behind
  the two collector-failure reads (#321, #322), returned as apilib's
  `TerminalFailureReadStore`, and `CollectorFailureReadGrants`, the
  four-row SELECT-only manifest of its role (never `actor_id_hash`). The
  store carries core's bounded failure-class vocabulary, so a host keeps
  no copy of it, and it cannot acknowledge. A nil pool returns a literal
  nil, so apilib's nil-store 503 applies. The host owns any standby
  check. No ack-store constructor is exported: the acknowledge mount
  builds its store and ledger from `AdminMutationDeps.DB`.
- `probe.go`: `ProbeAdminMutationSchema`, `AdminMutationSchemaProbeGrants`,
  `AdminMutationSchemaReport`, `AdminMutationSchemaFinding`,
  `AdminMutationSchemaVerdict`, `AdminMutationSchemaFindingKind`, their
  constants, and `ErrAdminMutationSchemaProbeInput` (core's own error
  value, so `errors.Is` matches either name). The probe compares the
  database with the migrations embedded at the pinned parent commit: a
  database bootstrapped by a newer core probes unknown, and one behind
  the pin probes incompatible.
- `auth.go`: `ContextWithSharedAuthContext` and `AuthContextFromContext`.
  `ContextWithSharedAuthContext` grants the all-scope shared admin
  principal and checks nothing: the host must authenticate the shared
  token first. `ContextWithAuthContext` is not exported, so a host cannot
  inject an arbitrary principal.

Build `AdminMutationDeps` from this package alone: `DB` through
`NewBoundedConnector`, `Audit` through `NewGovernanceAuditAppender` over
`NewGovernanceAuditStore` (a literal nil or a working appender, never a
typed nil), and `Instruments` through `NewInstruments`. Give each mount,
the reader, and the audit appender its own role's pool, keep `search_path`
at public on every pool, and run `ProbeAdminMutationSchema` at boot for
each role with its manifest: a misprovisioned role can fail after a durable
write and leave its idempotency key in progress, so the retry answers 409.
Core's existing counters reach the host's meter provider through
`AdminMutationDeps.Instruments`: `eshu_dp_workflow_unclaimed_retired_total`,
`eshu_dp_collector_terminal_failure_acknowledgements_total`,
`eshu_dp_reducer_requeue_total`, and
`eshu_dp_superseded_generation_fence_total`. Core's retire,
acknowledgement, replay and reopen log lines go to `slog.Default`. No new signal is defined.
