# Admin Handler Family

The admin HTTP surface for operators: recovery, work-item inspection,
dead-lettering and dead-letter reads, replay with idempotency, backfill,
replay events, projection decisions, input-invalid facts, and sanctioned
never-claimed workflow retirement for deconfigured instances.

Every admin request body is strictly decoded (#11766): once a route reaches
its decoder, an unknown field answers 400 naming the field and trailing
data after the request object answers 400, so a misspelled narrowing field can never
silently widen a mutation or a query. Routes that gate before decoding
(unconfigured store 503, auth/scope checks, `RequireSharedPrincipal` mounts)
still answer those first. The identity and provider-config mutations keep
their fixed operator message and append only the field name
(`querycontract.UnknownFieldSuffix`), never a request value, because their
bodies can carry secrets.

Layout:

- `handler.go`, `facts.go`, `replay.go`, `replay_explicit.go`, `generations.go`,
  `deadletters.go`, `inputinvalid.go`, `safety.go` — the `Handler` type,
  its routes, the `Store` port, the shared row/filter models, and the
  replay-safety set.
- `retire_unclaimed.go` — `POST /api/v0/admin/workflow-retire-unclaimed`.
  Mirrors the skip: the `Store` port's `RetireUnclaimedWorkflowItems`
  moves at most 100 never-claimed pending workflow work items of one
  deconfigured (kind, instance) pair to failed_terminal with the
  operator-retired class; unknown instances 404 and still-configured
  instances 409 with a deny audit event (#10532).
- `nvd_baseline_trip.go` — `POST /api/v0/admin/nvd-baseline-trip/close`.
  Calls `coordinator/vulnerability.CloseNVDBaselineTrip` through the
  `NVDBaselineTripLatchProvider` optional interface on `Store` (#11135).
  Requires `baseline_run_id`, `reason`, and `actor`, enforces the six-quiet-hour
  re-enable gate (`422` when ineligible, `200` `closed` or `nothing_to_close`,
  `409` on CAS conflict), records governance audit and structured logs
  attributing the operator, and counts `closed`/`close_refused` on
  `eshu_dp_nvd_baseline_trip_transitions_total`.
- `nvd_baseline_control.go` — `POST /api/v0/admin/nvd-baseline/pause`,
  `POST /api/v0/admin/nvd-baseline/resume`, and
  `GET /api/v0/admin/nvd-baseline/status` (#10829). Operates on the
  single-writer `vulnerability_nvd_baseline_controls` table through the
  `NVDBaselineControlProvider` optional interface on `Store`. Pause and resume
  require `baseline_run_id`, `reason`, and `actor`, enforce admin all-scopes
  authorization, record governance audit events and `admin.nvd_baseline.*`
  structured logs, update `eshu_dp_nvd_baseline_paused`, and count applied
  transitions on `eshu_dp_nvd_baseline_control_transitions_total`.
- `reindex.go` — `POST /api/v0/admin/reindex`. With `scope=workspace` (the
  default) it records the fleet reindex watermark through `ReindexRequester`
  and returns it as `requested_at` (#7620). It accepts only
  `ingester=repository` and `force` true or omitted, and rejects unknown
  fields so the retired workspace `path`/`action` body fails instead of being
  ignored.
- `reindex_repository.go` — `scope=repository` with 1 to 100 `repositories`
  selectors. Each selector goes through `RepositoryCatalogMatcher` (the query
  `ContentReader`) and must match exactly one git default-branch scope
  (`recovery.IsGitDefaultBranchScope`: `git-repository-scope:` prefix, a
  non-blank remainder, no `@ref`; surrounding whitespace is trimmed, the same
  as `querycontract.CanonicalRepositoryIDForScopeID`). Otherwise the request is a 400
  naming every bad selector, and nothing is recorded. A catalog failure is a
  500 (`repository reindex selector lookup failed`), or the retryable 503
  for a stale reader, not a 400. Distinct scopes are recorded in one
  `RepositoryReindexRequester` call and returned per repository.
- `reindex_progress.go` — `GET /api/v0/admin/reindex/progress`. Read-only:
  it evaluates 1 to 100 `scope_id` parameters against the fleet watermark
  (live `GetReindexState`, or the `fleet_requested_at` override) and each
  scope's per-repository watermark through `ReindexProgressReader`, applying
  the collector's GREATEST-subsumption and satisfied rules to the sweep's
  own `FullReconcileState` read. Counts cover every scope; `scopes` samples
  at most 10, unfinished first. A store fault is a 500
  (`reindex progress query failed`); an unwired reader is a 503.
- `server_failure.go` — the fixed failure messages, one per failing route
  step, and the three helpers every 5xx goes through (#7674). Inspection
  reads answer the shared reader verdict (503 with `Retry-After`) first,
  each under its capability-matrix key (the five unbounded reads'
  keys are registered by #8176), the bounded reads then their
  `timeout_ms` 504, and everything else a 500
  with the step's fixed message through `tracing.WriteServerFailure`; a
  client cancel answers 499 with no span error. Only the three bounded
  reads answer 504: the other inspection reads and the reindex catalog
  lookup run with no route deadline, and no PostgreSQL read produces the
  graph-read deadline verdict, so they answer 503 or 500, never 504. The backend error goes on
  the request span, never in the body. `finalize.go` runs the replay,
  reopen, recover-generations, and keyed D7 idempotency finalize and
  accepted audit append on a context detached from the request's cancel (2s bound,
  `Handler.FinalizeTimeout`), so a client leaving after the commit cannot
  strand the key in_progress; a finalize failure is always a 500, and a
  finalize after a cancel logs one INFO
  `admin_recovery.finalize_after_client_cancel` line. On any other
  mutation step, 499 only means the
  client left: each call site says what may already have committed. See
  [Admin route failures](../../../../docs/public/reference/http-api/admin-failures.md).
- `idempotency_key.go`, `keyed_outcome.go` — the optional `Idempotency-Key`
  header of backfill, dead-letter, skip, and reindex (#11759). Absent, those
  routes answer byte-for-byte as before and never touch the ledger. Present,
  the key is claimed on `admin_replay_requests` in one autocommit statement
  after the side-effect-free refusals (keyed skip resolves its selector
  first; repository reindex resolves every selector first; keyed Postgres
  backfill claims and inserts atomically in one transaction so an unknown
  `scope_id` or `generation_id` answers 404 or a failing insert rolls back
  with no stranded ledger row, #11778), the unchanged
  mutation runs, and `finishMutation` records the outcome and the accepted
  audit event on the finalize context. The fingerprint is the sha256 of a
  canonical JSON struct naming the operation. `keyed_outcome.go` encodes
  each outcome into the ledger's count and string list and rebuilds the
  duplicate answer. Keyed or not, every request that runs writes its
  `<operation>_accepted` audit event after the mutation, and ledger-backed
  mutations increment `eshu_dp_admin_replay_ledger_outcomes_total` by closed
  `operation` and `outcome` (`claimed`, `expired_reclaimed`, `duplicate`,
  `in_progress`, `key_reuse`) (#11779, #11765). Stale `in_progress` rows older
  than `Handler.InProgressExpiry` (default 1h, `DefaultInProgressExpiry`) with
  a matching fingerprint may be atomically reclaimed at claim time via CAS for
  idempotent operations (`replay`, `reopen`, `recover_generations`,
  `acknowledge`, `dead_letter`, `skip`, `reindex`), emitting an
  `expired_reclaimed` counter increment, a `*_idempotency_claim_reclaimed`
  governance audit event, and a WARN log (`admin_recovery.idempotency_claim_reclaimed`).
  `backfill` is excluded from reclaim because `fact_backfill_requests` is
  insert-only and `RequestBackfillKeyed` commits claim and insert atomically.
  `CompleteReplayIdempotency` fences on `created_at = claimedAt` and requires
  1 row affected, returning `ErrReplayIdempotencyClaimLost` so a displaced
  owner's late finalize cannot overwrite a reclaimed claim.
- `mutation_mounts.go` — `RequireSharedPrincipal` and per-route admin mounts
  (`MountRefinalize`, `MountRecoverGenerations`,
  `MountReplay`, `MountReopen`, `MountRetireUnclaimedWorkflowItems`,
  `MountDeadLetter`, `MountSkip`, `MountBackfill`, `MountReindex`,
  `MountCloseNVDBaselineTrip`, `MountPauseNVDBaseline`,
  `MountResumeNVDBaseline`, `MountNVDBaselineStatus`) for a
  host that serves a chosen subset without core's middleware route policy.
  The guard admits only the shared all-scopes principal: no auth context
  or an empty Mode answers 503 (`admin mutation authorization context is
  not configured`), any other principal 403 (`this admin mutation requires
  the shared admin token`). It runs before the body, any store call, and any
  audit append, and emits no telemetry of its own. `Mount` stays unguarded
  and byte-stable for core; never mount both on one mux.
- `identity/` — tenant identity reads and mutations.
- `provider/config/` — identity provider-config reads and mutations.
- `store/` — the Postgres `Store` implementation and replay ledger.
- `audit/` — the shared audit/permission glue (actor mapping, correlation,
  permission gate, identity hashes).

The `/api/v0/admin/*` routes are documented in `openapi/paths/status/admin.go`
and the `/api/v0/auth/admin/*` identity and provider-config routes in
`openapi/paths/auth/`. The
root `admin_alias.go` keeps every pre-move `query.Admin*` spelling working
so wiring and callers outside the family are untouched.

## Move evidence

This family moved here verbatim from the query root (`admin.go`,
`admin_replay*.go`, and siblings); the replay store is the hot path in this
move because `store/idempotency.go` keeps the `INSERT ... ON CONFLICT DO
NOTHING` replay-claim statement.

`Handler.ReadStore` supplies query-only inspection separately from the
writer-backed `Handler.Store`. A nil read port preserves legacy construction;
a configured read port never falls back to the writer after an error. The
three list-only MCP handlers accept `ReadStore` and expose no mutation routes.

## W1 apilib delegation (eshu-hq/eshu-api#456)

The proof-scope handlers (`tuningReport`, `listWorkItems`) delegate to the
slim `go/apilib` module; `Handler.OmitProofReads` (wired from
`CoreServeDeps.AdminProofExternal`, env `ESHU_CORE_ADMIN_PROOF_EXTERNAL=1`,
default false) unmounts exactly those two routes. The delegation adds no
store, SQL, Cypher, lock, or goroutine path: same decode/default/trim/encode
ops, same fixed error texts, same fence-hook ordering. Performance and
observability evidence for this change lives in the PR body, per repo rule
(no ephemeral evidence markers in package docs).
