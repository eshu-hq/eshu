// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
)

// activeFactWorkItemsScopeStateCTE resolves each scope's active generation once
// (#6794): one row per scope, with the active generation's id and ingested_at
// when that generation exists and belongs to the scope. It is hash-joined to
// the work rows instead of joining ingestion_scopes and the active
// scope_generations row once per work item, which made Postgres underestimate
// the (scope_id, generation_id) join by orders of magnitude and pick two index
// probes per work item. AS MATERIALIZED is load-bearing: the CTE is referenced
// once, and the inlined form planned back into the same per-row nested loops.
// The LATERAL ... LIMIT 1 lookup is one primary-key probe per scope; without
// LIMIT 1 the planner flattened it into a full scan of scope_generations.
const activeFactWorkItemsScopeStateCTE = `active_fact_work_items_scope_state AS MATERIALIZED (
  SELECT scope.scope_id,
         scope.active_generation_id,
         active_generation.generation_id AS present_active_generation_id,
         active_generation.ingested_at AS active_ingested_at
  FROM ingestion_scopes AS scope
  LEFT JOIN LATERAL (
    SELECT generation.generation_id, generation.ingested_at
    FROM scope_generations AS generation
    WHERE generation.generation_id = scope.active_generation_id
      AND generation.scope_id = scope.scope_id
    -- generation_id is the primary key; LIMIT 1 keeps this a per-scope
    -- index probe instead of letting the planner flatten it into a scan.
    LIMIT 1
  ) AS active_generation ON TRUE
)`

// activeFactWorkItemsScopeJoinWhere is the shared generation join and filter.
// It needs activeFactWorkItemsScopeStateCTE earlier in the same WITH list and
// requires the work item's generation to belong to its scope. It hides only
// unleased reducer rows on a generation older than
// the scope's active one (older ingested_at, or equal ingested_at with a
// smaller generation_id). Claimed/running rows stay visible so a live stale
// worker remains diagnosable instead of disappearing.
const activeFactWorkItemsScopeJoinWhere = `
  JOIN active_fact_work_items_scope_state AS scope_state
    ON scope_state.scope_id = work.scope_id
  JOIN scope_generations AS stale_generation
    ON stale_generation.scope_id = work.scope_id
   AND stale_generation.generation_id = work.generation_id
  WHERE NOT (
    work.stage = 'reducer'
    AND work.status IN ('pending', 'retrying', 'failed', 'dead_letter')
    AND (
      (
        scope_state.present_active_generation_id IS NOT NULL
        AND work.generation_id <> scope_state.active_generation_id
        AND (
          stale_generation.ingested_at < scope_state.active_ingested_at
          OR (
            stale_generation.ingested_at = scope_state.active_ingested_at
            AND stale_generation.generation_id < scope_state.present_active_generation_id
          )
        )
      )
      OR (
        scope_state.active_generation_id IS NULL
        AND stale_generation.status = 'superseded'
      )
    )
  )`

// activeFactWorkItemsFromWhere preserves the original work input for every
// observer except the status summary.
const activeFactWorkItemsFromWhere = "FROM fact_work_items AS work" + activeFactWorkItemsScopeJoinWhere

// activeFactWorkItemsCTE keeps live status, drain, and observer reads from
// reporting unleased reducer rows whose generation is older than the scope's
// current active generation (see activeFactWorkItemsFromWhere).
//
// The constant expands to two CTEs, so embed it as `WITH ` + activeFactWorkItemsCTE
// followed by any further CTEs; the name active_fact_work_items_scope_state is
// reserved by it. The status snapshot does not embed it per read: it evaluates
// active_fact_work_items once for all five consumers (activeWorkSummaryQuery).
const activeFactWorkItemsCTE = `
` + activeFactWorkItemsScopeStateCTE + `,
active_fact_work_items AS (
  SELECT work.*
  ` + activeFactWorkItemsFromWhere + `
)
`

