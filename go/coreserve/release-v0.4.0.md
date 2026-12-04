# coreserve v0.4.0 surface

Moved out of [README.md](README.md) to keep that file under 500 lines.

## v0.4.0 (tagged)

`go/coreserve/v0.4.0` (and `go/coreserve/v0.4.1`) is the annotated tag on
merge commit `a91900be2b` (eshu-hq/eshu#11869). v0.4.0 adds 13 names (109
in the v0.3.0 tag, 122 here) and changes no v0.3.0 name or signature. The
parent pin moves to `ff8dd3c7b7a7`, which carries the six operations core
merged after the v0.3.0 pin and the provider connection-test probe seam
below.

- `mutation.go`: `AdminMutationPrivilegeDelete` and six operations, each
  an ID constant plus a mount under one naming rule (core `X` is
  `AdminMutation<X>`, core `Mount<X>` is `MountAdmin<X>`).
  `AdminMutationOperations` lists ten rows, in the eshu-api adminwrite
  order. The six new rows:

  | Operation ID constant | Mount | Route | Manifest rows | Audits |
  | --- | --- | --- | --- | --- |
  | `AdminMutationRefinalize` | `MountAdminRefinalize` | POST /api/v0/admin/refinalize (eshu-hq/eshu-api#328) | 18 | no |
  | `AdminMutationRecoverGenerations` | `MountAdminRecoverGenerations` | POST /api/v0/admin/recover-generations (#327) | 21 | yes |
  | `AdminMutationBackfill` | `MountAdminBackfill` | POST /api/v0/admin/backfill (#318) | 5 | yes |
  | `AdminMutationDeadLetter` | `MountAdminDeadLetter` | POST /api/v0/admin/dead-letter (#323) | 6 | yes |
  | `AdminMutationSkip` | `MountAdminSkip` | POST /api/v0/admin/skip (#334) | 8 | yes |
  | `AdminMutationReindex` | `MountAdminReindex` | POST /api/v0/admin/reindex (#329) | 11 | yes |

- DELETE rows: `AdminMutationPrivilegeDelete` is table-level. A DELETE
  row is an `AdminMutationObjectTable` row with no columns, and
  `Statement` renders it as `GRANT DELETE ON TABLE "public"."<table>"`;
  it refuses a DELETE row that names columns and a column privilege that
  names none. Only the refinalize and recover_generations manifests carry
  DELETE rows, on `fact_work_items`, `graph_projection_phase_state`, and
  `shared_projection_acceptance`. Render every row through `Statement`
  and do not assume a table row has columns.
- Nil database: every new mount refuses a nil mux with core's error,
  answers 503 without an auth context and 405 to other methods, and
  panics when mounted twice on one mux. With a nil `DB` a shared
  principal gets 503: "admin store not configured" from backfill,
  dead-letter and skip; "recovery handler not configured" from
  recover-generations, and from refinalize after it validates the body
  (no `scope_ids` answers 400); "reindex handler not configured" from a
  workspace reindex and "repository reindex handler not configured" from
  a repository reindex. Reindex decodes the body strictly, so an unknown
  field answers 400. Refinalize appends no audit event and ignores
  `AdminMutationDeps.Audit`.
- Shared ledger: replay, reopen and recover-generations always, and
  backfill, dead-letter, skip and reindex when the optional
  `Idempotency-Key` header is sent, share `admin_replay_requests`, so a
  key one of them used answers 409 on another.
- Observability: two more of core's existing counters reach the host
  through `AdminMutationDeps.Instruments`:
  `eshu_dp_recovery_scopes_skipped_total` and
  `eshu_dp_recovery_delta_active_scopes_total`. Core logs each completed
  refinalize and recover-generations run to `slog.Default`, at WARN when
  a scope was skipped or re-enqueued through a delta generation. No new
  signal is defined.
- `auth.go`: `AuthWiringDeps.ProbeHTTPClient` carries the host client
  for provider connection-test probes (OIDC discovery/JWKS document
  fetch, SAML `metadata_url` fetch, and the GitHub API-root GET) through
  the existing alias, so no top-level name is added and the pinned
  surface stays 122. Login connectors do not use it. The host client owns
  timeout, redirect policy, TLS (it must enforce TLS >= 1.2), and
  dial/SSRF policy, and core uses it exactly as given. A nil client
  disables test-connection/enable, which then fail closed with the
  existing audited 503; core never falls back to `http.DefaultClient`.
- Probe follows the pin: the new pin embeds 403 migration ledger rows. A
  database behind `ff8dd3c7b7a7` probes incompatible for every operation,
  including the four v0.3.0 ones, so a host that moves to this tag needs
  core's database at or past that commit first.
- The eshu package closure grows from 482 to 484 packages
  (`go/internal/reducer/advisory/rollup` and
  `go/internal/storage/postgres/advisory/rollup`), from the re-pin alone;
  the forwarders add none. A consumer that keeps a closure golden
  regenerates it on the bump.
