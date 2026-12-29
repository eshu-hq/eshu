// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestContainerImageIdentitySupportFactsIndexAnchoredParityAndCursorsLive(t *testing.T) {
	ctx, db := openIdentitySupportIndexAnchoredLiveDB(t, "id_sup_424_parity")
	seedIdentitySupportParityCorpus(t, ctx, db)

	const (
		d1 = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
		d2 = "sha256:2222222222222222222222222222222222222222222222222222222222222222"
	)

	cases := []struct {
		name string
		args identitySupportQueryArgs
	}{
		{name: "arm1_digests", args: identitySupportQueryArgs{digests: []string{d1}, afterFactID: strPtr(""), resultLimit: intPtr(500)}},
		{name: "arm2_image_refs", args: identitySupportQueryArgs{imageRefs: []string{"reg.example/app:1"}, afterFactID: strPtr(""), resultLimit: intPtr(500)}},
		{name: "arm3_repository_ids", args: identitySupportQueryArgs{repositoryIDs: []string{"repo:a"}, afterFactID: strPtr(""), resultLimit: intPtr(500)}},
		{name: "arm4_source_repository_ids", args: identitySupportQueryArgs{sourceRepositoryIDs: []string{"repo:shared"}, afterFactID: strPtr(""), resultLimit: intPtr(500)}},
		{name: "arm5_scope_ids", args: identitySupportQueryArgs{scopeIDs: []string{"repo:a", "repo:ab-legacy"}, afterFactID: strPtr(""), resultLimit: intPtr(500)}},
		{name: "all_five_arms_overlap_dedup", args: identitySupportQueryArgs{
			digests: []string{d1, d2}, imageRefs: []string{"reg.example/app:1"},
			repositoryIDs: []string{"repo:a", "repo:web"}, sourceRepositoryIDs: []string{"repo:shared", "repo:src-only"},
			scopeIDs:    []string{"repo:a", "repo:aa", "repo:ab-legacy", "repo:a\u00e9"},
			afterFactID: strPtr(""), resultLimit: intPtr(500),
		}},
		{name: "supply_chain_impact_shape_3_4_5", args: identitySupportQueryArgs{
			repositoryIDs: []string{"repo:a"}, sourceRepositoryIDs: []string{"repo:a"}, scopeIDs: []string{"repo:a"},
			afterFactID: strPtr(""), resultLimit: intPtr(500),
		}},
		{name: "all_empty_arrays", args: identitySupportQueryArgs{afterFactID: strPtr(""), resultLimit: intPtr(500)}},
		{name: "all_null_arrays", args: identitySupportQueryArgs{
			rawDigests: "NULL::text[]", rawImageRefs: "NULL::text[]", rawRepositoryIDs: "NULL::text[]",
			rawSourceRepositoryIDs: "NULL::text[]", rawScopeIDs: "NULL::text[]",
			afterFactID: strPtr(""), resultLimit: intPtr(500),
		}},
		{name: "arrays_with_null_elements", args: identitySupportQueryArgs{
			rawDigests:             fmt.Sprintf("ARRAY[NULL::text, '%s']::text[]", d1),
			rawSourceRepositoryIDs: "ARRAY[NULL::text, 'repo:shared']::text[]",
			afterFactID:            strPtr(""), resultLimit: intPtr(500),
		}},
		{name: "derived_scope_explicit_selector_excluded", args: identitySupportQueryArgs{
			scopeIDs:    []string{"image://derived/sha256:v3", "image://derived/sha256:legacy"},
			afterFactID: strPtr(""), resultLimit: intPtr(500),
		}},
		{name: "null_after_fact_id", args: identitySupportQueryArgs{digests: []string{d1}, afterFactID: nil, resultLimit: intPtr(500)}},
		{name: "null_result_limit", args: identitySupportQueryArgs{digests: []string{d1}, afterFactID: strPtr(""), resultLimit: nil}},
		{name: "zero_result_limit", args: identitySupportQueryArgs{digests: []string{d1}, afterFactID: strPtr(""), resultLimit: intPtr(0)}},
		{name: "negative_result_limit", args: identitySupportQueryArgs{digests: []string{d1}, afterFactID: strPtr(""), resultLimit: intPtr(-5)}},
		{name: "mixed_v3_legacy_limit_cutoff_2", args: identitySupportQueryArgs{digests: []string{d1}, afterFactID: strPtr(""), resultLimit: intPtr(2)}},
		{name: "mixed_v3_legacy_limit_cutoff_3", args: identitySupportQueryArgs{digests: []string{d1}, afterFactID: strPtr(""), resultLimit: intPtr(3)}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rows := assertSupportFactsParityWith262(t, ctx, db, tc.name, tc.args)
			for _, r := range rows {
				if strings.HasPrefix(r.scopeID, "image://derived/") {
					t.Fatalf("%s returned derived scope %q", tc.name, r.scopeID)
				}
			}
		})
	}

	// Verify multi-page keyset walks across all page sizes and non-canonical cursors.
	allArgs := identitySupportQueryArgs{
		digests: []string{d1, d2}, sourceRepositoryIDs: []string{"repo:shared"},
		scopeIDs:    []string{"repo:a", "repo:aa", "repo:ab-legacy", "repo:a\u00e9"},
		afterFactID: strPtr(""), resultLimit: intPtr(500),
	}
	fullRows := assertSupportFactsParityWith262(t, ctx, db, "full_baseline", allArgs)
	if len(fullRows) < 6 {
		t.Fatalf("expected >= 6 mixed v3+legacy rows for pagination walk, got %d", len(fullRows))
	}

	for _, pageSize := range []int{1, 2, 3, 500} {
		t.Run(fmt.Sprintf("keyset_walk_limit_%d", pageSize), func(t *testing.T) {
			cursor := ""
			var collected []identitySupportRow
			for {
				stepArgs := allArgs
				stepArgs.afterFactID = strPtr(cursor)
				stepArgs.resultLimit = intPtr(pageSize)
				page := assertSupportFactsParityWith262(t, ctx, db, fmt.Sprintf("walk_%d_after_%s", pageSize, cursor), stepArgs)
				collected = append(collected, page...)
				if len(page) < pageSize {
					break
				}
				cursor = page[len(page)-1].factID
			}
			if len(collected) != len(fullRows) {
				t.Fatalf("walk(limit=%d) collected %d rows, want %d", pageSize, len(collected), len(fullRows))
			}
			for i := range fullRows {
				if collected[i] != fullRows[i] {
					t.Fatalf("walk(limit=%d) row[%d] mismatch", pageSize, i)
				}
			}
		})
	}

	// Foreign and malformed cursors must match migration 262 bit-for-bit.
	for _, cursor := range []string{
		"", "fact:other", "z",
		"reducer_container_image_identity_support:zz:zz:zz",
		"reducer_container_image_identity_support:ff:ff:ff",
		"reducer_container_image_identity_support:61:62:aa",
		"reducer_container_image_identity_support:61:62:zz",
	} {
		t.Run("cursor_"+cursor, func(t *testing.T) {
			stepArgs := allArgs
			stepArgs.afterFactID = strPtr(cursor)
			stepArgs.resultLimit = intPtr(3)
			assertSupportFactsParityWith262(t, ctx, db, "cursor:"+cursor, stepArgs)
		})
	}

	// Superseded-only legacy fact: legacy_present=true but 0 active legacy matches.
	t.Run("superseded_only_legacy_present", func(t *testing.T) {
		if _, err := db.ExecContext(ctx, `DELETE FROM fact_records WHERE fact_id IN ('legacy:ab:1', 'legacy:derived:1')`); err != nil {
			t.Fatalf("delete active legacy facts: %v", err)
		}
		assertSupportFactsParityWith262(t, ctx, db, "superseded_only_legacy", allArgs)
	})
}