// activeFactWorkItemsPerRowCTE is the per-row form of activeFactWorkItemsCTE
// with the same row semantics: it joins ingestion_scopes and the active
// scope_generations row once per work item instead of materializing per-scope
// state first. Selective probes use it: the drain EXISTS
// (activeReducerGraphWorkQuery) stops at the first visible match, and the
// write-backpressure count (reducerGraphWriteTimeoutDepthQuery) touches only
// its few matching rows, while the materialized form must build one row per
// ingestion scope first (#6794 review F-03, on a 5k-scope fixture: drain EXISTS
// 0.1ms to 5ms with one qualifying row, backpressure count 0.6ms to 4.8ms with
// 50). Full-set aggregates keep the materialized form.
// TestActiveFactWorkItemsFormsSelectTheSameRows keeps the two forms in step.
const activeFactWorkItemsPerRowCTE = `
active_fact_work_items AS (
  SELECT work.*
  FROM fact_work_items AS work
  JOIN ingestion_scopes AS scope
    ON scope.scope_id = work.scope_id
  JOIN scope_generations AS stale_generation
    ON stale_generation.scope_id = work.scope_id
   AND stale_generation.generation_id = work.generation_id
  LEFT JOIN scope_generations AS active_generation
    ON scope.active_generation_id = active_generation.generation_id
   AND active_generation.scope_id = work.scope_id
  WHERE NOT (
    work.stage = 'reducer'
    AND work.status IN ('pending', 'retrying', 'failed', 'dead_letter')
    AND (
      (
        active_generation.generation_id IS NOT NULL
        AND work.generation_id <> scope.active_generation_id
        AND (
          stale_generation.ingested_at < active_generation.ingested_at
          OR (
            stale_generation.ingested_at = active_generation.ingested_at
            AND stale_generation.generation_id < active_generation.generation_id
          )
        )
      )
      OR (
        scope.active_generation_id IS NULL
        AND stale_generation.status = 'superseded'
      )
    )
  )
)
`

// supersedeInactiveReducerGenerationsJoin is the LATERAL join chain the sweep
// composes onto fact_work_items AS stale (#11703): joining ingestion_scopes
// first and probing scope_generations via LATERAL LIMIT 1 avoids the composite
// (scope_id, generation_id) 1-row misestimate that would otherwise turn a
// LEFT JOIN on active_generation into a Cartesian nested loop over all scopes.
const supersedeInactiveReducerGenerationsJoin = `JOIN ingestion_scopes AS scope
      ON scope.scope_id = stale.scope_id
    CROSS JOIN LATERAL (
        SELECT sg.generation_id, sg.scope_id, sg.ingested_at, sg.status
        FROM scope_generations AS sg
        WHERE sg.generation_id = stale.generation_id
          AND sg.scope_id = stale.scope_id
        LIMIT 1
    ) AS stale_generation
    LEFT JOIN LATERAL (
        SELECT ag.generation_id, ag.scope_id, ag.ingested_at
        FROM scope_generations AS ag
        WHERE ag.generation_id = scope.active_generation_id
          AND ag.scope_id = stale.scope_id
        LIMIT 1
    ) AS active_generation ON TRUE`

// supersedeInactiveReducerGenerationsPredicate selects the unleased rows and
// expired claimed/running holds (#11916) of an older, inactive generation — or
// a retired scope's terminally 'superseded' generation when
// active_generation_id IS NULL (#11703) — that the sweep may supersede,
// preserving readiness (#4445/#7664) for unleased rows and fan-out debt
// (#10060). Live leases (claim_until > $1) never match.
var supersedeInactiveReducerGenerationsPredicate = `stale.stage = 'reducer'
      AND ` + supersedeInactiveReducerSweepableStatusSQL + `
      AND ($2::text[] IS NULL OR stale.domain = ANY($2::text[]))
      AND (
        (
          active_generation.generation_id IS NOT NULL
          AND stale.generation_id <> scope.active_generation_id
          AND (
            stale_generation.ingested_at < active_generation.ingested_at
            OR (
              stale_generation.ingested_at = active_generation.ingested_at
              AND stale_generation.generation_id < active_generation.generation_id
            )
          )
          AND (
            ` + supersedeInactiveReducerExpiredHoldSQL + `
            OR ` + reducerClaimReadinessGateSQL("stale", "supersede_readiness_req", "supersede_readiness_phase") + `
            OR ` + reducerClaimReadinessGateForGenerationSQL("stale", "scope.active_generation_id", "supersede_active_readiness_req", "supersede_active_readiness_phase") + `
          )
        )
        OR (
          scope.active_generation_id IS NULL
          AND stale_generation.status = 'superseded'
        )
      )
      AND ` + supplyChainFanOutDebtSpareSQL + `
`

