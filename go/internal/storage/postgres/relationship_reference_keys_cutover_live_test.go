// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"reflect"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/relationships"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
)

func TestRelationshipReferenceCandidateKeysCutoverParityAndExplainLive(t *testing.T) {
	ctx, db := open12019DisposableDB(t)
	seed12019Corpus(t, ctx, db)
	populate12019CandidateKeys(t, ctx, db)
	store := SQLDB{DB: db}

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
		t.Fatalf("post-population invariants: preV3=%d orphans=%d probeMissing=%d, want 0/0/0", preV3Count, orphanCount, probeMissing)
	}

	// 1. Symmetric EXCEPT ALL 0/0: (Query A UNION Keyed Query B(tokens)) vs Legacy(anchors + markers).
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

	// 2. Go-level identical []facts.Envelope and []EvidenceFact: keyed v3 vs legacy SQL oracle (pageSize=2).
	postEnvelopes, postStats, err := backfill.LoadAnchorScopedRelationshipFactsBudgetPaged(
		ctx, store, anchorCatalog, fullCatalog, backfill.RelationshipFactLoadBudget{}, 2,
	)
	if err != nil {
		t.Fatalf("keyed LoadAnchorScopedRelationshipFactsBudgetPaged: %v", err)
	}
	rows, err := db.QueryContext(ctx, backfill.ListOnboardedRepoScopedRelationshipFactRecordsQuery, array.StringArray(legacyLike))
	if err != nil {
		t.Fatalf("legacy oracle query: %v", err)
	}
	var legacyPhase1 []facts.Envelope
	var legacyStats backfill.RelationshipFactLoadStats
	for rows.Next() {
		env, size, scanErr := backfill.ScanFactEnvelopeWithPayloadSize(rows)
		if scanErr != nil {
			_ = rows.Close()
			t.Fatalf("scan legacy oracle row: %v", scanErr)
		}
		legacyStats.Rows++
		legacyStats.Bytes += int64(size)
		legacyPhase1 = append(legacyPhase1, env)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		t.Fatalf("iterate legacy oracle rows: %v", err)
	}
	_ = rows.Close()
	preEnvelopes := legacyPhase1
	if configRefs := relationships.ResolveArgoCDGeneratorConfigRepos(preEnvelopes, fullCatalog); len(configRefs) > 0 {
		repoIDs := make([]string, 0, len(configRefs))
		for _, ref := range configRefs {
			repoIDs = append(repoIDs, ref.ConfigRepoID)
		}
		cfgFacts, cfgErr := backfill.LoadArgoCDGeneratorConfigFacts(ctx, store, repoIDs)
		if cfgErr != nil {
			t.Fatalf("load argocd config facts for legacy oracle: %v", cfgErr)
		}
		preEnvelopes = backfill.MergeRelationshipFacts(preEnvelopes, cfgFacts)
	}
	if len(postEnvelopes) < 10 {
		t.Fatalf("postEnvelopes len = %d, want >= 10", len(postEnvelopes))
	}
	for _, env := range postEnvelopes {
		if env.IsTombstone {
			t.Fatalf("tombstone leaked into keyed envelopes: %s", env.FactID)
		}
	}
	if !reflect.DeepEqual(preEnvelopes, postEnvelopes) || legacyStats != postStats {
		t.Fatalf("legacy vs keyed parity mismatch: env legacy=%d keyed=%d stats legacy=%+v keyed=%+v", len(preEnvelopes), len(postEnvelopes), legacyStats, postStats)
	}
	preEvidence := relationships.DedupeEvidenceFacts(relationships.DiscoverEvidence(preEnvelopes, fullCatalog))
	postEvidence := relationships.DedupeEvidenceFacts(relationships.DiscoverEvidence(postEnvelopes, fullCatalog))
	if len(postEvidence) == 0 || !reflect.DeepEqual(preEvidence, postEvidence) {
		t.Fatalf("evidence mismatch: legacy=%d keyed=%d", len(preEvidence), len(postEvidence))
	}

	// 3. EXPLAIN (ANALYZE, BUFFERS) under BOTH auto AND force_generic_plan (first + cursor pages).
	if _, err := db.ExecContext(ctx, `VACUUM ANALYZE`); err != nil {
		t.Fatalf("vacuum analyze before explains: %v", err)
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("open explain conn: %v", err)
	}
	defer func() { _ = conn.Close() }()
	cursorAtSQL := "'2026-12-01T00:00:00Z'::timestamptz, 'a'::text"
	for _, mode := range []string{"auto", "force_generic_plan"} {
		qaFirst := explain12019Plan(t, ctx, conn, "qa_first", backfill.ListKeyedUnconditionalMarkerRelationshipFactRecordsFirstPageQuery, mode, "int", "2")
		qaCursor := explain12019Plan(t, ctx, conn, "qa_cursor", backfill.ListKeyedUnconditionalMarkerRelationshipFactRecordsCursorPageQuery, mode, "timestamptz, text, int", cursorAtSQL+", 2")
		qbFirst := explain12019Plan(t, ctx, conn, "qb_first", backfill.ListKeyedCatalogAnchorRelationshipFactRecordsFirstPageQuery, mode, "text[], int", "ARRAY['payments-cutover-svc']::text[], 2")
		qbCursor := explain12019Plan(t, ctx, conn, "qb_cursor", backfill.ListKeyedCatalogAnchorRelationshipFactRecordsCursorPageQuery, mode, "text[], timestamptz, text, int", "ARRAY['payments-cutover-svc']::text[], "+cursorAtSQL+", 2")
		t.Logf("=== EXPLAIN (%s) ===\nQueryA First:\n%s\nQueryA Cursor:\n%s\nQueryB First:\n%s\nQueryB Cursor:\n%s",
			mode, qaFirst, qaCursor, qbFirst, qbCursor)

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
	}

	// 4. Scaled 25,000-row before/after live PG18 EXPLAIN (ANALYZE, BUFFERS).
	t.Run("scaled_before_after_legacy_vs_keyed", run12019ScaledBeforeAfterProof)
	// 5. Oversized 4KB GIN token guard on live PG18.
	t.Run("v3_oversized_token_live", run12533V3OversizedTokenLiveProof)
}