func TestContainerImageIdentitySupportFactsIndexAnchoredPlanAndBuffersLive(t *testing.T) {
	ctx, db := openIdentitySupportIndexAnchoredLiveDB(t, "id_sup_424_plan")

	const (
		activeV3Scopes   = 48
		supportsPerScope = 800
		orphanSets       = 12
		legacyStateRows  = 45
	)
	seedIdentitySupportScaleCorpus(t, ctx, db, activeV3Scopes, supportsPerScope, orphanSets, legacyStateRows)

	const (
		earlyDigest    = "sha256:0000000000000000000000000000000000000000000000000000000000000001"
		earlyImageRef  = "registry.example.com/scope-01/app-0001@" + earlyDigest
		targetRepo     = "registry.example.com/scope-01/app-0001"
		missingRepo    = "registry.example.com/does-not-exist/app"
		targetSrcRepo  = "repo:src:01:0001"
		targetScopeID  = "repo:v3:01"
		earlyMatchRepo = "registry.example.com/shared/early-fill"
	)

	for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
		t.Run(mode, func(t *testing.T) {
			// 1. Arm-by-arm index verification + zero Seq Scan + zero-legacy short-circuit.
			armCases := []struct {
				name      string
				args      identitySupportQueryArgs
				wantIdx   []string
				wantEmpty []string // aliases whose table scan must have ActualLoops == 0
			}{
				{
					name:      "arm1_digest",
					args:      identitySupportQueryArgs{digests: []string{earlyDigest}, afterFactID: strPtr(""), resultLimit: intPtr(50)},
					wantIdx:   []string{"container_image_identity_supports_pkey"},
					wantEmpty: []string{"s2", "s3", "s5"},
				},
				{
					name:      "arm2_image_ref",
					args:      identitySupportQueryArgs{imageRefs: []string{earlyImageRef}, afterFactID: strPtr(""), resultLimit: intPtr(50)},
					wantIdx:   []string{"container_image_identity_supports_image_ref_idx"},
					wantEmpty: []string{"s1", "s3", "s5"},
				},
				{
					name:      "arm3_repository_id",
					args:      identitySupportQueryArgs{repositoryIDs: []string{targetRepo}, afterFactID: strPtr(""), resultLimit: intPtr(50)},
					wantIdx:   []string{"container_image_identity_supports_repository_idx"},
					wantEmpty: []string{"s1", "s2", "s5"},
				},
				{
					name:      "arm4_source_repository_id",
					args:      identitySupportQueryArgs{sourceRepositoryIDs: []string{targetSrcRepo}, afterFactID: strPtr(""), resultLimit: intPtr(50)},
					wantIdx:   []string{"container_image_identity_supports_source_repositories_idx"},
					wantEmpty: []string{"s1", "s2", "s3", "s5"},
				},
				{
					name:      "arm5_scope_id",
					args:      identitySupportQueryArgs{scopeIDs: []string{targetScopeID}, afterFactID: strPtr(""), resultLimit: intPtr(50)},
					wantIdx:   []string{"container_image_identity_supports_pkey"},
					wantEmpty: []string{"s1", "s2", "s3"},
				},
			}

			for _, ac := range armCases {
				t.Run(ac.name, func(t *testing.T) {
					assertSupportFactsParityWith262(t, ctx, db, mode+"/"+ac.name, ac.args)
					res := explainPreparedSupportFacts(t, ctx, db, mode, identitySupportFactsProductionFn, ac.args)
					assertZeroSeqScanAndLegacyShortCircuit(t, mode+"/"+ac.name, res)
					assertV3MatchedKeysShape(t, mode+"/"+ac.name, res, activeV3Scopes, false)
					assertExpectedIndexesAndSkippedArms(t, mode+"/"+ac.name, res, ac.wantIdx, ac.wantEmpty)
				})
			}

			// 2. Early-stop proof: scope 01 alone fills LIMIT 5, so outer loop stops well before 48 scopes.
			t.Run("early_stop_limit_5", func(t *testing.T) {
				earlyArgs := identitySupportQueryArgs{
					repositoryIDs: []string{earlyMatchRepo},
					afterFactID:   strPtr(""),
					resultLimit:   intPtr(5),
				}
				assertSupportFactsParityWith262(t, ctx, db, mode+"/early_stop", earlyArgs)
				res := explainPreparedSupportFacts(t, ctx, db, mode, identitySupportFactsProductionFn, earlyArgs)
				assertZeroSeqScanAndLegacyShortCircuit(t, mode+"/early_stop", res)
				assertV3MatchedKeysShape(t, mode+"/early_stop", res, activeV3Scopes, true)
			})

			// 3. Before/after shared-buffer comparison vs frozen 262 oracle (>= 10x reduction).
			for _, cmp := range []struct {
				name string
				args identitySupportQueryArgs
			}{
				{
					name: "matching_repo_supply_chain_shape",
					args: identitySupportQueryArgs{
						repositoryIDs:       []string{targetRepo},
						sourceRepositoryIDs: []string{targetRepo},
						scopeIDs:            []string{targetRepo},
						afterFactID:         strPtr(""),
						resultLimit:         intPtr(500),
					},
				},
				{
					name: "zero_match_repo_supply_chain_shape",
					args: identitySupportQueryArgs{
						repositoryIDs:       []string{missingRepo},
						sourceRepositoryIDs: []string{missingRepo},
						scopeIDs:            []string{missingRepo},
						afterFactID:         strPtr(""),
						resultLimit:         intPtr(500),
					},
				},
			} {
				t.Run("buffers_"+cmp.name, func(t *testing.T) {
					assertSupportFactsParityWith262(t, ctx, db, mode+"/"+cmp.name, cmp.args)
					before := explainPreparedSupportFacts(t, ctx, db, mode, identitySupportFactsOracle262Fn, cmp.args)
					after := explainPreparedSupportFacts(t, ctx, db, mode, identitySupportFactsProductionFn, cmp.args)
					assertZeroSeqScanAndLegacyShortCircuit(t, mode+"/"+cmp.name, after)
					assertV3MatchedKeysShape(t, mode+"/"+cmp.name, after, activeV3Scopes, false)
					ratio := float64(before.sharedBuffers) / float64(maxInt64(after.sharedBuffers, 1))
					t.Logf(
						"BENCH %s/%s: 262_buffers=%d (%.3fms) -> 424_buffers=%d (%.3fms) reduction=%.1fx",
						mode, cmp.name, before.sharedBuffers, before.execTimeMS, after.sharedBuffers, after.execTimeMS, ratio,
					)
					if ratio < 10.0 {
						t.Fatalf("%s/%s: buffer reduction = %.2fx (< 10x): 262=%d 424=%d\n424 plan:\n%s",
							mode, cmp.name, ratio, before.sharedBuffers, after.sharedBuffers, after.rawJSON)
					}
				})
			}
		})
	}
}

