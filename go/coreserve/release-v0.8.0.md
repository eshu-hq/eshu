# go/coreserve v0.8.0, v0.8.1, and v0.8.2 (tagged)

Moved out of [README.md](README.md) to keep that file under 500 lines.

## v0.8.0

v0.8.0 adds 44 names (133 in the v0.7.0 tag, 177 here): the ten remaining code `Deps` aliases, one mount forwarder per merged route (cypher, dead-code, divergence, graph, graph-scan, secrets, investigation, relationships, search, language-query), plus `NewCodeContentReader`, `NewCodeContentRelationshipBuilder`, and `NewCodeHybridRankerFromEnv` (part 1, 37 names, 170 here), plus the lazy shared graph handle (`CodeGraph`, `OpenCodeGraph`), the backend constants (`GraphBackendNeo4j`, `GraphBackendNornicDB`), the content-reader manifest (`CodeContentReadGrants`), and its two grant-kind constants (`AdminMutationPrivilegeExecute`, `AdminMutationObjectFunction`) (part 2, 7 names).
The parent pin moves past `ea84c34ec8` (`v0.0.0-20261202215027-ea84c34ec864`) to the branch commit carrying the `CodeGraph` handle, `ee2db95fe2` (`v0.0.0-20261202222436-ee2db95fe2ec`); the per-file contract lives in `doc.go`. It changes no earlier name or signature.

## v0.8.1 (tagged)