// supplyChainFanOutDebtSpareSQL is the #10060 fan-out-debt spare: a
// supply_chain_impact row (outside the manifest-dependency marker chain)
// that still owes holder fan-out is never stale-superseded or claim-fenced,
// because its payload is the only record of the unreached holders. Shared
// verbatim by the sweep predicate above and the claim-time stale gate
// (reducer_claim_stale_gate_sql.go) so the spare cannot drift between the
// row that terminalizes and the row that fences hand-out.
var supplyChainFanOutDebtSpareSQL = `NOT (
        stale.domain = '` + string(reducercontract.DomainSupplyChainImpact) + `'
        AND COALESCE(stale.payload->>'` + supplychaincore.PayloadKeyTrigger + `', '') <> '` + supplychaincore.TriggerManifestDependency + `'
        AND (
          COALESCE(stale.payload->>'` + supplychaincore.PayloadKeyFanOutOwed + `', '') = 'true'
          OR CASE
               WHEN jsonb_typeof(stale.payload->'` + supplychaincore.PayloadKeyFanOutRemaining + `') = 'array'
               THEN jsonb_array_length(stale.payload->'` + supplychaincore.PayloadKeyFanOutRemaining + `') > 0
               ELSE FALSE
             END
        )
      )`

// supersedeInactiveReducerGenerationsCTE terminalizes unleased and expired-lease
// older-generation reducer rows so audit history remains durable without letting obsolete
// work keep readiness in progress forever. It ran inside every claim until
// #10863 moved cleanup to the standalone periodic sweep
// (supersedeStaleReducerGenerationsQuery); claims now fence the same rows
// read-only at hand-out (reducer_claim_stale_gate_sql.go), so correctness
// never waits for the sweep and the sweep only owns terminalization.
//
// One domain is spared conditionally: crossplane_satisfied_by_materialization
// rows are scope-keyed replays that rebind to the active generation at execute
// time (#10106), so a stale row is superseded here only when a newer sibling
// for the same scope is pending/retrying and carries the same debt forward
// (#10269). A sole stale row — or one whose newest sibling is failed or
// dead-lettered — is never terminalized by the sweep.
//
// A readiness-gated domain (reducer_claim_readiness_requirements) must NOT be
// superseded while its required canonical-node phase is still unmet under
// both its own generation and the scope's active generation (#4445/A2):
// 'superseded' is a terminal, unreplayable status (only status='succeeded'
// rows are reopened by ReopenSucceeded/ReplayDomain), so superseding a row
// whose readiness gate never opened permanently drops that materialization
// intent and produces incomplete graph output for the domain. The trailing
// readiness-gate predicate is the OR of reducerClaimReadinessGateSQL evaluated
// for the stale row's own generation and for the scope's active generation
// (#7664): it holds a stale row out of the supersede sweep for exactly as long
// as neither generation's readiness would independently allow a claim, so a
// stale row whose phases exist only under the active generation is retired —
// the active generation's own rows for that domain are claimable and carry the
// intent forward — while a stale row whose phases exist under neither
// generation stays pending. The claim candidate CTEs keep the own-generation
// gate, so no live row becomes claimable early. Domains with no readiness
// requirement row are unaffected — the NOT EXISTS is vacuously true for them,
// preserving today's generation-ordering-only behavior.
//
// A supply_chain_impact row that still owes holder fan-out must NOT be
// superseded either (#10060): a fan-out past the per-claim holder cap stores
// the unreached holders in payload fanout_remaining (with fanout_owed set
// until the last one drains), and that payload is the only record of the
// debt — the acknowledgement consumed cross_scope_replay_required when the
// item re-pended. The successor generation's pass does not cover it: its
// changed-CVE set is diffed against this generation's stored rows, which
// already carry the committing change, so it fans out to nobody and the
// listed holders keep stale copies. The trailing NOT arm holds such a row
// out of the sweep until its debt drains; the runtime generation guard
// carries the matching IntentCarriesFanOutDebt exception so the spared row
// still executes and completes. Manifest-dependency markers are excluded:
// their completion stamp is written only after the last chunk, so the next
// marker pass diffs through a superseded one from the last stamped baseline
// (#9874) and needs no rescue. The arm is row-local (domain equality plus
// payload probes on the already-fetched tuple; the CASE keeps
// jsonb_array_length off non-array values and the COALESCE keeps an absent
// owed key FALSE instead of NULL, which would spare every row), so it adds
// no join or scan.
//
// The Crossplane arm (#10269) bounds the #10106 exemption: per-generation
// rows of one scope are interchangeable executions (the handler reads the
// active snapshot by scope), so a stale row retires when a newer
// pending/retrying sibling exists. Locked-set transitivity collapses a
// chain G1<G2<G3 in one statement — G1 sees carrier G2 and G2 sees carrier
// G3, the middle row being both carrier and superseded in the one update —
// so handler executions per scope per drain epoch are <= 1, plus at most 1
// when a row was already in flight while newer generations queued (the
// conservative carrier set never prunes against a claimed/running sibling).
// "Newer" is generation activation order (ingested_at, then generation_id),
// the order the generation guard above already uses; updated_at is rewritten
// by retry/claim stamps and does not order generations. Carrier
// membership is membership in the lock step's output (#10325): carriers
// lock in the same ordered pass (the active-generation arm below), and a
// sibling another claimer leases between the snapshot and its lock fails
// the lock step's row-self status quals on EvalPlanQual recheck, so it
// never counts as carrier and the stale row survives as the #10106 rebind
// fallback. A snapshot EXISTS over the live table (the merged #10320 form)
// kept counting that leased sibling and destroyed the fallback when the
// in-flight carrier later dead-lettered.
// TestReducerClaimCoalesceCarrierClaimedBeforeLockLive and the
// stale_coalesce sibling-claimed subtest pin this interleave. The carrier
// condition is gated by the domain arm, so non-Crossplane candidates
// never pay it.
//
// The sweep is a blocking write over terminal and waiting rows that operator
// replays also lock, so it takes its locks first, in work_item_id COLLATE "C"
// order (#8205): the superseded_stale_reducer_locked step locks only the
// fact_work_items rows (OF stale; scopes and generations stay unlocked), and
// the UPDATE then touches exactly those ids by primary key. In scan order it
// formed a lock cycle with an ordered replay and one of them died with 40P01.
// The lock step carries the whole predicate, generation guard and readiness
// gate included, and a waited row lock rechecks it on the newest row version
// (EvalPlanQual), so a row a worker claimed meanwhile is dropped. The UPDATE
// rechecks the row's own stage and status and joins the scope only for the
// failure details: once locked, no other transaction can change the row, and
// re-running the readiness gate there measured +16 % on a 2,118-row sweep. The
// in-claim form did not use SKIP LOCKED: a skipped row would leave an older
// generation's work unsuperseded by that claim, weakening the guard the sweep
// exists for. The standalone periodic form (#10863) does use SKIP LOCKED with
// a bounded LIMIT: hand-out safety no longer depends on this statement (the
// claim gate fences stale rows read-only, and the runtime generation guard
// refuses a leaked stale intent before its handler runs), so a row another
// sweeper or claim holds is simply terminalized on a later pass.
//
// This CTE must be declared AFTER reducerClaimReadinessRequirementsCTE in the
// enclosing WITH clause so the readiness-gate predicate below can reference
// reducer_claim_readiness_requirements; Postgres CTEs may only reference
// earlier siblings in the same WITH list (barring RECURSIVE, which is not
// used here).
// supersedeInactiveReducerGenerationsCTE is the unbounded, blocking-lock
// form of the sweep CTEs, kept as the canonical text the shape pins and
// the prior-failure enumerations read. Since #10863 no claim statement
// composes it: claims fence stale rows through the read-only gate
// (reducer_claim_stale_gate_sql.go) and the standalone periodic sweep
// (supersedeStaleReducerGenerationsQuery) composes the bounded
// SKIP LOCKED form from the same builder.
var supersedeInactiveReducerGenerationsCTE = supersedeInactiveReducerGenerationsCTEs(`
    ORDER BY stale.work_item_id COLLATE "C"
    FOR NO KEY UPDATE OF stale
`)

