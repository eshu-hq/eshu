// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

// The base digests below were taken at commit 662083f413 (origin/main when
// #11234 started) by a throwaway dump test; the frozen gate in
// testdata/stale_gate_pre_11234.sql was written by the same run. The batch and
// single digests were re-pinned when #10880 PR-B2 enrolled the
// supply_chain_impact_supports_not_ready class, and again when #10880 PR-C0
// enrolled supply_chain_impact_fact_write_stopped, and again when #11327 enrolled
// supply_chain_impact_go_evidence_changed: the claim statements embed the
// non-counting class list (ReducerClaimAttemptCountCaseSQL), so each added
// predicate moved their bytes outside the gate; the funnel carries no class list
// and keeps its base digest. Enrolling another non-counting class re-pins the two
// the same way. The batch digest was re-pinned again for #11366, which adds a
// second UNION arm to gate_waited_generations (older undrained baseline
// windows): the arm sits outside the stale gate by design, and the re-pin
// records exactly that reviewed movement and nothing else. The batch digest was
// re-pinned once more when #11327 rebased onto the post-#11366 main: the batch
// statement then carried both the second UNION arm and the
// supply_chain_impact_go_evidence_changed class, while the single statement
// carried only the class (the arm is batch-only), so the single digest moved
// from 8aa7 to 2f84 for exactly that enrollment and nothing else. Both the
// batch and the single digests move again for #11615: the claim SELECTs
// carry work.last_requeue_reason read-only (outer SELECT included), and
// nothing else outside the gate changes. Both digests move again for #11875:
// enrolling completion_wake_lock_contention in nonCountingReducerRetryFailureClasses
// adds its predicate to ReducerClaimAttemptCountCaseSQL in both claim statements.
// The batch and funnel digests move for #11891: filtering source_heads to
// admitted representatives updates ReducerClaimBatchRepresentativeCTEs(),
// which both ClaimReducerWorkBatchQuery and reducerClaimBatchFunnelQuery
// compose; the single-claim statement is untouched. All three digests (batch,
// single, and funnel) move for #11903: enrolling aws_cloud_image_materialization
// in reducerClaimReadinessRequirementsSQL adds one row to the readiness VALUES
// CTE outside the stale gate in every claim statement. The batch and funnel
// digests move again for #11916: live_fence_keys drops claim_until > $1,
// carries work_item_id, and applies work_item_id <> reps.work_item_id in
// source_heads and candidate (both inside ReducerClaimBatchRepresentativeCTEs,
// which batch and funnel compose; single-claim is untouched). All three digests
// (batch, single, and funnel) move for #11941: reducerClaimReadinessRequirementsCTE
// adds reducer_claim_readiness_domains and reducerClaimReadinessGateForGenerationSQL
// probes domain_readiness_gates on its covering primary key (scope_id, generation_id,
// gate_class, gate_unit_id) INCLUDE (ready) AND ready = TRUE. The batch and single
// digests move for #12143: ClaimReducerWorkBatchQuery adds the non-blocking
// locked_fenced CTE ahead of claimed (the funnel query stops at candidate and
// keeps its digest).
// The batch and single digests move again for #11943 Stage 2B-1: enrolling
// supply_chain_impact_catalog_asset_index_not_ready in
// nonCountingReducerRetryFailureClasses adds its predicate to
// ReducerClaimAttemptCountCaseSQL in both claim statements while the funnel
// keeps its base digest.
// The batch and single digests move again for #12221: enrolling
// aws_relationship_target_not_ready in nonCountingReducerRetryFailureClasses
// adds its predicate to ReducerClaimAttemptCountCaseSQL in both claim
// statements while the funnel keeps its base digest.
// The batch and single digests move again for #12224: enrolling
// dns_record_nodes_not_ready in nonCountingReducerRetryFailureClasses adds its
// predicate to ReducerClaimAttemptCountCaseSQL in both claim statements while
// the funnel keeps its base digest.
// The batch and single digests move again for #12231: enrolling
// kubernetes_topology_nodes_not_ready in nonCountingReducerRetryFailureClasses
// and the kubernetes_topology_materialization readiness rows adds their text to
// both claim statements; the funnel moves for the readiness rows only.
// All three digests move again for #12462: enrolling
// cloud_resource_ownership_nodes_not_ready in
// nonCountingReducerRetryFailureClasses and the
// cloud_resource_ownership_correlation readiness rows adds their text to both
// claim statements; the funnel moves for the readiness rows only.
// The batch and funnel digests move for #11941 Wave 11B-PR1: zero-DDL
// ClaimBatch scan consolidation (single global claimed/running live_fence_keys
// scan, CASE-guarded $6-capped semantic_scalars, and single active_reducer_work
// scan feeding semantic_ranked, the readiness set, and base) lives in
// reducerClaimBatchCandidateChainCTEs(), which both ClaimReducerWorkBatchQuery
// and reducerClaimBatchFunnelQuery compose; the single-claim statement is
// untouched. The batch digest moves for #11941 Wave 16A (PR3): adding the
// static NVD baseline prefix predicate to NVDBaselineUndrainedGenerationRowsSQL
// inside gate_waited_generations matches migration 510's partial index; single
// and funnel are untouched. All three move for #12876 (observability-only
// readiness exemption + ClaimBatch lane-scoped reducer_source_inflight and
// reps_ranked live_fence_keys LEFT JOIN). The batch and funnel digests move
// for #12918: the NornicDB projector-drain and semantic-cap CTEs and the
// unused readiness-requirements list leave the claim, the batch limit
// renumbers to $5, locked_search_doc_reserved guards on $5 > 1 so single-item
// Claim preserves priority-0 ordering, and the single-claim statement is
// deleted (Claim now delegates to ClaimBatch), so its digest pin is gone.
// The batch digest moves for #12918 PR 2: retiring fact_work_item_leases
// dual-writes removes reducerQueueLeaseMirrorCTE (stale_leases_cleared +
// leased) from ClaimReducerWorkBatchQuery; the funnel query stops at
// candidate and keeps its digest.
// The batch and funnel digests move for the claim CTE scan cleanup:
// active_reducer_work is declared ahead of the stale gate (outside the gate
// text this guard swaps) with its fan-out payload probes gated to
// supply_chain_impact rows, base reads the readiness gate as two bounded
// LEFT JOINs, the dead gate columns are deleted, source_heads and
// candidate read reps.not_live_fenced, candidate carries
// (conflict_domain, ckey) into locked_fenced, and the funnel drops its two
// always-zero stage counts. The frozen pre-#11234 gate text and its digest
// are unchanged.
// The batch and funnel digests move for the claim sort and window collapse
// (#12919 PR 3b): reps_ranked collapses its dual windows (w_same + w_fairsame)
// into a single w_fairsame sort/WindowAgg, source_heads switches to
// DISTINCT ON, locked_rest replaces its full-backlog w_gate_boost window with
// the 1-row gate_boost_winner CTE, and both lock arms lead their projections
// with fixed-width sort columns. The frozen pre-#11234 gate text and its
// digest are unchanged.
// The batch and funnel digests move for the #12991 platform_graph producer
// priority in w_fairsame: base adds conflict_producer_rank and w_fairsame
// orders deployment_mapping ahead of shared platform_graph consumers. The
// frozen pre-#11234 gate text and its digest are unchanged.
// The batch digest moves for #12919 Wave 48C: nonCountingReducerRetryFailureClasses
// is now derived from WaitingDeferralMap() instead of a duplicated slice, emitting
// the identical 52-class OR set in WaitingDeferralMap() order with zero semantic
// or stale-gate change; the funnel and frozen pre-#11234 gate digests are unchanged.
// The batch and funnel digests move for #11941 Pivot 1d: active_reducer_work
// and live_fence_keys single-detoast work_item_id and ckey by empty-string
// concatenation (keeping scope_id plain), base drops unused w.scope_id, and
// reps_ranked projects not_live_fenced behind OFFSET 0 ahead of w_fairsame so
// lfk keys stay out of the sort tuplestore without adding a Merge Join sort.
// The batch digest moves for #11184: ClaimReducerWorkBatchQuery adds read-only
// replay_attempt_baseline to RETURNING and outer SELECT (funnel and frozen
// pre-#11234 gate digests unchanged).
// The batch digest moves for #11109: enrolling
// reducer_handler_abandoned_at_shutdown_bounded in
// nonCountingReducerRetryFailureClasses adds its predicate to
// ReducerClaimAttemptCountCaseSQL (52-class OR set becomes 53) while the
// funnel keeps its base digest.
// The batch and funnel digests move for #11941 (defer supply_chain_impact
// fanout payload probe, guard base's domain_readiness_gates join on
// readiness_req.domain IS NOT NULL, project base/lfk conflict keys with
// COLLATE "C" and reps PARTITION BY domain COLLATE "C", and replace
// source_heads DISTINCT ON with HashAggregate min(domain_order_rn)). The
// frozen pre-#11234 gate text and its digest are unchanged.
// The batch digest moves for #13746: enrolling the single shared
// rule_pack_nodes_not_ready class in nonCountingReducerRetryFailureClasses
// adds one predicate to ReducerClaimAttemptCountCaseSQL; the funnel and the
// frozen pre-#11234 gate digests are unchanged.
// The batch digest moves for #13819: removing the 9 retired per-domain
// *_nodes_not_ready classes (replaced by rule_pack_nodes_not_ready after the
// declarative rule-pack migrations) removes their predicates from
// ReducerClaimAttemptCountCaseSQL; the funnel and frozen pre-#11234 gate
// digests are unchanged.
const (
	staleGate11234PreGateSHA    = "30a3fd23ee77b417d8c6cd5a981dfae7953c30749f8552953f41b766a38b3aeb"
	staleGate11234BaseBatchSHA  = "5ac63e57efb79f3807846e77a0532a85330bd846e989bddf408881a4fda880a6"
	staleGate11234BaseFunnelSHA = "2ab02f1109cb112bde073ecec793426ee9fcb02adb7ece77a63f8a73b5d76b49"
)

