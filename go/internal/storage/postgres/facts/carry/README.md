# storage/postgres/facts/carry

Postgres reader and in-transaction check for AWS transient carry-forward
(eshu-hq/eshu#12471). The decision itself lives in
`collector/extensionhost/awscarry`; this package only reads and verifies.

## Reader

`Store.ReadCarrySource` runs `readCarrySourceQuery` (or
`readCarrySourceFixedServiceQuery` when an active sole-loader fixed-service
slice such as Trusted Advisor is present) once per AWS claim that has
a transiently failed service, and once for a claim with a cut Inspector2 posture
read (eshu-hq/eshu#12540), with the posture kind as its only selector. A claim
with both runs it twice:

1. `source` picks the scope's newest `pending` or `active` generation other
   than the one being committed.
2. `selectors` pairs each payload-keyed carried fact kind with its payload
   service field (`service_kind`, `source_service`), while `fixed_selectors`
   (present only in `readCarrySourceFixedServiceQuery`) pairs each active
   sole-loader fixed-service kind (`cloud_trusted_advisor_check`,
   `cloud_trusted_advisor_resource`, #12482) with its fixed service name
   (`trustedadvisor`). Fixed-service selectors with no matching sole-loader
   slice are omitted before querying so ordinary carries use
   `readCarrySourceQuery` and never index-scan them.
3. `slices` pairs each failed service with its region and `sole_loader` flag.
   A `sole_loader` slice matches every row of its service regardless of payload
   `region` (covering Security Hub cross-region aggregation and Trusted Advisor
   checks/resources); non-sole-loader slices keep the payload-region rule
   (`region IN (slice.region, aws-global)`) and never match fixed-service kinds.
4. A lateral join returns each matching `fact_records` row once, for the
   lowest slice it matches.

No source returns no rows, and the caller carries nothing. A source with no
matching rows returns one row whose columns after `generation_id` are NULL.

The read is bounded by `scope_id` and the source `generation_id` through
`fact_records_scope_generation_idx` or
`fact_records_scope_generation_keyset_idx`; ANALYZE statistics decide which.
An `EXISTS` predicate over `$8` (the distinct non-empty service fields in the
standard selectors) repeats the service check without the per-kind pairing, so
the planner can drop other services' rows before the selector join. In the
nested-loop plan shape that removes the per-selector rescan that spilled to
disk on a relationship-heavy source; in the hash-join shape it runs last. When
an active sole-loader fixed-service slice is present,
`readCarrySourceFixedServiceQuery` keeps that exact standard arm in a two-arm
`UNION ALL` paired with a fixed-service arm that joins `fixed_selectors`
(`$10/$11`) with `sole_loader = 'true'` slices first and probes
`fact_records_scope_generation_idx` via `fact.fact_kind = selector.fact_kind`
with no `CASE`, `OR`, or `EXISTS`, wrapped by the same `DISTINCT ON (fact_id)`
deduplication. The joins check the per-kind field and the region exactly in
both shapes. The live proof `TestAWSCarryForwardReaderPlanLive` in
`storage/postgres` explains both shipped statements (`readCarrySourceQuery`
for standard slices and `readCarrySourceFixedServiceQuery` for a mixed
standard `guardduty` plus active sole-loader Trusted Advisor slice pair)
over a relationship-heavy seeded source that also holds Trusted Advisor
check and resource rows, verifying every `fact_records` scan node uses a
`(scope_id, generation_id)` index and failing on a sequential scan of
either table or a plan that spills to disk. It runs each
statement twice, once as the planner chooses and once with
`SET LOCAL enable_hashjoin = off`, so the nested-loop shape that used to spill
is tested on every run. `TestAWSCarryForwardPostureReaderPlanLive` runs the
same two checks on the posture cut's read of 5000 rows.

The reader does not apply the carry age bound. It returns every matching row,
and `awscarry.Carrier` decides expiry after the read, so a slice whose rows
are gone is reported as `no_source_rows` and an expired one as `expired`.

## In-transaction check

`Store.VerifySourceWriter` returns the writer that the ingestion committer
runs after `upsertScopeGeneration` and the fact stream, with the scope row
already locked:

| Step | Statement | On mismatch |
| --- | --- | --- |
| Re-read the source with `FOR SHARE OF generation` | `verifySourceQuery` CTE | The CTE returns a different id or none |
| Merge the markers into the new generation's `payload.aws_carry_forward` | `UPDATE scope_generations` | 0 rows affected, so the writer returns `*awscarry.SourceChangedError` |

A marker records the service, region, error class, source generation, carried
count, and oldest `observed_at`. A posture cut's marker also records `effect`
`posture-truncated`; a sole-loader slice's marker records `sole_loader: true`.

`TestAWSCarryForwardVerifyWaitsOnUncommittedSourceChangeLive` and
`TestAWSCarryForwardVerifyHoldsSourceRowAgainstUpdatesLive` prove the
`FOR SHARE` with two connections, polling `pg_locks`: an uncommitted status
change on the source row blocks the verify and, once committed, leaves it
affecting 0 rows; and an open verify makes a second connection's `UPDATE` of
the source row fail with SQLSTATE `55P03` under `lock_timeout`. Removing
`FOR SHARE` fails both.

The error is retryable. The committer rolls back the generation row and all
of its facts, and `ClaimedService` retries the claim, which re-plans against
the new predecessor.

Lock order (see the #7389 comment in `projector_queue_ack.go`): the commit
already holds the `ingestion_scopes` row when it takes the share lock on one
`scope_generations` row. The table lists every other path that locks
generation rows.

| Other path | Its order | Interaction with the share lock |
| --- | --- | --- |
| Projector Ack, projector Fail | scope row first | Blocked on the scope row before it reaches the source row. |
| Claim sweep, heartbeat supersede, write-start marker | fence row or generation rows with `SKIP LOCKED` | Skips the source row while the commit holds it. If one of them locked it first, the commit waits for it; a status change it commits is seen by the recheck and refuses the commit. |
| Delta-baseline refusal | work row, then generation, no scope row | Targets git delta generations only. It waits on nothing the commit holds, so no cycle forms. |
| Generation retention | superseded and failed generations only | Never touches a pending or active source. |

## Telemetry

The refusal path counts `eshu_dp_aws_carry_forward_slices_total` with
`outcome="source_changed"` for every slice and posture cut in the verification
and writes the WARN log `aws carry-forward source changed before commit; refusing generation
for retry`. The read itself is covered by the carrier's
`collector.aws_carry_forward` span.

## Non-carried successor-guard probe

`CountNonCarriedPriorFacts` and `EvaluateNonCarriedGuard` run
`CountNonCarriedPriorFactsQuery` on the commit transaction only when a full AWS
successor would otherwise be refused by the raw half-prior `collector_ratio`
check and `awscarry.NonCarriedFailureObserver` recorded a transient
whole-service `loader_failed` warning for a non-carried service
(`ssm_host_inventory` scoped by region, `trustedadvisor` account-wide) whose
own rows are absent. The query filters `fact_records` on
`(scope_id, generation_id, fact_kind = ANY($3::text[]))` via
`fact_records_scope_generation_idx` to count the failed non-carried rows and
`aws_warning` rows in the prior generation (and in the other sized side when a
pending candidate and an active generation are both sized, preserving the #8750
F1 invariant), then delegates the verdict to
`backfill.DecideNonCarriedLoaderFailure`. Any query error fails closed.