func TestContainerImageIdentitySupportFactsIndexAnchoredBootstrapIdempotentLive(t *testing.T) {
	dsn := identitySupportProofDSN(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	for run := 1; run <= 2; run++ {
		if err := ApplyBootstrap(ctx, SQLDB{DB: db}); err != nil {
			t.Fatalf("ApplyBootstrap run %d: %v", run, err)
		}
	}
	var src string
	if err := db.QueryRowContext(ctx, `
		SELECT prosrc FROM pg_proc WHERE proname = 'container_image_identity_current_support_facts_for'
	`).Scan(&src); err != nil {
		t.Fatalf("read installed function source: %v", err)
	}
	for _, want := range []string{"active_v3_states", "v3_matched_keys", "legacy_present"} {
		if !strings.Contains(src, want) {
			t.Fatalf("installed function missing migration 424 marker %q", want)
		}
	}
}

func seedIdentitySupportScaleCorpus(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	activeV3Scopes int,
	supportsPerScope int,
	orphanSets int,
	legacyStateRows int,
) {
	t.Helper()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("seed scale corpus: %v\nSQL:\n%s", err, q)
		}
	}

	// Active v3 scopes + supports (plus 10 early-fill rows in scope 01).
	exec(`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, payload)
SELECT 'repo:v3:' || lpad(s::text, 2, '0'), 'repository', 'git', 'repo:v3:' || lpad(s::text, 2, '0'),
       'git', 'repo:v3:' || lpad(s::text, 2, '0'), now(), now(), 'active', '{}'::jsonb
FROM generate_series(1, $1::integer) AS s`, activeV3Scopes)
	exec(`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload)
SELECT 'gen:v3:' || lpad(s::text, 2, '0'), 'repo:v3:' || lpad(s::text, 2, '0'), 'test', now(), now(), 'active', '{}'::jsonb
FROM generate_series(1, $1::integer) AS s`, activeV3Scopes)
	exec(`UPDATE ingestion_scopes SET active_generation_id = 'gen:' || substring(scope_id FROM 6) WHERE scope_id LIKE 'repo:v3:%'`)
	exec(`INSERT INTO container_image_identity_support_sets (set_id, scope_id, content_hash, support_count)
SELECT sha256(convert_to('set:v3:' || lpad(s::text, 2, '0'), 'UTF8')), 'repo:v3:' || lpad(s::text, 2, '0'),
       sha256(convert_to('hash:v3:' || lpad(s::text, 2, '0'), 'UTF8')), $2::integer
FROM generate_series(1, $1::integer) AS s`, activeV3Scopes, supportsPerScope)
	exec(`INSERT INTO container_image_identity_supports (
	set_id, digest, support_id, image_ref, repository_id, outcome,
	identity_strength, canonical_writes, source_repository_ids, evidence_fact_ids, source_layers
)
SELECT
	sha256(convert_to('set:v3:' || lpad(s::text, 2, '0'), 'UTF8')),
	'sha256:' || lpad(to_hex((s - 1) * $2::integer + n), 64, '0'),
	sha256(convert_to('sup:v3:' || lpad(s::text, 2, '0') || ':' || lpad(n::text, 4, '0'), 'UTF8')),
	'registry.example.com/scope-' || lpad(s::text, 2, '0') || '/app-' || lpad(n::text, 4, '0') || '@sha256:' || lpad(to_hex((s - 1) * $2::integer + n), 64, '0'),
	CASE WHEN s = 1 AND n BETWEEN 2 AND 11 THEN 'registry.example.com/shared/early-fill'
	     ELSE 'registry.example.com/scope-' || lpad(s::text, 2, '0') || '/app-' || lpad(n::text, 4, '0') END,
	'exact_digest', 'explicit_digest', 1,
	ARRAY['repo:src:' || lpad(s::text, 2, '0') || ':' || lpad(n::text, 4, '0')]::text[],
	ARRAY['ev:' || lpad(s::text, 2, '0') || ':' || lpad(n::text, 4, '0'), repeat('x', 120)]::text[],
	ARRAY['observed_resource', 'source_declaration']::text[]
FROM generate_series(1, $1::integer) AS s
CROSS JOIN generate_series(1, $2::integer) AS n`, activeV3Scopes, supportsPerScope)
	exec(`UPDATE container_image_identity_scope_state
SET active_set_id = sha256(convert_to('set:' || substring(scope_id FROM 6), 'UTF8')),
    last_set_id = sha256(convert_to('set:' || substring(scope_id FROM 6), 'UTF8')),
    last_set_hash = sha256(convert_to('hash:' || substring(scope_id FROM 6), 'UTF8')),
    observed_at = now(), ingested_at = now()
WHERE scope_id LIKE 'repo:v3:%'`)

	// Orphaned support sets (never referenced by active_set_id).
	exec(`INSERT INTO container_image_identity_support_sets (set_id, scope_id, content_hash, support_count)
SELECT sha256(convert_to('set:orphan:' || lpad(o::text, 2, '0'), 'UTF8')), 'repo:v3:01',
       sha256(convert_to('hash:orphan:' || lpad(o::text, 2, '0'), 'UTF8')), 200
FROM generate_series(1, $1::integer) AS o`, orphanSets)
	exec(`INSERT INTO container_image_identity_supports (set_id, digest, support_id, image_ref, repository_id, outcome, source_repository_ids)
SELECT sha256(convert_to('set:orphan:' || lpad(o::text, 2, '0'), 'UTF8')),
       'sha256:ff' || lpad(to_hex(o * 1000 + n), 62, '0'),
       sha256(convert_to('sup:orphan:' || lpad(o::text, 2, '0') || ':' || lpad(n::text, 4, '0'), 'UTF8')),
       'registry.example.com/orphan-' || lpad(o::text, 2, '0') || '/app-' || lpad(n::text, 4, '0'),
       'registry.example.com/scope-01/app-0001', 'exact_digest', ARRAY['repo:src:01:0001']::text[]
FROM generate_series(1, $1::integer) AS o
CROSS JOIN generate_series(1, 200) AS n`, orphanSets)

	// Legacy scope-state rows (active_set_id IS NULL) + 3,000 non-legacy fact_records.
	exec(`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, payload)
SELECT 'repo:legacy-empty:' || lpad(s::text, 2, '0'), 'repository', 'git', 'repo:legacy-empty:' || lpad(s::text, 2, '0'),
       'git', 'repo:legacy-empty:' || lpad(s::text, 2, '0'), now(), now(), 'active', '{}'::jsonb
FROM generate_series(1, $1::integer) AS s`, legacyStateRows)
	exec(`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload)
SELECT 'gen:legacy-empty:' || lpad(s::text, 2, '0'), 'repo:legacy-empty:' || lpad(s::text, 2, '0'), 'test', now(), now(), 'active', '{}'::jsonb
FROM generate_series(1, $1::integer) AS s`, legacyStateRows)
	exec(`UPDATE ingestion_scopes SET active_generation_id = 'gen:' || substring(scope_id FROM 6) WHERE scope_id LIKE 'repo:legacy-empty:%'`)
	exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