func staleGate11234Digest(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// staleGate11234PreGate returns the frozen pre-#11234 gate text with its
// comment header stripped, after checking it is the base text byte for
// byte.
func staleGate11234PreGate(t testing.TB) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "stale_gate_pre_11234.sql"))
	if err != nil {
		t.Fatalf("read frozen pre-#11234 gate: %v", err)
	}
	text := string(raw)
	for strings.HasPrefix(text, "--") {
		_, text, _ = strings.Cut(text, "\n")
	}
	// The base text ends in ")"; the file adds one newline for the
	// end-of-file hook.
	text = strings.TrimSuffix(text, "\n")
	if got := staleGate11234Digest(text); got != staleGate11234PreGateSHA {
		t.Fatalf("frozen pre-#11234 gate digest = %s, want the base digest %s", got, staleGate11234PreGateSHA)
	}
	return text
}

// staleGate11234SwapGate returns query with the shipped gate replaced by
// gate, failing unless the shipped gate occurs exactly once. The frozen
// pre-#11234 gate reads reducer_claim_readiness_requirements, which the
// shipped claim stopped composing in #12918, so a swap that needs it
// re-injects the CTE at the head of the WITH list (its base position).
func staleGate11234SwapGate(t testing.TB, query, gate string) string {
	t.Helper()
	if n := strings.Count(query, ReducerClaimStaleGateCTEs()); n != 1 {
		t.Fatalf("query composes the stale gate %d times, want 1", n)
	}
	swapped := strings.Replace(query, ReducerClaimStaleGateCTEs(), gate, 1)
	if strings.Contains(gate, "reducer_claim_readiness_requirements") &&
		!strings.Contains(swapped, "reducer_claim_readiness_requirements(") {
		swapped = strings.Replace(swapped, "WITH ", "WITH "+reducerClaimReadinessRequirementsCTE()+",\n", 1)
	}
	return swapped
}

