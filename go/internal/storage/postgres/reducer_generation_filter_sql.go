// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/domain"
	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

// The active fact-work-item CTE family lives in pgshared
// (ActiveFactWorkItemsScopeStateCTE, ActiveFactWorkItemsScopeJoinWhere,
// ActiveFactWorkItemsCTE, ActiveFactWorkItemsPerRowCTE) so the status store
// leaf and the root observers compose byte-identical SQL; these root names
// bind those definitions for the existing root callers.
const (
	activeFactWorkItemsScopeStateCTE  = pgshared.ActiveFactWorkItemsScopeStateCTE
	activeFactWorkItemsScopeJoinWhere = pgshared.ActiveFactWorkItemsScopeJoinWhere
	activeFactWorkItemsFromWhere      = pgshared.ActiveFactWorkItemsFromWhere
	activeFactWorkItemsCTE            = pgshared.ActiveFactWorkItemsCTE
	activeFactWorkItemsPerRowCTE      = pgshared.ActiveFactWorkItemsPerRowCTE
)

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
        AND COALESCE(stale.payload->>'` + contractsupply.PayloadKeyTrigger + `', '') <> '` + contractsupply.TriggerManifestDependency + `'
        AND (
          COALESCE(stale.payload->>'` + contractsupply.PayloadKeyFanOutOwed + `', '') = 'true'
          OR CASE
               WHEN jsonb_typeof(stale.payload->'` + contractsupply.PayloadKeyFanOutRemaining + `') = 'array'
               THEN jsonb_array_length(stale.payload->'` + contractsupply.PayloadKeyFanOutRemaining + `') > 0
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
// A readiness-gated domain (reducer_claim_readiness_domains) must NOT be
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
// This CTE must be declared AFTER reducerClaimReadinessCTEs in the
// enclosing WITH clause so the readiness-gate predicate below can reference
// reducer_claim_readiness_domains; Postgres CTEs may only reference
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
)
`
}

const priorFailureStaleSQL = pgshared.PriorFailureStaleSQL

const priorFailureWorkSQL = pgshared.PriorFailureWorkSQL

// PriorFailureWorkSQL is priorFailureWorkSQL for a writer outside this package
// that updates fact_work_items under the `work` alias and rewrites
// failure_details, such as the admin operator note (#7388): it keeps the row's
// current failure evidence under `prior_failure` instead of replacing it. It is
// the same constant, so the fold keeps one definition.
const PriorFailureWorkSQL = priorFailureWorkSQL
