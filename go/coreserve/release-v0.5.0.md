# coreserve v0.5.0 surface

Moved out of [README.md](README.md) to keep that file under 500 lines.

## v0.5.0 (tagged)

`go/coreserve/v0.5.0` is the annotated tag on merge commit `47849a69c52f`
(eshu-hq/eshu#11922). v0.5.0 adds 3 names (122 in the v0.4.x tags, 125
here) and changes no v0.4.x name or signature. The parent pin moves to
`9673ef548772` (`v0.0.0-20261201104524-9673ef548772`), which carries the
repository-retirement operation core merged after the v0.4.x pin. The
tag tree holds no `code.go`: the code-flow read surface below ships in
v0.6.0.

- `mutation.go`: `AdminMutationObjectSequence` and one operation, an ID
  constant plus a mount under the same naming rule (core `X` is
  `AdminMutation<X>`, core `Mount<X>` is `MountAdmin<X>`).
  `AdminMutationOperations` lists eleven rows, in the eshu-api adminwrite
  order. The new row:

  | Operation ID constant | Mount | Route | Manifest rows | Audits |
  | --- | --- | --- | --- | --- |
  | `AdminMutationRepositoryRetirements` | `MountAdminRepositoryRetirements` | POST /api/v0/admin/repository-retirements (eshu-hq/eshu-api#333) | 104 (106 from v0.8.1) | yes |

- Sequence rows: `AdminMutationObjectSequence` is sequence-level. A
  sequence row carries the sequence name, grants only USAGE, and names no
  columns, and `Statement` renders it as a GRANT USAGE ON SEQUENCE. Only
  the repository-retirements manifest carries one, the fence trigger's
  reset row. Render every row through `Statement` and do not assume a
  table row has columns.
- DELETE rows: the repository-retirements manifest carries forty DELETE
  rows (forty-one from v0.8.1) across the scope, purge, and purge-trigger
  tables, and none on the
  `repository_retirements` tombstone: the role must never erase one.
  `Statement` renders each as a GRANT DELETE ON TABLE.
- Tombstone idempotency: the retirement manifest holds no
  `admin_replay_requests` row; the tombstone is its own idempotency
  record, and a re-POST with the same `idempotency_key` resumes the open
  tombstone. A host provisioning the writer role adds the purge DELETE
  rows and the sequence USAGE row before mounting.
- Nil database: the new mount refuses a nil mux with core's error,
  answers 503 without an auth context and 405 to other methods, and
  panics when mounted twice on one mux, or on a mux that also carries
  core's full admin Mount. With a nil `DB` a shared principal gets 503
  ("repository retirement handler not configured") before core reads the
  body.
- Observability: one more of core's existing counters reaches the host
  through `AdminMutationDeps.Instruments`:
  `eshu_dp_repository_retirements_total`, the trigger outcome counter.
  Core's `admin_retirement_action` audit events reach the host audit
  store through `AdminMutationDeps.Audit`. Core's retirement trigger logs
  mark failures and fence refusals to `slog.Default` at WARN. No new
  signal is defined.
- Probe follows the pin: the new pin embeds 404 migration ledger rows. A
  database behind `9673ef548772` probes incompatible for every operation,
  including the ten v0.4.x ones, so a host that moves to this tag needs
  core's database at or past that commit first.
- The coreserve module closure holds at 1086 packages at both pins
  (`cd go/coreserve && GOWORK=off go list -deps ./... | wc -l` prints
  1086 at `ff8dd3c7b7a7` and at `9673ef548772`); the forwarders add none.
  A consumer that keeps a closure golden regenerates it on the bump.
