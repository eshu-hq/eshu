// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pgshared

import (
	"strings"

	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/domain"
	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
)

// SupersedeInactiveReducerExpiredHoldSQL matches a reducer work item whose
// claimed/running lease has already expired (or was never stamped) at the
// sweep clock $1 (#11916). A live lease (claim_until > $1) never matches.
const SupersedeInactiveReducerExpiredHoldSQL = `(stale.status IN ('claimed', 'running') AND (stale.claim_until IS NULL OR stale.claim_until <= $1))`

// SupersedeInactiveReducerSweepableStatusSQL matches the unleased statuses
// plus expired claimed/running holds (#11916). Keeping the unleased IN list
// intact and gating claimed/running strictly on expiry against $1 prevents
// the sweep from ever touching a live lease while freeing conflict keys held
// by expired stale rows.
const SupersedeInactiveReducerSweepableStatusSQL = `(stale.status IN ('pending', 'retrying', 'failed', 'dead_letter') OR ` + SupersedeInactiveReducerExpiredHoldSQL + `)`

// SupersedeInactiveReducerLockedColumnsSQL is the sweep lock step's SELECT
// list: the row identity the UPDATE terminalizes plus the generation columns
// the carrier CTE reads. Shared by the claim's sweep and the funnel's
// read-only sweep so both resolve the same locked membership.
const SupersedeInactiveReducerLockedColumnsSQL = `SELECT stale.work_item_id,
           stale.scope_id,
           stale.domain,
           stale.status,
           stale.generation_id,
           stale_generation.ingested_at AS generation_ingested_at`

// SupersedeInactiveReducerCarrierArmSQL is the #10269 carrier arm of the sweep
// lock step's WHERE clause: it also admits a pending/retrying Crossplane row
// on the scope's ACTIVE generation when an older stale sibling is queued, so
// the UPDATE can coalesce that sibling into it. Shared by the claim's sweep
// and the funnel's read-only sweep so the carrier set cannot drift between
// them. No leading or trailing newline: each call site supplies its own.
const SupersedeInactiveReducerCarrierArmSQL = `       -- #10269 carrier arm: also lock a pending/retrying Crossplane row
       -- on the scope's ACTIVE generation when an older stale sibling is
       -- queued, so the UPDATE can coalesce that sibling into it. Stale-
       -- generation carriers enter through the predicate above already;
       -- only the active generation needs this arm, and the UPDATE's
       -- generation recheck keeps these rows themselves un-superseded.
       -- One scan, one LockRows pass in work_item_id order: the #8205
       -- global lock order is unchanged.
       OR (stale.stage = 'reducer'
           AND stale.domain = 'crossplane_satisfied_by_materialization'
           AND stale.status IN ('pending', 'retrying')
           AND active_generation.generation_id IS NOT NULL
           AND scope.active_generation_id = active_generation.generation_id
           AND stale.generation_id = scope.active_generation_id
           AND EXISTS (
             SELECT 1
             FROM fact_work_items AS older_sibling
             JOIN scope_generations AS older_generation
               ON older_generation.scope_id = older_sibling.scope_id
              AND older_generation.generation_id = older_sibling.generation_id
             WHERE older_sibling.stage = 'reducer'
               AND older_sibling.domain = 'crossplane_satisfied_by_materialization'
               AND ($2::text[] IS NULL OR older_sibling.domain = ANY($2::text[]))
               AND older_sibling.scope_id = stale.scope_id
               AND older_sibling.work_item_id <> stale.work_item_id
               AND (older_sibling.status IN ('pending', 'retrying', 'failed', 'dead_letter')
                    OR (older_sibling.status IN ('claimed', 'running') AND (older_sibling.claim_until IS NULL OR older_sibling.claim_until <= $1)))
               AND (older_generation.ingested_at < stale_generation.ingested_at
                    OR (older_generation.ingested_at = stale_generation.ingested_at
                        AND older_generation.generation_id < stale_generation.generation_id))))`

// SupersededCrossplaneNewestCarrierCTE is the newest locked
// pending/retrying Crossplane carrier per scope, derived once from the locked
// set so the UPDATE probes it per row instead of re-scanning the locked set
// for every Crossplane candidate (measured: a per-row EXISTS over the locked
// CTE cost ~0.13 ms x carrier candidates on a 2,600-row sweep).
// AS MATERIALIZED is load-bearing: the inlined form re-ran the DISTINCT ON
// as a per-row subquery scan under the UPDATE's left join (same probe).
// Shared verbatim by the claim's sweep and the funnel's read-only sweep: both
// statements name their locked set superseded_stale_reducer_locked, so this
// text resolves identically in each.
const SupersededCrossplaneNewestCarrierCTE = `-- Newest locked pending/retrying Crossplane carrier per scope, derived
-- once from the locked set so the UPDATE probes it per row instead of
-- re-scanning the locked set for every Crossplane candidate (measured:
-- a per-row EXISTS over the locked CTE cost ~0.13 ms x carrier
-- candidates on a 2,600-row sweep). AS MATERIALIZED is load-bearing:
-- the inlined form re-ran the DISTINCT ON as a per-row subquery scan
-- under the UPDATE's left join (same probe).
superseded_crossplane_newest_carrier AS MATERIALIZED (
    SELECT DISTINCT ON (carrier.scope_id)
           carrier.scope_id,
           carrier.generation_ingested_at,
           carrier.generation_id
    FROM superseded_stale_reducer_locked AS carrier
    WHERE carrier.domain = 'crossplane_satisfied_by_materialization'
      AND carrier.status IN ('pending', 'retrying')
    ORDER BY carrier.scope_id,
             carrier.generation_ingested_at DESC,
             carrier.generation_id DESC
),`