SELECT 'file:noise:' || lpad(n::text, 5, '0'),
       'repo:legacy-empty:' || lpad((((n - 1) % $1::integer) + 1)::text, 2, '0'),
       'gen:legacy-empty:' || lpad((((n - 1) % $1::integer) + 1)::text, 2, '0'),
       'file', 'sfk:file:' || lpad(n::text, 5, '0'), 'git', 'src/f_' || lpad(n::text, 5, '0') || '.go',
       now(), now(), FALSE, jsonb_build_object('path', 'src/f_' || lpad(n::text, 5, '0') || '.go', 'pad', repeat('p', 120)), fact_domain_family('file')
FROM generate_series(1, 3000) AS n`, legacyStateRows)

	exec(`VACUUM ANALYZE container_image_identity_supports, container_image_identity_scope_state, ingestion_scopes, scope_generations, fact_records`)
}

func assertZeroSeqScanAndLegacyShortCircuit(t *testing.T, label string, res identitySupportExplainResult) {
	t.Helper()
	res.root.walk(func(n identitySupportPlanNode) {
		if n.NodeType == "Seq Scan" && (n.RelationName == "container_image_identity_supports" || n.RelationName == "fact_records") {
			t.Errorf("%s: forbidden Seq Scan on %s (alias=%s)\nplan:\n%s", label, n.RelationName, n.Alias, res.rawJSON)
		}
	})
	legacyPresent, ok := res.root.findSubplan("CTE legacy_present")
	if !ok {
		t.Fatalf("%s: missing CTE legacy_present in plan\n%s", label, res.rawJSON)
	}
	var foundPartialIOS bool
	legacyPresent.walk(func(n identitySupportPlanNode) {
		// Partitioned baseline: the legacy probe appends over fact_records
		// leaves and seeks the populated leaf index-only (the dedicated
		// container-image partial indexes were retired by the 532 series);
		// empty leaves may seq-scan under the Append without scanning rows.
		if n.NodeType == "Index Only Scan" && strings.HasPrefix(n.RelationName, "fact_records") {
			foundPartialIOS = true
			if n.HeapFetches != 0 {
				t.Errorf("%s: legacy_present Heap Fetches = %d, want 0", label, n.HeapFetches)
			}
		}
	})
	if !foundPartialIOS {
		t.Errorf("%s: legacy_present did not use Index Only Scan on a reducer_container_image_identity partial index\nplan:\n%s", label, res.rawJSON)
	}

	legacyCand, ok := res.root.findSubplan("CTE legacy_candidates")
	if !ok {
		t.Fatalf("%s: missing CTE legacy_candidates in plan\n%s", label, res.rawJSON)
	}
	legacyCand.walk(func(n identitySupportPlanNode) {
		if n.RelationName != "" && n.ActualLoops != 0 {
			t.Errorf("%s: legacy_candidates inner scan on %s ran ActualLoops=%.0f, want 0 (never executed)\nplan:\n%s",
				label, n.RelationName, n.ActualLoops, res.rawJSON)
		}
	})
}

func assertV3MatchedKeysShape(t *testing.T, label string, res identitySupportExplainResult, totalScopes int, requireEarlyStop bool) {
	t.Helper()
	matched, ok := res.root.findSubplan("CTE v3_matched_keys")
	if !ok {
		t.Fatalf("%s: missing CTE v3_matched_keys in plan\n%s", label, res.rawJSON)
	}
	if matched.NodeType != "Limit" || len(matched.Plans) == 0 || matched.Plans[0].NodeType != "Nested Loop" {
		t.Fatalf("%s: v3_matched_keys must be Limit -> Nested Loop, got %s -> %v\n%s", label, matched.NodeType, matched.Plans, res.rawJSON)
	}
	nl := matched.Plans[0]
	var sawActiveStatesCTE bool
	var innerLoops float64
	for _, ch := range nl.Plans {
		if ch.NodeType == "Gather" || ch.NodeType == "Gather Merge" || ch.NodeType == "Hash Join" {
			t.Errorf("%s: forbidden %s directly under v3_matched_keys Nested Loop", label, ch.NodeType)
		}
		if ch.NodeType == "CTE Scan" && ch.CTEName == "active_v3_states" {
			sawActiveStatesCTE = true
		}
		if ch.ParentRelationship == "Inner" {
			innerLoops = ch.ActualLoops
		}
	}
	if !sawActiveStatesCTE {
		t.Errorf("%s: v3_matched_keys Nested Loop missing outer CTE Scan on active_v3_states\n%s", label, res.rawJSON)
	}
	if requireEarlyStop && innerLoops >= float64(totalScopes) {
		t.Errorf("%s: v3_matched_keys inner ActualLoops = %.0f, want < %d (early LIMIT stop)", label, innerLoops, totalScopes)
	}
}

func assertExpectedIndexesAndSkippedArms(t *testing.T, label string, res identitySupportExplainResult, wantIdx []string, wantEmpty []string) {
	t.Helper()
	seenIdx := make(map[string]bool)
	aliasLoops := make(map[string]float64)
	res.root.walk(func(n identitySupportPlanNode) {
		if n.IndexName != "" && n.ActualLoops > 0 {
			seenIdx[n.IndexName] = true
		}
		if n.Alias != "" && n.RelationName == "container_image_identity_supports" {
			aliasLoops[n.Alias] += n.ActualLoops
		}
	})
	for _, idx := range wantIdx {
		if !seenIdx[idx] {
			t.Errorf("%s: expected active scan on index %q, seen=%v\nplan:\n%s", label, idx, seenIdx, res.rawJSON)
		}
	}
	for _, alias := range wantEmpty {
		if loops := aliasLoops[alias]; loops != 0 {
			t.Errorf("%s: empty-array arm %q executed %.0f loops, want 0", label, alias, loops)
		}
	}
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