// staleGate11234OutsideGateDigest is the digest of query with its gate
// swapped back to the pre-#11234 text: equal to the base statement's
// digest exactly when nothing outside the gate changed.
func staleGate11234OutsideGateDigest(t testing.TB, query, pre string) string {
	t.Helper()
	return staleGate11234Digest(staleGate11234SwapGate(t, query, pre))
}

// TestStaleGate11234LeavesEveryOtherByteUnchanged pins #11234's scope: in
// the batch claim and the funnel, every byte outside the
// stale gate (the candidate chain, the FOR UPDATE SKIP LOCKED lock arms,
// their EvalPlanQual rechecks, the claim UPDATE and RETURNING) is the base
// text. A seeded edit to the lock text must break the digest.
func TestStaleGate11234LeavesEveryOtherByteUnchanged(t *testing.T) {
	t.Parallel()
	pre := staleGate11234PreGate(t)
	for name, c := range map[string]struct{ query, want string }{
		"batch":  {ClaimReducerWorkBatchQuery, staleGate11234BaseBatchSHA},
		"funnel": {reducerClaimBatchFunnelQuery, staleGate11234BaseFunnelSHA},
	} {
		if got := staleGate11234OutsideGateDigest(t, c.query, pre); got != c.want {
			t.Fatalf("%s statement outside the stale gate differs from base: digest %s, want %s", name, got, c.want)
		}
	}
	// Seeded violation: a lock-text edit is caught.
	for _, edit := range [][2]string{{"SKIP LOCKED", "NOWAIT"}, {"RETURNING", "RETURNING  "}} {
		if !strings.Contains(ClaimReducerWorkBatchQuery, edit[0]) {
			t.Fatalf("seeded edit anchor %q missing from the batch claim", edit[0])
		}
		mutated := strings.Replace(ClaimReducerWorkBatchQuery, edit[0], edit[1], 1)
		if staleGate11234OutsideGateDigest(t, mutated, pre) == staleGate11234BaseBatchSHA {
			t.Fatalf("seeded edit %q -> %q was not caught by the digest guard", edit[0], edit[1])
		}
	}
}