// supersedeInactiveReducerGenerationsCTEs renders the sweep CTE chain
// (lock step, Crossplane carrier, terminal UPDATE) with a caller-chosen
// lock-step tail: the ORDER BY plus locking clause, optionally bounded by
// a LIMIT. The predicate, carrier arm, carrier CTE, and UPDATE are shared
// verbatim across every tail.
func supersedeInactiveReducerGenerationsCTEs(lockTail string) string {
	return supersedeInactiveReducerGenerationsCTEsAfter(lockTail, "")
}

// supersedeInactiveReducerGenerationsCTEsAfter is
// supersedeInactiveReducerGenerationsCTEs with an optional keyset cursor
// on the lock step: when afterParam names a text parameter (for example
// "$4"), the whole lock-step disjunction (stale predicate OR
// active-generation carrier arm) is parenthesized and ANDed with
// stale.work_item_id past that parameter, empty meaning the first window.
// The cursor applies to both arms, so a window can never lock a stale row
// on one side of the cursor and its carrier on the other and then
// supersede it: the carrier check still probes only this statement's
// locked set (supersededCrossplaneNewestCarrierCTE), so chunking at a
// cursor boundary only ever spares more. An empty afterParam renders the
// canonical text byte-for-byte, which the shape pins read.
func supersedeInactiveReducerGenerationsCTEsAfter(lockTail string, afterParam string) string {
	// Top-level prefilter implied by both arms lets Postgres scan only unleased
	// or expired-lease reducer rows and skip LATERAL probes for live rows
	// (#11703, #11916).
	lockPrefilter := `WHERE stale.stage = 'reducer'
      AND ` + supersedeInactiveReducerSweepableStatusSQL + `
      AND (
        stale.generation_id IS DISTINCT FROM scope.active_generation_id
        OR (stale.domain = 'crossplane_satisfied_by_materialization'
            AND stale.status IN ('pending', 'retrying'))
      )
      AND ((` + supersedeInactiveReducerGenerationsPredicate + `)
` + supersedeInactiveReducerCarrierArmSQL + `)`
	lockWhere := lockPrefilter + lockTail
	if afterParam != "" {
		lockWhere = lockPrefilter + `
      AND (` + afterParam + `::text = '' OR stale.work_item_id COLLATE "C" > ` + afterParam + `::text)` + lockTail
	}
	return `
superseded_stale_reducer_locked AS (
    ` + supersedeInactiveReducerLockedColumnsSQL + `
    FROM fact_work_items AS stale
    ` + supersedeInactiveReducerGenerationsJoin + `
    ` + lockWhere + `),
` + supersededCrossplaneNewestCarrierCTE + `
superseded_stale_reducer_generations AS (
    UPDATE fact_work_items AS stale
    SET status = 'superseded',
        container_image_identity_v2_authorized_status = 'superseded',
        container_image_identity_v3_authorized_status = CASE
            WHEN stale.container_image_identity_v3_required THEN 'superseded'
            ELSE ''
        END,
        lease_owner = NULL,
        claim_until = NULL,
        visible_at = NULL,
        next_attempt_at = NULL,
        updated_at = $1,
        failure_class = 'reducer_superseded_by_newer_active_generation',
        failure_message = 'reducer work superseded by newer active generation',
        failure_details = (jsonb_build_object(
            'reason', 'inactive_generation',
            'scope_id', stale.scope_id,
            'work_item_id', stale.work_item_id,
            'generation_id', stale.generation_id,
            'active_generation_id', scope.active_generation_id,
            'domain', stale.domain
        ) || ` + priorFailureStaleSQL + `)::text
    FROM ingestion_scopes AS scope
    WHERE stale.work_item_id = ANY(ARRAY(SELECT work_item_id FROM superseded_stale_reducer_locked))
      AND ` + supersedeInactiveReducerUpdateRowFiltersSQL + `
    RETURNING stale.work_item_id
),
` + supersededStaleReducerLeaseClearCTE + `
`
}

