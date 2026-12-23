# Repository retirement trigger

The operator-driven repository retirement path (issues #8602, #7766):
`POST /api/v0/admin/repository-retirements` resolves repository selectors,
then runs the tombstone mark and phase-1 fence and returns `202 retiring`;
the reducer retirement runner claims the fenced tombstone and finishes.

## Ownership

This leaf owns the operator sequencing only:

- `handler.go` — the `Handler`, route `Mount`, selector resolution, auth
  gate, and the 202/400/403/409/500/503 answers.
- `trigger.go` — the `Trigger` orchestrator with its `Marker` and `Fencer`
  ports, the outcome counter, and the audit events.

The tombstone store and phase-1 fence live in
`go/internal/storage/postgres` (#7766 foundation). This leaf never writes
SQL. The trigger is the single production caller of `RetirementFencer`;
it is constructed from the API writer in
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
mark commits and exactly one terminal outcome after the fence:
`retiring` (marked and fenced, handed to the reducer runner),
`refused` (a mark conflict or fence refusal), or `failed`. A repository the call never marked —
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
answers 500 with nothing written, and a re-POST resolves it. The mark and fence each commit
atomically, so a client cancel between steps leaves resumable state, never
a stranded key.

## Telemetry and audit

- Counter: `eshu_dp_repository_retirements_total{outcome}` (this trigger).
- Logs: `repository retirement refused at fence` (WARN) and `repository
  retirement mark failed` (WARN, with `outcome`, the failing `repo_id`,
  the still-open `marked_repo_ids`, and, when the cause is a Postgres
  error, its `sqlstate` and `constraint` name but never its detail).
- Audit: `admin_retirement_action` events for accepted, retiring, refused,
  failed, and denied inputs. Raw reasons and keys never reach a
  tombstone row, a log, or an audit event — only their safe hashes do.

## What this leaf does not do

No dry-run preview, no candidates listing, and no readback GET. No inline
purge or graph retraction: the reducer retirement runner owns those after
the mark+fence handoff.