// SupersedeInactiveReducerUpdateRowFiltersSQL is the per-row filter block of
// the sweep UPDATE's WHERE clause: the scope join plus the stage/status
// recheck, the older-generation recheck, and the #10269 carrier gate.
// Shared by the claim's sweep UPDATE and the funnel's read-only generations
// SELECT so the terminalized set cannot drift between them. Starts at the
// scope join with no leading AND: each call site supplies its own WHERE
// prefix.
const SupersedeInactiveReducerUpdateRowFiltersSQL = `scope.scope_id = stale.scope_id
      AND stale.stage = 'reducer'
      AND ` + SupersedeInactiveReducerSweepableStatusSQL + `
      -- The lock step also locks active-generation Crossplane carriers
      -- (#10269 arm above); they are never themselves superseded. Every
      -- other locked row passed the lock predicate's generation guard
      -- (older than active or retired NULL-active superseded), so IS DISTINCT
      -- FROM is the whole generation recheck (#11703).
      AND stale.generation_id IS DISTINCT FROM scope.active_generation_id
      -- #10269: a Crossplane row is superseded only when the locked set
      -- holds a newer carrier for the same scope: same domain, strictly
      -- newer generation in activation order (ingested_at, then
      -- generation_id — never updated_at, which claim/retry stamps
      -- rewrite), with the status the EvalPlanQual recheck confirmed at
      -- lock time still pending/retrying. The carrier set is
      -- conservative by design: claimed/running siblings are never in
      -- the carrier set (superseded_crossplane_newest_carrier admits
      -- pending/retrying only, and live leases never enter the locked
      -- set; an in-flight carrier can still dead-letter, and
      -- superseded is unreplayable, so pruning against it could destroy
      -- the only fallback), and a failed/dead_letter newest sibling
      -- absorbs nothing, so the older row survives to claim and rebind
      -- (#10106). A snapshot EXISTS over the live table was proven live
      -- to destroy that fallback when the carrier was claimed between
      -- snapshot and lock; membership in the lock step's output is the
      -- race-free form of the same check. Chain transitivity: a middle
      -- row is both carrier (for older rows) and superseded (against a
      -- newer carrier) in this one update.
      AND (stale.domain <> 'crossplane_satisfied_by_materialization'
           OR EXISTS (
             SELECT 1
             FROM superseded_crossplane_newest_carrier AS carrier
             JOIN scope_generations AS carrier_stale_generation
               ON carrier_stale_generation.scope_id = stale.scope_id
              AND carrier_stale_generation.generation_id = stale.generation_id
             WHERE carrier.scope_id = stale.scope_id
               AND (carrier.generation_ingested_at > carrier_stale_generation.ingested_at
                    OR (carrier.generation_ingested_at = carrier_stale_generation.ingested_at
                        AND carrier.generation_id > carrier_stale_generation.generation_id))))`

// SupersedeInactiveReducerGenerationsJoin is the LATERAL join chain the sweep
// composes onto fact_work_items AS stale (#11703): joining ingestion_scopes
// first and probing scope_generations via LATERAL LIMIT 1 avoids the composite
// (scope_id, generation_id) 1-row misestimate that would otherwise turn a
// LEFT JOIN on active_generation into a Cartesian nested loop over all scopes.
const SupersedeInactiveReducerGenerationsJoin = `JOIN ingestion_scopes AS scope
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

// SupersedeInactiveReducerGenerationsPredicate selects the unleased rows and
// expired claimed/running holds (#11916) of an older, inactive generation — or
// a retired scope's terminally 'superseded' generation when
// active_generation_id IS NULL (#11703) — that the sweep may supersede,
// preserving readiness (#4445/#7664) for unleased rows and fan-out debt
// (#10060). Live leases (claim_until > $1) never match.
var SupersedeInactiveReducerGenerationsPredicate = `stale.stage = 'reducer'
      AND ` + SupersedeInactiveReducerSweepableStatusSQL + `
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
            ` + SupersedeInactiveReducerExpiredHoldSQL + `
            OR ` + ReducerClaimReadinessGateSQL("stale", "supersede_readiness_req", "supersede_readiness_phase") + `
            OR ` + ReducerClaimReadinessGateForGenerationSQL("stale", "scope.active_generation_id", "supersede_active_readiness_req", "supersede_active_readiness_phase") + `
          )
        )
        OR (
          scope.active_generation_id IS NULL
          AND stale_generation.status = 'superseded'
        )
      )
      AND ` + SupplyChainFanOutDebtSpareSQL + `
