// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/relationships"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
)

func TestRelationshipReferenceCandidateKeysCutoverParityAndExplainLive(t *testing.T) {
	ctx, db := open12019DisposableDB(t)
	seed12019Corpus(t, ctx, db)
	store := SQLDB{DB: db}

	// 1. Verify fail-closed readiness while v0 > 0 or orphans > 0 remain.
	ready, err := RelationshipReferenceCandidateKeysReady(ctx, store)
	if err != nil || ready {
		t.Fatalf("initial ready = (%v, %v), want (false, nil)", ready, err)
	}

	var state RelationshipReferenceCandidateKeyBackfillState
	rep1, err := RunRelationshipReferenceCandidateKeyBackfillPass(ctx, store, &state, 1, 2, time.Minute)
	if err != nil {
		t.Fatalf("partial pass 1: %v", err)
	}
	if rep1.Ready || rep1.MarkedReady || state.Pass1Done {
		t.Fatalf("partial pass 1 must stay fail-closed with v0 remaining: report=%+v state=%+v", rep1, state)
	}
	if ready, err := RelationshipReferenceCandidateKeysReady(ctx, store); err != nil || ready {
		t.Fatalf("ready after partial pass 1 = (%v, %v), want (false, nil)", ready, err)
	}

	// Verify Pass 1 EXPLAIN uses relationship_reference_candidate_keys_pre_v3_idx while pre-v3 rows exist.
	if _, err := db.ExecContext(ctx, `VACUUM ANALYZE`); err != nil {
		t.Fatalf("vacuum analyze before pass1 explain: %v", err)
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("open explain conn: %v", err)
	}
	defer func() { _ = conn.Close() }()
	for _, mode := range []string{"auto", "force_generic_plan"} {
		p1Plan := explain12019Plan(t, ctx, conn, "p1_pre_v3", RelationshipReferenceKeyBackfillPass1SelectV0SQL, mode, "text, int", "'', 500")
		t.Logf("Pass1 (%s):\n%s", mode, p1Plan)
		if !strings.Contains(p1Plan, "relationship_reference_candidate_keys_pre_v3_idx") {
			t.Fatalf("Pass1 (%s) did not use relationship_reference_candidate_keys_pre_v3_idx:\n%s", mode, p1Plan)
		}
	}

	// Drain remaining passes with bounded batches until ready marker stamps.
	for step := 0; step < 200; step++ {
		rep, passErr := RunRelationshipReferenceCandidateKeyBackfillPass(ctx, store, &state, 2, 100, time.Minute)
		if passErr != nil {
			t.Fatalf("backfill step %d: %v", step, passErr)
		}
		if rep.OrphansFound > 0 && !rep.Ready {
			if r, _ := RelationshipReferenceCandidateKeysReady(ctx, store); r {
				t.Fatalf("ready marker stamped prematurely before orphan re-verification")
			}
		}
		if rep.Ready {
			if !rep.MarkedReady || rep.OrphansRemaining != 0 {
				t.Fatalf("final pass report = %+v, want MarkedReady=true OrphansRemaining=0", rep)
			}
			break
		}
	}

	ready, err = RelationshipReferenceCandidateKeysReady(ctx, store)
	if err != nil || !ready {
		t.Fatalf("post-backfill ready = (%v, %v), want (true, nil)", ready, err)
	}
	var preV3Count, orphanCount, probeMissing int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM relationship_reference_candidate_keys WHERE keys_version < 3`).Scan(&preV3Count); err != nil {
		t.Fatalf("count pre-v3: %v", err)
	}
	if err := db.QueryRowContext(ctx, `
SELECT count(*) FROM relationship_reference_candidate_keys k
WHERE NOT EXISTS (
    SELECT 1 FROM fact_records f
    WHERE f.fact_id = k.fact_id AND f.scope_id = k.scope_id AND f.generation_id = k.generation_id
      AND f.is_tombstone = FALSE AND f.fact_kind IN ('content', 'file', 'gcp_cloud_relationship')
)`).Scan(&orphanCount); err != nil {
		t.Fatalf("count orphans: %v", err)
	}
	if err := db.QueryRowContext(ctx, backfill.DeferredRelationshipKeyFallbackProbeSQL, "git-repository-scope:repo-001", "gen-r-1-v2").Scan(&probeMissing); err != nil {
		t.Fatalf("fallback probe: %v", err)
	}
	if preV3Count != 0 || orphanCount != 0 || probeMissing != 0 {
		t.Fatalf("post-backfill invariants: preV3=%d orphans=%d probeMissing=%d, want 0/0/0", preV3Count, orphanCount, probeMissing)
	}

	// 2. Symmetric EXCEPT ALL 0/0: (Query A UNION Keyed Query B(tokens)) vs Legacy(anchors + markers).
	anchorCatalog := []relationships.CatalogEntry{
		{RepoID: "repo-payments", Aliases: []string{"repo-payments", "payments-cutover-svc"}, RemoteURL: "https://github.com/acme/payments-cutover-svc"},
	}
	fullCatalog := []relationships.CatalogEntry{
		anchorCatalog[0],
		{RepoID: "repo-001", Aliases: []string{"repo-001"}},
		{RepoID: "repo-002", Aliases: []string{"repo-002"}},
		{RepoID: "repo-004", Aliases: []string{"repo-004"}},
	}
	catalogAnchors := relationships.CatalogPayloadAnchors(anchorCatalog)
	var catalogLike []string
	for _, a := range catalogAnchors {
		catalogLike = append(catalogLike, "%"+strings.ReplaceAll(strings.ReplaceAll(strings.ToLower(a), "_", `\_`), "%", `\%`)+"%")
	}
	legacyLike := append(append([]string(nil), catalogLike...), "%kind: application%", `%"artifact_type": "argocd"%`, `%"argocd_applications": [{%`, `%"argocd_applicationsets": [{%`, `%"flux_git_repositories": [{%`)

	keyedUnionSQL := "SELECT fact_id, scope_id, generation_id, fact_kind FROM (" +
		backfill.ListKeyedUnconditionalMarkerRelationshipFactRecordsQuery +
		") AS qa UNION SELECT fact_id, scope_id, generation_id, fact_kind FROM (" +
		backfill.ListKeyedCatalogAnchorRelationshipFactRecordsQuery + ") AS qb"
	legacySQL := strings.ReplaceAll(
		"SELECT fact_id, scope_id, generation_id, fact_kind FROM ("+
			backfill.ListOnboardedRepoScopedRelationshipFactRecordsQuery+") AS ql",
		"$1", "$2",
	)
	var leftOnly, rightOnly int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM (("+keyedUnionSQL+") EXCEPT ALL ("+legacySQL+")) AS d",
		array.StringArray(catalogAnchors), array.StringArray(legacyLike)).Scan(&leftOnly); err != nil {
		t.Fatalf("EXCEPT ALL keyed-legacy: %v", err)
	}
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM (("+legacySQL+") EXCEPT ALL ("+keyedUnionSQL+")) AS d",
		array.StringArray(catalogAnchors), array.StringArray(legacyLike)).Scan(&rightOnly); err != nil {
		t.Fatalf("EXCEPT ALL legacy-keyed: %v", err)
	}
	if leftOnly != 0 || rightOnly != 0 {
		t.Fatalf("EXCEPT ALL mismatch: keyed_only=%d legacy_only=%d, want 0/0", leftOnly, rightOnly)
	}

	// 3. Go-level identical []facts.Envelope and []EvidenceFact pre-marker vs post-marker (pageSize=2).
	postEnvelopes, postStats, err := backfill.LoadAnchorScopedRelationshipFactsBudgetPaged(
		ctx, store, anchorCatalog, fullCatalog, backfill.RelationshipFactLoadBudget{}, 2,
	)
	if err != nil {
		t.Fatalf("post-marker LoadAnchorScopedRelationshipFactsBudgetPaged: %v", err)
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM relationship_reference_candidate_keys_backfill_markers`); err != nil {
		t.Fatalf("remove marker for pre-marker comparison: %v", err)
	}
	preEnvelopes, preStats, err := backfill.LoadAnchorScopedRelationshipFactsBudgetPaged(
		ctx, store, anchorCatalog, fullCatalog, backfill.RelationshipFactLoadBudget{}, 2,
	)
	if err != nil {
		t.Fatalf("pre-marker LoadAnchorScopedRelationshipFactsBudget: %v", err)
	}
	if err := MarkRelationshipReferenceCandidateKeysReady(ctx, store); err != nil {
		t.Fatalf("re-stamp ready marker: %v", err)
	}
	if len(postEnvelopes) < 10 {
		t.Fatalf("postEnvelopes len = %d, want >= 10", len(postEnvelopes))
	}
	for _, env := range postEnvelopes {
		if env.IsTombstone {
			t.Fatalf("tombstone leaked into post-marker envelopes: %s", env.FactID)
		}
	}
	if !reflect.DeepEqual(preEnvelopes, postEnvelopes) || preStats != postStats {
		t.Fatalf("pre vs post parity mismatch: env pre=%d post=%d stats pre=%+v post=%+v", len(preEnvelopes), len(postEnvelopes), preStats, postStats)
	}
	preEvidence := relationships.DedupeEvidenceFacts(relationships.DiscoverEvidence(preEnvelopes, fullCatalog))
	postEvidence := relationships.DedupeEvidenceFacts(relationships.DiscoverEvidence(postEnvelopes, fullCatalog))
	if len(postEvidence) == 0 || !reflect.DeepEqual(preEvidence, postEvidence) {
		t.Fatalf("evidence mismatch: pre=%d post=%d", len(preEvidence), len(postEvidence))
	}

	// 4. EXPLAIN (ANALYZE, BUFFERS) under BOTH auto AND force_generic_plan (first + cursor pages).
	if _, err := db.ExecContext(ctx, `VACUUM ANALYZE`); err != nil {
		t.Fatalf("vacuum analyze before explains: %v", err)
	}
	cursorAtSQL := "'2026-12-01T00:00:00Z'::timestamptz, 'a'::text"
	for _, mode := range []string{"auto", "force_generic_plan"} {
		qaFirst := explain12019Plan(t, ctx, conn, "qa_first", backfill.ListKeyedUnconditionalMarkerRelationshipFactRecordsFirstPageQuery, mode, "int", "2")
		qaCursor := explain12019Plan(t, ctx, conn, "qa_cursor", backfill.ListKeyedUnconditionalMarkerRelationshipFactRecordsCursorPageQuery, mode, "timestamptz, text, int", cursorAtSQL+", 2")
		qbFirst := explain12019Plan(t, ctx, conn, "qb_first", backfill.ListKeyedCatalogAnchorRelationshipFactRecordsFirstPageQuery, mode, "text[], int", "ARRAY['payments-cutover-svc']::text[], 2")
		qbCursor := explain12019Plan(t, ctx, conn, "qb_cursor", backfill.ListKeyedCatalogAnchorRelationshipFactRecordsCursorPageQuery, mode, "text[], timestamptz, text, int", "ARRAY['payments-cutover-svc']::text[], "+cursorAtSQL+", 2")
		p2First := explain12019Plan(t, ctx, conn, "p2_first", RelationshipReferenceKeyBackfillPass2FirstPageSQL, mode, "text, text, int", "'git-repository-scope:repo-001', 'gen-r-1-v2', 500")
		p2Cursor := explain12019Plan(t, ctx, conn, "p2_cursor", RelationshipReferenceKeyBackfillPass2CursorPageSQL, mode, "text, text, timestamptz, text, int", "'git-repository-scope:repo-001', 'gen-r-1-v2', "+cursorAtSQL+", 500")
		p3First := explain12019Plan(t, ctx, conn, "p3_first", RelationshipReferenceKeyBackfillPass3FirstPageSQL, mode, "int", "500")
		p3Cursor := explain12019Plan(t, ctx, conn, "p3_cursor", RelationshipReferenceKeyBackfillPass3CursorPageSQL, mode, "text, text, text, int", "'', '', '', 500")
		t.Logf("=== EXPLAIN (%s) ===\nQueryA First:\n%s\nQueryA Cursor:\n%s\nQueryB First:\n%s\nQueryB Cursor:\n%s\nPass2 First:\n%s\nPass2 Cursor:\n%s\nPass3 First:\n%s\nPass3 Cursor:\n%s",
			mode, qaFirst, qaCursor, qbFirst, qbCursor, p2First, p2Cursor, p3First, p3Cursor)

		for _, qa := range []string{qaFirst, qaCursor} {
			if !strings.Contains(qa, "Index Only Scan using relationship_reference_candidate_keys_unconditional_markers_idx") {
				t.Fatalf("QueryA (%s) missing Index Only Scan on _unconditional_markers_idx:\n%s", mode, qa)
			}
			if !leafPKProbePattern.MatchString(qa) || planSeqScansOwnedLeafOrRowReturningSibling(qa, "fact_records_code") {
				t.Fatalf("QueryA (%s) must probe a leaf fact_records_<family>_pkey with no working-leaf Seq Scan:\n%s", mode, qa)
			}
		}
		for _, qb := range []string{qbFirst, qbCursor} {
			if !strings.Contains(qb, "relationship_reference_candidate_keys_tokens_gin_idx") {
				t.Fatalf("Keyed QueryB (%s) missing relationship_reference_candidate_keys_tokens_gin_idx:\n%s", mode, qb)
			}
			if !leafPKProbePattern.MatchString(qb) || planSeqScansOwnedLeafOrRowReturningSibling(qb, "fact_records_code") || strings.Contains(qb, "fact_records_anchor_payload_trgm_idx") {
				t.Fatalf("Keyed QueryB (%s) must probe a leaf pkey with no working-leaf Seq Scan or trigram scan:\n%s", mode, qb)
			}
		}
		for _, p2 := range []string{p2First, p2Cursor} {
			if !keysetChildPattern.MatchString(p2) || planSeqScansOwnedLeafOrRowReturningSibling(p2, "fact_records_code") {
				t.Fatalf("Pass2 (%s) must use a fact_records_scope_generation_keyset_idx child with no working-leaf Seq Scan:\n%s", mode, p2)
			}
		}
		for _, p3 := range []string{p3First, p3Cursor} {
			if !strings.Contains(p3, "Index Only Scan using relationship_reference_candidate_keys_partition_idx") {
				t.Fatalf("Pass3 (%s) missing Index Only Scan on _partition_idx:\n%s", mode, p3)
			}
			if !leafPKProbePattern.MatchString(p3) || planSeqScansOwnedLeafOrRowReturningSibling(p3, "fact_records_code") {
				t.Fatalf("Pass3 (%s) must probe a leaf pkey with no working-leaf Seq Scan:\n%s", mode, p3)
			}
		}
	}

	// 5. Scaled 25,000-row before/after live PG18 EXPLAIN (ANALYZE, BUFFERS) + wall-clock timing.
	t.Run("scaled_before_after_pre_vs_post_marker", run12019ScaledBeforeAfterProof)
	// 6. Stale keys_version=1 and v2 rows block Pass 4, upgrade to v3 in Pass 1, and appear in Query A.
	t.Run("stale_v1_rederivation_blocks_pass4_and_upgrades_to_v2", run12019StaleV1RederivationProof)
	// 7. Post-ready stale keys_version=1 residue revokes marker, fails closed while draining, and re-stamps v3.
	t.Run("post_ready_pre_v2_revokes_marker_and_rederives", run12019PostReadyRevocationProof)
	// 8. Oversized 4KB GIN token guard, conditional v2/v3 revocation, and realistic write/backfill cost.
	t.Run("v3_oversized_token_revoke_and_write_cost", run12533V3OversizedRevokeAndWriteCostProof)
}

func run12019ScaledBeforeAfterProof(t *testing.T) {
	t.Helper()
	ctx, db := open12019DisposableDB(t)
	seed12019ScaledCorpus(t, ctx, db)
	store := SQLDB{DB: db}

	// Run the production four-pass backfill to backfill the 75 um_* + 10 anchor rows and stamp ready.
	var state RelationshipReferenceCandidateKeyBackfillState
	for step := 0; step < 50; step++ {
		rep, err := RunRelationshipReferenceCandidateKeyBackfillPass(ctx, store, &state, 25, 500, time.Minute)
		if err != nil {
			t.Fatalf("scaled backfill step %d: %v", step, err)
		}
		if rep.Ready {
			break
		}
	}
	if ready, err := RelationshipReferenceCandidateKeysReady(ctx, store); err != nil || !ready {
		t.Fatalf("scaled ready = (%v, %v), want (true, nil)", ready, err)
	}
	if _, err := db.ExecContext(ctx, `VACUUM ANALYZE fact_records, relationship_reference_candidate_keys, ingestion_scopes, scope_generations`); err != nil {
		t.Fatalf("vacuum analyze scaled corpus: %v", err)
	}

	anchorCatalog := []relationships.CatalogEntry{
		{RepoID: "repo-scaled-payments", Aliases: []string{"repo-scaled-payments", "scaled-payments-svc"}, RemoteURL: "https://github.com/acme/scaled-payments-svc"},
	}
	catalogAnchors := relationships.CatalogPayloadAnchors(anchorCatalog)
	var catalogLike []string
	for _, a := range catalogAnchors {
		catalogLike = append(catalogLike, "%"+strings.ReplaceAll(strings.ReplaceAll(strings.ToLower(a), "_", `\_`), "%", `\%`)+"%")
	}
	legacyLike := append(append([]string(nil), catalogLike...), "%kind: application%", `%"artifact_type": "argocd"%`, `%"argocd_applications": [{%`, `%"argocd_applicationsets": [{%`, `%"flux_git_repositories": [{%`)

	// Symmetric EXCEPT ALL 0/0 on the 25,085-row scaled corpus.
	keyedUnionSQL := "SELECT fact_id, scope_id, generation_id, fact_kind FROM (" +
		backfill.ListKeyedUnconditionalMarkerRelationshipFactRecordsQuery +
		") AS qa UNION SELECT fact_id, scope_id, generation_id, fact_kind FROM (" +
		backfill.ListKeyedCatalogAnchorRelationshipFactRecordsQuery + ") AS qb"
	legacySQL := strings.ReplaceAll(
		"SELECT fact_id, scope_id, generation_id, fact_kind FROM ("+
			backfill.ListOnboardedRepoScopedRelationshipFactRecordsQuery+") AS ql",
		"$1", "$2",
	)
	var leftOnly, rightOnly int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM (("+keyedUnionSQL+") EXCEPT ALL ("+legacySQL+")) AS d",
		array.StringArray(catalogAnchors), array.StringArray(legacyLike)).Scan(&leftOnly); err != nil {
		t.Fatalf("scaled EXCEPT ALL keyed-legacy: %v", err)
	}
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM (("+legacySQL+") EXCEPT ALL ("+keyedUnionSQL+")) AS d",
		array.StringArray(catalogAnchors), array.StringArray(legacyLike)).Scan(&rightOnly); err != nil {
		t.Fatalf("scaled EXCEPT ALL legacy-keyed: %v", err)
	}
	if leftOnly != 0 || rightOnly != 0 {
		t.Fatalf("scaled EXCEPT ALL mismatch: keyed_only=%d legacy_only=%d, want 0/0", leftOnly, rightOnly)
	}

	// Capture EXPLAIN (ANALYZE, BUFFERS) for Before (legacy) vs After (Query A + Keyed Query B).
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("open scaled explain conn: %v", err)
	}
	defer func() { _ = conn.Close() }()

	// Warm once so shared_buffers state is comparable across Before and After.
	legacyArraySQL := "ARRAY['%scaled-payments-svc%','%kind: application%','%\"artifact_type\": \"argocd\"%','%\"argocd_applications\": [{%','%\"argocd_applicationsets\": [{%','%\"flux_git_repositories\": [{%']::text[], 500"
	anchorTokenArraySQL := "ARRAY['scaled-payments-svc']::text[], 500"
	_ = explain12019Plan(t, ctx, conn, "scaled_warm_legacy", backfill.ListOnboardedRepoScopedRelationshipFactRecordsFirstPageQuery, "auto", "text[], int", legacyArraySQL)
	_ = explain12019Plan(t, ctx, conn, "scaled_warm_qa", backfill.ListKeyedUnconditionalMarkerRelationshipFactRecordsFirstPageQuery, "auto", "int", "500")
	_ = explain12019Plan(t, ctx, conn, "scaled_warm_qb", backfill.ListKeyedCatalogAnchorRelationshipFactRecordsFirstPageQuery, "auto", "text[], int", anchorTokenArraySQL)

	beforePlan := explain12019Plan(t, ctx, conn, "scaled_before_legacy", backfill.ListOnboardedRepoScopedRelationshipFactRecordsFirstPageQuery, "auto", "text[], int", legacyArraySQL)
	afterQAPlan := explain12019Plan(t, ctx, conn, "scaled_after_qa", backfill.ListKeyedUnconditionalMarkerRelationshipFactRecordsFirstPageQuery, "auto", "int", "500")
	afterQBPlan := explain12019Plan(t, ctx, conn, "scaled_after_qb", backfill.ListKeyedCatalogAnchorRelationshipFactRecordsFirstPageQuery, "auto", "text[], int", anchorTokenArraySQL)

	if !strings.Contains(afterQAPlan, "Index Only Scan using relationship_reference_candidate_keys_unconditional_markers_idx") ||
		!leafPKProbePattern.MatchString(afterQAPlan) || planSeqScansOwnedLeafOrRowReturningSibling(afterQAPlan, "fact_records_code") {
		t.Fatalf("scaled Query A plan regression:\n%s", afterQAPlan)
	}
	if !strings.Contains(afterQBPlan, "relationship_reference_candidate_keys_tokens_gin_idx") ||
		!leafPKProbePattern.MatchString(afterQBPlan) || planSeqScansOwnedLeafOrRowReturningSibling(afterQBPlan, "fact_records_code") {
		t.Fatalf("scaled Query B plan regression:\n%s", afterQBPlan)
	}

	bSum := parseExplain12019Summary(beforePlan)
	qaSum := parseExplain12019Summary(afterQAPlan)
	qbSum := parseExplain12019Summary(afterQBPlan)
	afterExecMS := qaSum.ExecMS + qbSum.ExecMS
	beforeBuf := bSum.SharedHit + bSum.SharedRead
	afterBuf := qaSum.SharedHit + qaSum.SharedRead + qbSum.SharedHit + qbSum.SharedRead

	// Alternating A/B Go wall-clock timing of LoadAnchorScopedRelationshipFactsBudgetPaged (pre-marker vs post-marker).
	var preDurs, postDurs []time.Duration
	var preIDs, postIDs []string
	for round := 0; round < 3; round++ {
		if _, err := db.ExecContext(ctx, `DELETE FROM relationship_reference_candidate_keys_backfill_markers`); err != nil {
			t.Fatalf("clear marker round %d: %v", round, err)
		}
		t0 := time.Now()
		preEnv, _, err := backfill.LoadAnchorScopedRelationshipFactsBudgetPaged(ctx, store, anchorCatalog, anchorCatalog, backfill.RelationshipFactLoadBudget{}, 500)
		preDurs = append(preDurs, time.Since(t0))
		if err != nil {
			t.Fatalf("scaled pre-marker load round %d: %v", round, err)
		}
		if round == 0 {
			for _, e := range preEnv {
				preIDs = append(preIDs, e.FactID)
			}
		}

		if err := MarkRelationshipReferenceCandidateKeysReady(ctx, store); err != nil {
			t.Fatalf("stamp marker round %d: %v", round, err)
		}
		t1 := time.Now()
		postEnv, _, err := backfill.LoadAnchorScopedRelationshipFactsBudgetPaged(ctx, store, anchorCatalog, anchorCatalog, backfill.RelationshipFactLoadBudget{}, 500)
		postDurs = append(postDurs, time.Since(t1))
		if err != nil {
			t.Fatalf("scaled post-marker load round %d: %v", round, err)
		}
		if round == 0 {
			for _, e := range postEnv {
				postIDs = append(postIDs, e.FactID)
			}
		}
	}
	if len(postIDs) != 85 || !reflect.DeepEqual(preIDs, postIDs) {
		t.Fatalf("scaled FactID parity mismatch: pre=%d post=%d (want 85 equal)", len(preIDs), len(postIDs))
	}

	var preTotal, postTotal time.Duration
	for i := range preDurs {
		preTotal += preDurs[i]
		postTotal += postDurs[i]
	}
	preMeanMS := float64(preTotal.Microseconds()) / float64(len(preDurs)) / 1000.0
	postMeanMS := float64(postTotal.Microseconds()) / float64(len(postDurs)) / 1000.0
	explainSpeedup := bSum.ExecMS / afterExecMS
	goSpeedup := preMeanMS / postMeanMS
	bufRatio := float64(beforeBuf) / float64(afterBuf)

	t.Logf("=== SCALED 25,085-ROW BEFORE/AFTER (50 repos, 75 um_* + 10 anchor rows) ===\n"+
		"EXPLAIN Before (legacy LIKE ANY w/ markers): %.3f ms | buffers hit=%d read=%d total=%d\n"+
		"EXPLAIN After  (Query A keyed um_*):         %.3f ms | buffers hit=%d read=%d\n"+
		"EXPLAIN After  (Query B keyed tokens):       %.3f ms | buffers hit=%d read=%d\n"+
		"EXPLAIN After  (Query A + Query B total):    %.3f ms | buffers total=%d\n"+
		"EXPLAIN Speedup: %.2fx | Buffer reduction: %.2fx\n"+
		"Go LoadAnchorScopedRelationshipFactsBudgetPaged mean (3 A/B rounds): before=%.3f ms after=%.3f ms (%.2fx)\n"+
		"--- Before Plan ---\n%s\n--- After Query A Plan ---\n%s\n--- After Query B Plan ---\n%s",
		bSum.ExecMS, bSum.SharedHit, bSum.SharedRead, beforeBuf,
		qaSum.ExecMS, qaSum.SharedHit, qaSum.SharedRead,
		qbSum.ExecMS, qbSum.SharedHit, qbSum.SharedRead,
		afterExecMS, afterBuf,
		explainSpeedup, bufRatio,
		preMeanMS, postMeanMS, goSpeedup,
		beforePlan, afterQAPlan, afterQBPlan)

	assert12019ScaledBudgets(t, bSum.ExecMS, afterExecMS, beforeBuf, afterBuf, preMeanMS, postMeanMS)
}

func TestRelationshipReferenceCandidateKeysBackfillConcurrentRetentionLive(t *testing.T) {
	ctx, db := open12019DisposableDB(t)
	at := time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)

	for i := 1; i <= 20; i++ {
		scopeID, genID := fmt.Sprintf("git-repository-scope:ret-%02d", i), fmt.Sprintf("gen-ret-%02d", i)
		for _, stmt := range []struct {
			sql  string
			args []any
		}{
			{`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id) VALUES ($1, 'repository', 'git', $1, 'git', 'p0', $2, $2, 'active', $3)`, []any{scopeID, at, genID}},
			{`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status) VALUES ($1, $2, 'snapshot', $3, $3, 'active')`, []any{genID, scopeID, at}},
		} {
			if _, err := db.ExecContext(ctx, stmt.sql, stmt.args...); err != nil {
				t.Fatalf("seed ret %d: %v", i, err)
			}
		}
		for k := 1; k <= 10; k++ {
			factID := fmt.Sprintf("f-ret-%02d-%02d", i, k)
			if _, err := db.ExecContext(ctx, `INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family) VALUES ($1, $2, $3, 'content', $1, 'git', $1, $4, $4, FALSE, '{"repo_id":"ret","artifact_type":"argocd","content":"kind: Application"}', fact_domain_family('content'))`,
				factID, scopeID, genID, at.Add(time.Duration(k)*time.Millisecond)); err != nil {
				t.Fatalf("seed fact %s: %v", factID, err)
			}
			if k <= 5 {
				if _, err := db.ExecContext(ctx, `INSERT INTO relationship_reference_candidate_keys (fact_id, scope_id, generation_id, source_repo_id, reference_key, keys_version) VALUES ($1, $2, $3, 'ret', '|x|', 0)`, factID, scopeID, genID); err != nil {
					t.Fatalf("seed v0 %s: %v", factID, err)
				}
			}
		}
	}

	store := SQLDB{DB: db}
	var wg sync.WaitGroup
	errCh := make(chan error, 2)

	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 1; i <= 20; i += 2 {
			scopeID, genID := fmt.Sprintf("git-repository-scope:ret-%02d", i), fmt.Sprintf("gen-ret-%02d", i)
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				errCh <- fmt.Errorf("begin retention %s: %w", scopeID, err)
				return
			}
			for _, delSQL := range []string{
				`DELETE FROM relationship_reference_candidate_keys WHERE scope_id = $1 AND generation_id = $2`,
				`DELETE FROM fact_records WHERE scope_id = $1 AND generation_id = $2`,
			} {
				if _, err := tx.ExecContext(ctx, delSQL, scopeID, genID); err != nil {
					_ = tx.Rollback()
					errCh <- fmt.Errorf("retention delete %s: %w", scopeID, err)
					return
				}
			}
			if err := tx.Commit(); err != nil {
				errCh <- fmt.Errorf("commit retention %s: %w", scopeID, err)
				return
			}
			time.Sleep(2 * time.Millisecond)
		}
	}()
	go func() {
		defer wg.Done()
		var state RelationshipReferenceCandidateKeyBackfillState
		for i := 0; i < 100; i++ {
			rep, err := RunRelationshipReferenceCandidateKeyBackfillPass(ctx, store, &state, 2, 10, time.Minute)
			if err != nil {
				errCh <- fmt.Errorf("backfill pass %d: %w", i, err)
				return
			}
			if rep.Ready {
				return
			}
		}
	}()

	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent retention vs backfill error (deadlock/failure): %v", err)
	}

	var finalState RelationshipReferenceCandidateKeyBackfillState
	for i := 0; i < 50; i++ {
		rep, err := RunRelationshipReferenceCandidateKeyBackfillPass(ctx, store, &finalState, 10, 50, time.Minute)
		if err != nil {
			t.Fatalf("final convergence pass %d: %v", i, err)
		}
		if rep.Ready {
			break
		}
	}
	var orphans int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM relationship_reference_candidate_keys k WHERE NOT EXISTS (SELECT 1 FROM fact_records f WHERE f.fact_id = k.fact_id AND f.scope_id = k.scope_id AND f.generation_id = k.generation_id AND f.is_tombstone = FALSE)`).Scan(&orphans); err != nil {
		t.Fatalf("count resurrected orphans: %v", err)
	}
	if orphans != 0 {
		t.Fatalf("resurrected orphans = %d, want 0", orphans)
	}
}
