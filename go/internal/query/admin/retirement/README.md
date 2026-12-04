# Repository retirement trigger

The operator-driven repository retirement path (issues #8602, #7766):
`POST /api/v0/admin/repository-retirements` resolves repository selectors,
then runs the tombstone mark, the phase-1 fence, and the narrowed purge in
that order.

## Ownership

This leaf owns the operator sequencing only:

- `handler.go` — the `Handler`, route `Mount`, selector resolution, auth
  gate, and the 202/400/403/409/500/503 answers.
- `trigger.go` — the `Trigger` orchestrator with its `Marker`, `Fencer`,
  and `Purger` ports, the outcome counter, and the audit events.

The tombstone store, the phase-1 fence, and the narrowed purge live in
`go/internal/storage/postgres` (#7766 foundation). This leaf never writes
SQL. The trigger is the single production caller of `RetirementFencer` and
`RetirementPurger`; both are constructed from the API writer in
`go/cmd/eshu-local-api/wiring_router.go` and mounted through the query `APIRouter`.

`MountRetireRepository` registers the same route behind
`admin.RequireSharedPrincipal` for a host that does not run core's
middleware route policy: no auth context answers 503 and any principal
other than the shared all-scopes one answers 403, before the body is read
or anything is audited. `Mount` stays unguarded for core; never mount both
on one mux.

## Behavior

One request retires 1 to 25 repositories, all resolved before anything is
marked. `reason` and `idempotency_key` are mandatory. A scoped token gets
403; unauthenticated dev mode stays open, mirroring replay and
recover-generations.

Per marked repository the trigger emits `accepted` when the tombstone
mark commits and exactly one terminal outcome after the fence and purge
steps: `completed`, `blocked` (a designed purge exit that wrote nothing —
`terminal_not_reached`, `scope_lock_busy`, or `derive_lock_busy` — with the fenced tombstone
left open for a later pass; `derive_lock_busy` means a derive held an advisory lock
past the purge's wait for it, 10 s per lock and 30 s across the whole request, then
100 ms attempts), `refused` (a mark conflict or fence refusal,
before any purge), or `failed`. A repository the call never marked —
a validation refusal, or the unattempted remainder of an interrupted
mark loop — stays counter-silent, so accepted plus terminal counts
reconstruct the funnel. The counter is
`eshu_dp_repository_retirements_total{outcome}`.

An interrupted mark loop still reports one entry per requested repository
in request order on the error result (#8614): the marked repositories
carry the counted terminal (`refused` on conflict, `failed` on error),
the failing repository carries that terminal counter-silent, and the
never-attempted remainder carries the response-only `not_attempted`
outcome, which is never counted and never audited. The
`409`/`500` route body renders those entries with the fixed detail, and a
same-key retry resumes the open rows to completion.

A re-POST with the same idempotency key resumes the open retirement and
reports `duplicate: true`, including when it races the first POST: the mark
never turns a concurrent same-key insert into a 409 (#7766). A mark whose
insert conflicts but finds no open row to resume (`ErrRetirementMarkUnresolved`)
answers 500 with nothing written, and a re-POST resolves it. The mark, fence, and purge each commit
atomically, so a client cancel between steps leaves resumable state, never
a stranded key.

## Telemetry and audit

- Counter: `eshu_dp_repository_retirements_total{outcome}` (this trigger).
- Logs: `repository retirement refused at fence` (WARN) and `repository
  retirement mark failed` (WARN, with `outcome`, the failing `repo_id`,
  the still-open `marked_repo_ids`, and, when the cause is a Postgres
  error, its `sqlstate` and `constraint` name but never its detail); the
  purge's own `repository
  retirement purged` (INFO) and `repository retirement blocked:
  terminal generations not reached` (WARN) lines.
- Audit: `admin_retirement_action` events for accepted, refused, blocked,
  completed, failed, and denied inputs. Raw reasons and keys never reach a
  tombstone row, a log, or an audit event — only their safe hashes do.

## What this leaf does not do

No dry-run preview, no candidates listing, and no readback GET: those ride
the follow-up after this trigger. No graph retraction and no background
runner: the narrowed purge covers Postgres rows only (Deliverable 1
scope), and the reducer-owned graph steps are Deliverable 2.