`

// SupplyChainFanOutDebtSpareSQL is the #10060 fan-out-debt spare: a
// supply_chain_impact row (outside the manifest-dependency marker chain)
// that still owes holder fan-out is never stale-superseded or claim-fenced,
// because its payload is the only record of the unreached holders. Shared
// verbatim by the sweep predicate above and the claim-time stale gate
// (reducer_claim_stale_gate_sql.go) so the spare cannot drift between the
// row that terminalizes and the row that fences hand-out.
var SupplyChainFanOutDebtSpareSQL = `NOT (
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

// SupersedeInactiveReducerGenerationsCTE terminalizes unleased and expired-lease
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
// readiness-gate predicate is the OR of ReducerClaimReadinessGateSQL evaluated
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
// SupersedeInactiveReducerGenerationsCTE is the unbounded, blocking-lock
// form of the sweep CTEs, kept as the canonical text the shape pins and
// the prior-failure enumerations read. Since #10863 no claim statement
// composes it: claims fence stale rows through the read-only gate
// (reducer_claim_stale_gate_sql.go) and the standalone periodic sweep
// (supersedeStaleReducerGenerationsQuery) composes the bounded
// SKIP LOCKED form from the same builder.
var SupersedeInactiveReducerGenerationsCTE = SupersedeInactiveReducerGenerationsCTEs(`
    ORDER BY stale.work_item_id COLLATE "C"
    FOR NO KEY UPDATE OF stale
`)

// SupersedeInactiveReducerGenerationsCTEs renders the sweep CTE chain
// (lock step, Crossplane carrier, terminal UPDATE) with a caller-chosen
// lock-step tail: the ORDER BY plus locking clause, optionally bounded by
// a LIMIT. The predicate, carrier arm, carrier CTE, and UPDATE are shared
// verbatim across every tail.
func SupersedeInactiveReducerGenerationsCTEs(lockTail string) string {
	return SupersedeInactiveReducerGenerationsCTEsAfter(lockTail, "")
}

// SupersedeInactiveReducerGenerationsCTEsAfter is
// SupersedeInactiveReducerGenerationsCTEs with an optional keyset cursor
// on the lock step: when afterParam names a text parameter (for example
// "$4"), the whole lock-step disjunction (stale predicate OR
// active-generation carrier arm) is parenthesized and ANDed with
// stale.work_item_id past that parameter, empty meaning the first window.
// The cursor applies to both arms, so a window can never lock a stale row
// on one side of the cursor and its carrier on the other and then
// supersede it: the carrier check still probes only this statement's
// locked set (SupersededCrossplaneNewestCarrierCTE), so chunking at a
// cursor boundary only ever spares more. An empty afterParam renders the
// canonical text byte-for-byte, which the shape pins read.
func SupersedeInactiveReducerGenerationsCTEsAfter(lockTail string, afterParam string) string {
	// Top-level prefilter implied by both arms lets Postgres scan only unleased
	// or expired-lease reducer rows and skip LATERAL probes for live rows
	// (#11703, #11916).
	lockPrefilter := `WHERE stale.stage = 'reducer'
      AND ` + SupersedeInactiveReducerSweepableStatusSQL + `
      AND (
        stale.generation_id IS DISTINCT FROM scope.active_generation_id
        OR (stale.domain = 'crossplane_satisfied_by_materialization'
            AND stale.status IN ('pending', 'retrying'))
      )
      AND ((` + SupersedeInactiveReducerGenerationsPredicate + `)
` + SupersedeInactiveReducerCarrierArmSQL + `)`
	lockWhere := strings.Join([]string{lockPrefilter, lockTail}, "")
	if afterParam != "" {
		lockWhere = lockPrefilter + `
      AND (` + afterParam + `::text = '' OR stale.work_item_id COLLATE "C" > ` + afterParam + `::text)` + lockTail
	}
	return `
superseded_stale_reducer_locked AS (
    ` + SupersedeInactiveReducerLockedColumnsSQL + `
    FROM fact_work_items AS stale
    ` + SupersedeInactiveReducerGenerationsJoin + `
    ` + lockWhere + `),
` + SupersededCrossplaneNewestCarrierCTE + `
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
        ) || ` + PriorFailureStaleSQL + `)::text
    FROM ingestion_scopes AS scope
    WHERE stale.work_item_id = ANY(ARRAY(SELECT work_item_id FROM superseded_stale_reducer_locked))
      AND ` + SupersedeInactiveReducerUpdateRowFiltersSQL + `
    RETURNING stale.work_item_id
)
`
}