// staleGate11234BodyHead opens the stale_reducer_candidates CTE in both
// the base and the shipped gate.
const staleGate11234BodyHead = "stale_reducer_candidates AS MATERIALIZED ("

// staleGate11234CheckBody returns nil when gate's stale_reducer_candidates
// body is the base body with the #11234 join-order fence (FROM stale_gate_rows,
// CROSS JOIN LATERAL ... OFFSET 0 carrying the base active-generation ON text
// verbatim via LEFT JOIN for #11703) and the #11703 NULL-active retired-scope
// generation-guard arm (strictly gated on stale_generation.status = 'superseded',
// wrapping the base active-generation guard + readiness block verbatim). Any
// other difference fails.
func staleGate11234CheckBody(pre, gate string) error {
	_, preBody, okPre := strings.Cut(pre, staleGate11234BodyHead)
	_, gateBody, okGate := strings.Cut(gate, staleGate11234BodyHead)
	if !okPre || !okGate {
		return fmt.Errorf("stale_reducer_candidates missing (pre %v, shipped %v)", okPre, okGate)
	}
	// The base ON text of the active-generation join, from the base
	// claim_active_generations, compared line by line without indentation.
	_, preCAG, _ := strings.Cut(pre, "JOIN scope_generations AS active_generation\n")
	preOn, _, _ := strings.Cut(preCAG, "\n),")
	onLines := staleGate11234TrimmedLines(preOn)
	if len(onLines) != 2 {
		return fmt.Errorf("base active-generation ON text has %d lines, want 2: %q", len(onLines), preOn)
	}
	const (
		preGenStart  = "      AND stale.generation_id <> scope.active_generation_id"
		preGenEnd    = "      AND NOT ("
		gateGenStart = "      AND (\n        (\n          scope.present_active_generation_id IS NOT NULL\n          AND stale.generation_id <> scope.active_generation_id"
		gateNullArm  = "\n        )\n        OR (\n          scope.active_generation_id IS NULL\n          AND stale_generation.status = 'superseded'\n        )\n      )\n"
		preFrom      = "    FROM fact_work_items AS stale"
		gateFrom     = "    FROM stale_gate_rows AS stale"
		preJoin      = "    JOIN claim_active_generations AS scope ON scope.scope_id = stale.scope_id"
		gateOpen     = "    CROSS JOIN LATERAL ("
		gateClose    = "    ) AS scope"
	)
	// Strip the #11703 wrapper from gateBody so the base active-generation guard
	// and readiness block compare line-for-line (trimmed) against preBody, while
	// pinning the exact NULL-active 'superseded' arm.
	gHead, gRest, ok := strings.Cut(gateBody, "\n"+gateGenStart+"\n")
	if !ok {
		return fmt.Errorf("shipped body missing #11703 generation guard wrapper")
	}
	gWrapped, gTail, ok := strings.Cut(gRest, gateNullArm)
	if !ok {
		return fmt.Errorf("shipped body missing #11703 NULL-active superseded arm")
	}
	pHead, pRest, ok := strings.Cut(preBody, "\n"+preGenStart+"\n")
	if !ok {
		return fmt.Errorf("base body missing generation guard start")
	}
	pWrapped, pTail, ok := strings.Cut(pRest, "\n"+preGenEnd+"\n")
	if !ok {
		return fmt.Errorf("base body missing fan-out debt spare anchor")
	}
	// Compare the wrapped active-generation guard verbatim against base and
	// verify the readiness OR-pair matches the shipped domain_readiness_gates
	// predicate (#11941).
	const readinessSplit = "AND (\n            NOT EXISTS ("
	gGenPart, gReadinessPart, okG := strings.Cut(gWrapped, readinessSplit)
	pGenPart, _, okP := strings.Cut(pWrapped, "AND (\n        NOT EXISTS (")
	if !okG || !okP {
		return fmt.Errorf("missing readiness split inside wrapped active-generation guard (gate=%v, pre=%v)", okG, okP)
	}
	if strings.Join(staleGate11234TrimmedLines(gGenPart), "\n") != strings.Join(staleGate11234TrimmedLines(pGenPart), "\n") {
		return fmt.Errorf("wrapped active-generation ordering guard differs from base")
	}
	wantReadiness := "(\n            " +
		reducerClaimReadinessGateSQL("stale", "supersede_readiness_req", "supersede_readiness_phase") +
		"\n            OR " +
		reducerClaimReadinessGateForGenerationSQL("stale", "scope.active_generation_id", "supersede_active_readiness_req", "supersede_active_readiness_phase") +
		"\n          )"
	if strings.Join(staleGate11234TrimmedLines("(\n            NOT EXISTS ("+gReadinessPart), "\n") != strings.Join(staleGate11234TrimmedLines(wantReadiness), "\n") {
		return fmt.Errorf("wrapped readiness predicate differs from shipped domain_readiness_gates gate")
	}
	// Tail: the deferred supply_chain_impact fan-out debt spare PK lookup
	// (#11941) wraps the base pgshared.SupplyChainFanOutDebtSpareSQL verbatim, and the
	// Crossplane carrier tail after it remains byte-identical to base.
	const crossplaneAnchor = "\n      AND (stale.domain <> 'crossplane_satisfied_by_materialization'\n"
	pSpare, pCarrier, okPSpare := strings.Cut(preGenEnd+"\n"+pTail, crossplaneAnchor)
	gSpare, gCarrier, okGSpare := strings.Cut(gTail, crossplaneAnchor)
	if !okPSpare || !okGSpare {
		return fmt.Errorf("missing crossplane carrier anchor in tail (pre=%v, shipped=%v)", okPSpare, okGSpare)
	}
	if pSpare != "      AND "+pgshared.SupplyChainFanOutDebtSpareSQL {
		return fmt.Errorf("base spare predicate no longer matches pgshared.SupplyChainFanOutDebtSpareSQL")
	}
	wantDeferredSpare := `      AND (
        stale.domain <> 'supply_chain_impact'
        OR NOT (
          (
            scope.present_active_generation_id IS NOT NULL
            AND stale.generation_id <> scope.active_generation_id
            AND (
              stale_generation.ingested_at < scope.active_ingested_at
              OR (
                stale_generation.ingested_at = scope.active_ingested_at
                AND stale_generation.generation_id < scope.active_generation_id
              )
            )
          )
          OR (
            scope.active_generation_id IS NULL
            AND stale_generation.status = 'superseded'
          )
        )
        OR EXISTS (
          SELECT 1
          FROM (
            SELECT stale_fwi.domain, stale_fwi.payload
            FROM fact_work_items AS stale_fwi
            WHERE stale_fwi.work_item_id = stale.work_item_id
          ) AS stale
          WHERE ` + pgshared.SupplyChainFanOutDebtSpareSQL + `
        )
      )`
	if gSpare != wantDeferredSpare {
		return fmt.Errorf("shipped fan-out debt spare wrapper differs from expected #11941 deferred PK probe")
	}
	if gCarrier != pCarrier {
		return fmt.Errorf("shipped Crossplane carrier tail differs from base")
	}
	// Head (SELECT, FROM, LATERAL lookup, stale_generation JOIN, stage/status/domain).
	preLines := strings.Split(pHead, "\n")
	gateLines := strings.Split(gHead, "\n")
	replaced := 0
	j := 0
	for i := 0; i < len(preLines); i++ {
		if j >= len(gateLines) {
			return fmt.Errorf("shipped body head ends early at base line %d", i)
		}
		switch preLines[i] {
		case preFrom:
			if gateLines[j] != gateFrom {
				return fmt.Errorf("FROM line = %q, want %q", gateLines[j], gateFrom)
			}
			replaced++
			j++
			continue
		case preJoin:
			if gateLines[j] != gateOpen {
				return fmt.Errorf("scope join = %q, want %q", gateLines[j], gateOpen)
			}
			end := j + 1
			for end < len(gateLines) && gateLines[end] != gateClose {
				end++
			}
			if end == len(gateLines) {
				return fmt.Errorf("lateral lookup is not closed by %q", gateClose)
			}
			want := []string{
				"SELECT scope.scope_id,",
				"scope.active_generation_id,",
				"active_generation.generation_id AS present_active_generation_id,",
				"active_generation.ingested_at AS active_ingested_at",
				"FROM ingestion_scopes AS scope",
				"LEFT JOIN scope_generations AS active_generation",
				onLines[0],
				onLines[1],
				"WHERE scope.scope_id = stale.scope_id",
				"OFFSET 0",
			}
			got := staleGate11234TrimmedLines(strings.Join(gateLines[j+1:end], "\n"))
			if strings.Join(got, "\n") != strings.Join(want, "\n") {
				return fmt.Errorf("lateral lookup =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
			replaced++
			j = end + 1
			continue
		}
		if gateLines[j] != preLines[i] {
			return fmt.Errorf("body line differs from base: %q, base %q", gateLines[j], preLines[i])
		}
		j++
	}
	if j != len(gateLines) {
		return fmt.Errorf("shipped body head has %d extra lines", len(gateLines)-j)
	}
	if replaced != 2 {
		return fmt.Errorf("replaced %d base lines, want exactly 2", replaced)
	}
	return nil
}

// staleGate11234TrimmedLines splits s into its non-empty lines without
// surrounding whitespace.
func staleGate11234TrimmedLines(s string) []string {
	var out []string
	for _, line := range strings.Split(s, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			out = append(out, line)
		}
	}
	return out
}

// staleGate11234CheckColumns returns nil when stale_gate_rows selects every
// column the stale_reducer_candidates body reads through the stale alias
// (arbiter-11234-fix-e decision 1).
func staleGate11234CheckColumns(gate string) error {
	_, rows, _ := strings.Cut(gate, "stale_gate_rows AS MATERIALIZED (")
	selectList, _, _ := strings.Cut(rows, "FROM active_reducer_work AS work")
	have := map[string]bool{}
	for _, m := range regexp.MustCompile(`work\.([a-z_]+)`).FindAllStringSubmatch(selectList, -1) {
		have[m[1]] = true
	}
	_, body, _ := strings.Cut(gate, staleGate11234BodyHead)
	read := regexp.MustCompile(`\bstale\.([a-z_]+)`).FindAllStringSubmatch(body, -1)
	if len(read) == 0 {
		return fmt.Errorf("body reads no stale column")
	}
	for _, m := range read {
		if !have[m[1]] {
			return fmt.Errorf("body reads stale.%s, which stale_gate_rows does not select", m[1])
		}
	}
	return nil
}

// TestStaleGate11234KeepsTheStalePredicate pins that #11234 changed only
// where the gate's rows and active generation come from, not which rows it
// fences (arbiter-11234-accept decision 1): the body is the base body with
// exactly two lines replaced, stale_gate_rows carries every column the
// body reads, and the prefilter narrows only by conditions the base body
// already applies. Seeded mutants of each rule must fail.
func TestStaleGate11234KeepsTheStalePredicate(t *testing.T) {
	t.Parallel()
	pre := staleGate11234PreGate(t)
	gate := ReducerClaimStaleGateCTEs()
	if err := staleGate11234CheckBody(pre, gate); err != nil {
		t.Fatalf("stale gate body: %v", err)
	}
	if err := staleGate11234CheckColumns(gate); err != nil {
		t.Fatalf("stale gate columns: %v", err)
	}
	for name, mutant := range map[string][2]string{
		"third body line":       {"AND stale.status IN ('pending', 'retrying')", "AND stale.status IN ('pending')"},
		"lateral ON text":       {"AND active_generation.scope_id = scope.scope_id", "AND active_generation.scope_id IS NOT NULL"},
		"lateral without fence": {"\n        OFFSET 0\n", "\n"},
		"null active failed":    {"AND stale_generation.status = 'superseded'", "AND stale_generation.status IN ('superseded', 'failed')"},
	} {
		mutated := strings.Replace(gate, mutant[0], mutant[1], 1)
		if mutated == gate {
			t.Fatalf("mutant %q anchor %q missing", name, mutant[0])
		}
		if staleGate11234CheckBody(pre, mutated) == nil {
			t.Fatalf("mutant %q passed the body guard", name)
		}
	}
	dropped := strings.Replace(gate, "           work.payload\n", "", 1)
	dropped = strings.Replace(dropped, "           work.status,\n", "           work.status\n", 1)
	if dropped == gate || staleGate11234CheckColumns(dropped) == nil {
		t.Fatal("mutant without work.payload passed the column guard")
	}
	_, preBody, _ := strings.Cut(pre, staleGate11234BodyHead)
	for _, cond := range []string{
		"stage = 'reducer'",
		"status IN ('pending', 'retrying')",
		"($2::text[] IS NULL OR stale.domain = ANY($2::text[]))",
		"stale.generation_id <> scope.active_generation_id",
	} {
		if !strings.Contains(preBody, cond) {
			t.Fatalf("base stale predicate lacks %q, which the prefilter assumes", cond)
		}
	}
	for _, want := range []string{
		"stale_gate_rows AS MATERIALIZED (",
		"WHERE active_generation_id IS NOT NULL",
		"WHERE active_scope.active_generation_id = work.generation_id",
		"AND active_scope.scope_id = work.scope_id",
	} {
		if !strings.Contains(gate, want) {
			t.Fatalf("stale gate missing %q", want)
		}
	}
	// The prefilter must not join ingestion_scopes per work row: the
	// NOT EXISTS anti-join over the OFFSET 0 active-only subquery keeps
	// hash-anti-join planning and unconditional (scope_id, generation_id)
	// parity. Scoped to stale_gate_rows, since stale_reducer_candidates
	// still reads ingestion_scopes (AS scope) for its own lookup.
	rowsHead, _, _ := strings.Cut(gate, staleGate11234BodyHead)
	for _, want := range []string{
		"AND NOT EXISTS (",
		"AND EXISTS (",
		"FROM active_reducer_work",
		"WHERE status IN ('pending', 'retrying')",
		"OFFSET 0",
	} {
		if !strings.Contains(rowsHead, want) {
			t.Fatalf("stale_gate_rows missing %q", want)
		}
	}
	if strings.Contains(rowsHead, "JOIN ingestion_scopes") {
		t.Fatal("stale_gate_rows still contains forbidden JOIN ingestion_scopes")
	}
}

// TestStaleGate11234DropsThePerScopeSet pins that no claim statement still
// builds the per-scope claim_active_generations set: only the gate read it,
// and its 1-row estimate drove the #11234 loop.
func TestStaleGate11234DropsThePerScopeSet(t *testing.T) {
	t.Parallel()
	for name, query := range map[string]string{
		"batch":  ClaimReducerWorkBatchQuery,
		"funnel": reducerClaimBatchFunnelQuery,
	} {
		if strings.Contains(query, "claim_active_generations") {
			t.Fatalf("%s claim text still names claim_active_generations", name)
		}
	}
}