// priorFailureStaleSQL and priorFailureWorkSQL are the jsonb expression that
// folds a work row's failure evidence into the failure_details a supersede
// statement writes (#7320). A supersede overwrites failure_class, failure_message and
// failure_details with its own marker; without this fold a failed or
// dead-lettered row loses the reason it failed, and so does a claimed or
// running row that carries its last retry's cause.
//
// Every column is read from the OLD row: in an UPDATE, SET expressions see the
// row version being replaced, which under Read Committed is the version the
// locking step re-read (EvalPlanQual), so a failure committed after the
// statement's snapshot is folded, not the stale snapshot value. Five fields,
// no more: supersede leaves attempt_count and last_attempt_at in place, so
// copying them would only duplicate columns.
//
// The key exists only when the old row failed (status failed or dead_letter)
// or any of its three failure fields is non-blank, using the blank test of
// status_active_work_summary.go. A pending or retrying row that never failed
// yields an empty object, so its details stay what the statement wrote before
// this fold.
//
// The old failure_details is embedded as a JSON string, verbatim. It is free
// text or JSON (queue/failure_metadata.go), so it is never cast to jsonb: one
// non-JSON row would abort the claim statement for every worker. A NULL column
// stays JSON null, distinct from an empty string.
//
// superseded is terminal and in no supersede source set, so a row that already
// holds prior_failure is never folded again; the revive paths null the three
// fields first.
//
// The two constants are the same text for the two aliases the supersede
// statements give the row they update: stale (claim sweep, Ack obsolete
// supersede, reducer sweep) and work (Heartbeat supersede, Ack refusal). They
// are constants, not a function of the alias, so the statements that embed them
// stay constant SQL; TestPriorFailureFragmentsAgree derives one from the other
// and TestSupersedeStatementsFoldPriorFailure requires each writer to embed the
// constant that matches its own alias.
const priorFailureStaleSQL = `(CASE
        WHEN stale.status IN ('failed', 'dead_letter')
          OR NULLIF(BTRIM(COALESCE(stale.failure_class, '')), '') IS NOT NULL
          OR NULLIF(BTRIM(COALESCE(stale.failure_message, '')), '') IS NOT NULL
          OR NULLIF(BTRIM(COALESCE(stale.failure_details, '')), '') IS NOT NULL
        THEN jsonb_build_object('prior_failure', jsonb_build_object(
            'status', stale.status,
            'failure_class', stale.failure_class,
            'failure_message', stale.failure_message,
            'failure_details', stale.failure_details,
            'updated_at', stale.updated_at
        ))
        ELSE '{}'::jsonb
    END)`

const priorFailureWorkSQL = `(CASE
        WHEN work.status IN ('failed', 'dead_letter')
          OR NULLIF(BTRIM(COALESCE(work.failure_class, '')), '') IS NOT NULL
          OR NULLIF(BTRIM(COALESCE(work.failure_message, '')), '') IS NOT NULL
          OR NULLIF(BTRIM(COALESCE(work.failure_details, '')), '') IS NOT NULL
        THEN jsonb_build_object('prior_failure', jsonb_build_object(
            'status', work.status,
            'failure_class', work.failure_class,
            'failure_message', work.failure_message,
            'failure_details', work.failure_details,
            'updated_at', work.updated_at
        ))
        ELSE '{}'::jsonb
    END)`

// PriorFailureWorkSQL is priorFailureWorkSQL for a writer outside this package
// that updates fact_work_items under the `work` alias and rewrites
// failure_details, such as the admin operator note (#7388): it keeps the row's
// current failure evidence under `prior_failure` instead of replacing it. It is
// the same constant, so the fold keeps one definition.
const PriorFailureWorkSQL = priorFailureWorkSQL