func run12019ScaledBeforeAfterProof(t *testing.T) {
	t.Helper()
	ctx, db := open12019DisposableDB(t)
	seed12019ScaledCorpus(t, ctx, db)
	populate12019CandidateKeys(t, ctx, db)
	store := SQLDB{DB: db}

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

	postEnv, _, err := backfill.LoadAnchorScopedRelationshipFactsBudgetPaged(ctx, store, anchorCatalog, anchorCatalog, backfill.RelationshipFactLoadBudget{}, 500)
	if err != nil {
		t.Fatalf("scaled keyed load: %v", err)
	}
	if len(postEnv) != 85 {
		t.Fatalf("scaled keyed load len = %d, want 85", len(postEnv))
	}

	t.Logf("=== SCALED 25,085-ROW BEFORE/AFTER (50 repos, 75 um_* + 10 anchor rows) ===\n"+
		"EXPLAIN Before (legacy LIKE ANY w/ markers): %.3f ms | buffers hit=%d read=%d total=%d\n"+
		"EXPLAIN After  (Query A keyed um_*):         %.3f ms | buffers hit=%d read=%d\n"+
		"EXPLAIN After  (Query B keyed tokens):       %.3f ms | buffers hit=%d read=%d\n"+
		"EXPLAIN After  (Query A + Query B total):    %.3f ms | buffers total=%d\n"+
		"EXPLAIN Speedup: %.2fx | Buffer reduction: %.2fx",
		bSum.ExecMS, bSum.SharedHit, bSum.SharedRead, beforeBuf,
		qaSum.ExecMS, qaSum.SharedHit, qaSum.SharedRead,
		qbSum.ExecMS, qbSum.SharedHit, qbSum.SharedRead,
		afterExecMS, afterBuf,
		bSum.ExecMS/afterExecMS, float64(beforeBuf)/float64(afterBuf))

	assert12019ScaledBudgets(t, bSum.ExecMS, afterExecMS, beforeBuf, afterBuf)
}