`go/coreserve/v0.8.1` is the annotated tag on merge commit `8de5177c20`
(eshu-hq/eshu#12062). v0.8.1 adds no names (177 here, same as v0.8.0) and changes no v0.8.0
name or signature: parent re-pin only, but the new pin changes behavior
(below). The parent pin moves from the
v0.8.0 branch commit `ee2db95fe2ec` to main commit `6c4ebd579a0a`
(`v0.0.0-20261203190035-6c4ebd579a0a`), which carries migrations 405
through 416 on top of the v0.8.0 pin. `go/apilib` was re-checked at the
pinned commit and stays `v0.5.0`.

- Probe follows the pin: the new pin embeds 439 migration ledger rows
  (427 at the v0.8.0 pin, plus adds-only 405-416 with no
  modifications). A database behind `6c4ebd579a0a` probes incompatible
  for every operation, and one bootstrapped by a newer core probes
  unknown.
- The pin lags main on purpose (see Versioning). Main already carried
  migration 417 (440 ledger rows) when this pin was chosen. The pin was
  chosen to match the ledger of the consumer's QA environment, which had
  439 rows when queried read-only on 2026-12-04. An equal count is not
  proof of the same set: the consumer's boot probe checks the set and the
  checksums.
- `Reader` on a zero `coreserve.CodeGraph{}` now panics; at v0.8.0 it did
  not. The zero value is not usable. An unconfigured host passes a nil
  `*CodeGraph`, whose methods stay safe and whose `Reader` returns a
  literal nil interface. A nil reader does not make every mounted route
  safe: POST /api/v0/code/cypher panics on a valid request with one, at
  v0.8.0 and at this pin.
- Code search ranking changes. `CodeRankerIdentity` moves from v1 to v2,
  BM25 drops the same stopwords from documents and queries, and it keeps
  at most `MaxBodyTerms` (128) distinct body-only terms per document. Result
  order can differ on the code search mounts. A hybrid-order rank walk
  started under v0.8.0 answers 409 after the upgrade, and hybrid-order
  walks that cross versions during a mixed rollout answer 409 too.
- Scoped supply-chain impact reads match `owner_scope_id`. Only where the
  owner is empty do they fall back to the row's earlier scope column
  (`winner_scope_id` on the winners table, `scope_id` on the supports
  table), so a scoped host's results can change in either direction.
- Repository-retirements manifest: 106 rows (104 at v0.8.0). The purge
  now also deletes from `supply_chain_impact_asset_dirty_triggers`
  (migration 410), so the manifest adds column SELECT on
  `asset_scope_id` and table-level DELETE on that table, forty-one
  DELETE rows in all. A host provisioning the writer role adds both rows
  before it moves to this tag. Until then `ProbeAdminMutationSchema` for
  that role answers incompatible with `privilege_missing`, and a host that
  mounts the route anyway gets core's purge denied (SQLSTATE 42501) and a
  500.
- The module closure grows by one package over the v0.8.0 pin,
  `go/internal/storage/postgres/wake`. The forwarders add none. A
  consumer that keeps a closure golden regenerates it.
- That package also runs. Refinalize and recover-generations call it and
  send `pg_notify` inside their transaction when they enqueue projector
  work; if the notify fails, the operation fails. Their roles need
  PostgreSQL's default PUBLIC EXECUTE on `pg_notify`, which no manifest
  row grants. The replay and reopen mounts do not call it.

## v0.8.2 (tagged)

`go/coreserve/v0.8.2` is the annotated tag on merge commit `d798d26acc`
(eshu-hq/eshu#12140). v0.8.2 adds no names (177 here, same as v0.8.1) and changes no v0.8.1
name or signature: parent re-pin only, but the new pin changes grants and
behavior (below). The parent pin moves from main commit `6c4ebd579a0a`
to main commit `96d23482bb2d` (`v0.0.0-20261204204624-96d23482bb2d`).
`go/apilib` was re-checked at the pinned commit and stays `v0.5.0`, and
the indirect `eshu-sdk/factschema` require does not move.

- Probe follows the pin: the new pin embeds 446 migration ledger rows
  (439 at the v0.8.1 pin, plus adds-only 417-423 with no
  modifications). The pin was chosen to match the 446-row ledger of the
  consumer's database; main had no later migration when it was chosen.
  A database behind `96d23482bb2d` probes incompatible for every
  operation, and one bootstrapped by a newer core probes unknown.
- Refinalize and recover-generations keep `attempt_count`, the projector
  claim fence (eshu-hq/eshu#11185). The re-enqueue no longer resets it
  to 0. It sets `replay_attempt_baseline` to the kept count and zeroes
  the refund counters, so the row still gets a new row's retry budget. A
  projector worker that still holds the re-enqueued row is displaced, and
  its next heartbeat, fail, or ack is refused.
- Refinalize and recover-generations manifests: the row counts stay 18
  and 21, but one column moves in the `fact_work_items` rows. SELECT
  gains `attempt_count` and UPDATE loses it. A host provisioning either
  role grants SELECT on `fact_work_items.attempt_count` before it moves
  to this tag. Until then `ProbeAdminMutationSchema` for that role
  answers incompatible with `privilege_missing`. The probe does not
  report the UPDATE on `attempt_count` that is now surplus. Revoke it
  only after no v0.8.1 instance runs and rollback to v0.8.1 is ruled
  out: v0.8.1 still writes that column.
- `postgres.store.error` from `NewBoundedConnector` no longer carries
  driver text that can echo a bound value (eshu-hq/eshu#12068). A
  SQLSTATE class 22 message is withheld, and a failure that is neither a
  server error nor a connect error names its Go error types instead of
  its text. Log levels move too: a connect failure that did not time out
  is ERROR even for class 22 or 23. A statement that fails client-side,
  such as an argument pgx cannot encode, is WARN; a lost connection
  stays ERROR.
- `coreserve.Instruments`, an alias of core's `telemetry.Instruments`,
  gains 11 exported fields and 6 methods that record to them, and
  `NewInstruments` registers 11 more
  instruments on the host's meter provider: five
  `eshu_dp_relationship_reference_key_backfill_*`, four
  `eshu_dp_supply_chain_impact_owner_scope_fill_*`,
  `eshu_dp_advisory_group_projection_watermark_sweep_holds_total`, and
  `eshu_dp_projector_delta_base_missing_reindex_total`. No coreserve
  mount records them.
- `NewCoreServeMux` serves core's changed IaC routes. POST
  /api/v0/iac/dead answers 400 for a body over 1 MiB or more than 10
  repository selectors, and 422 when its content fallback needs more
  than 128 MiB of file content. POST
  /api/v0/iac/terraform-import-plan/candidates accepts an
  `aws:<account>:<region>` scope with an optional non-empty fourth part.
  At v0.8.1 it needed at least four parts; now a scope with five or more
  parts, or an empty account or region, yields no import scope.
- The module closure holds at 1092 packages at both pins, counted by
  `go list -deps ./...` in this module with the workspace off. Package contents changed, so a
  consumer that keeps a content-keyed closure golden regenerates it.
