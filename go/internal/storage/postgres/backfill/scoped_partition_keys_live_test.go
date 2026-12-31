// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Live proof for issue #12951. It runs only against the disposable PostgreSQL
// named by ESHU_BACKFILL_BOUNDS_PROOF_DSN with
// ESHU_BACKFILL_BOUNDS_PROOF_DISPOSABLE=1.
package backfill_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #12951 disposable PostgreSQL 18 proof on the 60-scope corpus plus 400 non-matching scopes that the v3 partition stream runs the Query A and Query B candidate-key scans exactly once per call and hydrates the keys through fact_records_pkey in chunks of up to pageSize consecutive keys that may span partitions, with row-for-row reflect.DeepEqual parity and identical stats against the buffered loader, per-partition budget streaming where the buffered fleet cap fails, and EXPLAIN ANALYZE BUFFERS under auto and force_generic_plan showing Query B on relationship_reference_candidate_keys_tokens_gin_idx, Query A on relationship_reference_candidate_keys_unconditional_markers_idx, scope_generations probed once per matched scope only, and hydration probing fact_records*_pkey at most once per fact_id; enrolled in the live-postgres-readiness runner; wall time is logged, not gated
//eshu:readiness:env ESHU_BACKFILL_BOUNDS_PROOF_DISPOSABLE ESHU_BACKFILL_BOUNDS_PROOF_DSN

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/relationships"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

const matchedCorpusScopes = 60

var (
	explainExecutionTime = regexp.MustCompile(`Execution Time: [0-9.]+ ms`)
	explainTopBuffers    = regexp.MustCompile(`(?m)^\s*Buffers: [^\n]*`)
	// infraPkeyNeverExecutedPattern matches the EXPLAIN line proving the
	// cloud_infra arm never ran: the LIMIT 1 short-circuits the UNION ALL
	// once the code arm yields the row.
	infraPkeyNeverExecutedPattern = regexp.MustCompile(`Index Scan using fact_records_cloud_infra_pkey on fact_records_cloud_infra[^\n]*\(never executed\)`)
)

// expectedHydrationChunks derives the chunk count independently of the
// stream: it reads both key scans directly, unions their keys, counts the
// partitions, and returns ceil(unique keys / pageSize), since chunks hold
// pageSize consecutive keys and cross partition boundaries.
func expectedHydrationChunks(t *testing.T, ctx context.Context, database *sql.DB, tokens []string, pageSize int) (partitions, chunks int) {
	t.Helper()
	partitionSet := make(map[string]struct{})
	keySet := make(map[string]struct{})
	for _, scan := range []struct {
		query string
		args  []any
	}{
		{backfill.ListKeyedUnconditionalMarkerCandidateKeysQuery, nil},
		{backfill.ListKeyedCatalogAnchorCandidateKeysQuery, []any{array.StringArray(tokens)}},
	} {
		rows, err := database.QueryContext(ctx, scan.query, scan.args...)
		if err != nil {
			t.Fatalf("direct key scan: %v", err)
		}
		for rows.Next() {
			var scopeID, generationID, factID string
			if err := rows.Scan(&scopeID, &generationID, &factID); err != nil {
				_ = rows.Close()
				t.Fatalf("scan key: %v", err)
			}
			part := scopeID + "\x00" + generationID
			partitionSet[part] = struct{}{}
			keySet[part+"\x00"+factID] = struct{}{}
		}
		_ = rows.Close()
		if err := rows.Err(); err != nil {
			t.Fatalf("key rows: %v", err)
		}
	}
	return len(partitionSet), (len(keySet) + pageSize - 1) / pageSize
}

func logPlanSummary(t *testing.T, label, plan string) {
	t.Helper()
	t.Logf("%s %s top-%s", label, explainExecutionTime.FindString(plan), strings.TrimSpace(explainTopBuffers.FindString(plan)))
}

// TestBackfillPartitionKeysSinglePassLiveProof is the live PG18 proof for
// #12951 (see the readiness reason above for the full claim list).
func TestBackfillPartitionKeysSinglePassLiveProof(t *testing.T) {
	dsn := backfillBoundsProofDSN(t)
	ctx, database := postgresproof.OpenDisposableBootstrapDatabase(
		t, dsn, os.Getenv("ESHU_BACKFILL_BOUNDS_PROOF_DISPOSABLE"), 10*time.Minute,
		func(ctx context.Context, database *sql.DB) error {
			return postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: database})
		},
	)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()

	seedPartitionStreamCorpus(t, ctx, database, true)
	// One gcp_cloud_relationship fact shaped exactly like the anc-*-0001
	// rows (shared-platform payload, v3 sidecar key with um marker and
	// exact token) so both the buffered control and the v3 stream match it
	// and the cloud_infra arm hydrates end to end.
	if _, err := database.ExecContext(ctx, `INSERT INTO fact_records
(fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
VALUES ('gcp-038-0001', 'git:scope_038', 'gen-038', 'gcp_cloud_relationship', fact_domain_family('gcp_cloud_relationship'),
        'st-gcp-038-0001', 'git', 'sf-gcp-038-0001', $1::timestamptz + INTERVAL '1 second', $1::timestamptz, FALSE,
        jsonb_build_object('repo_id','repo-38','content_path','app.yaml','content','kind: Application shared-platform'))`,
		time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatalf("seed gcp_cloud_relationship fact: %v", err)
	}
	if _, err := database.ExecContext(ctx, `INSERT INTO relationship_reference_candidate_keys
(fact_id, scope_id, generation_id, source_repo_id, reference_key, keys_version, um_kind_application, reference_tokens)
VALUES ('gcp-038-0001', 'git:scope_038', 'gen-038', 'repo-38', '|shared-platform|', 3, TRUE, ARRAY['shared-platform'])`); err != nil {
		t.Fatalf("seed gcp_cloud_relationship sidecar key: %v", err)
	}
	// Filler gcp_cloud_relationship facts with no sidecar key and no anchor
	// text, so neither the buffered control nor the v3 stream matches them:
	// they only fatten the cloud_infra partition past the planner's
	// seq-scan cutoff so the cloud_infra arm shows its PK probe honestly.
	if _, err := database.ExecContext(ctx, `INSERT INTO fact_records
(fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
SELECT 'gcp-fill-' || LPAD(g::text, 5, '0'), 'git:noise-0001', 'noise-gen-0001', 'gcp_cloud_relationship', fact_domain_family('gcp_cloud_relationship'),
       'st-gcp-fill-' || g, 'git', 'sf-gcp-fill-' || g, $1::timestamptz + (g || ' milliseconds')::interval, $1::timestamptz, FALSE,
       jsonb_build_object('repo_id','repo-filler','content_path','filler.txt','content','filler payload with no anchor text')
FROM generate_series(1, 2000) g`,
		time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatalf("seed gcp_cloud_relationship filler facts: %v", err)
	}
	if _, err := database.ExecContext(ctx, `ANALYZE fact_records, relationship_reference_candidate_keys`); err != nil {
		t.Fatalf("analyze after gcp seed: %v", err)
	}
	var totalScopes int
	if err := database.QueryRowContext(ctx, `SELECT count(*) FROM ingestion_scopes`).Scan(&totalScopes); err != nil {
		t.Fatalf("count scopes: %v", err)
	}
	if totalScopes <= matchedCorpusScopes {
		t.Fatalf("corpus holds %d scopes, want noise scopes beyond the %d matched ones", totalScopes, matchedCorpusScopes)
	}
	counting := newQueryCountingDB(database)
	catalog := []relationships.CatalogEntry{{RepoID: "repo-shared", Aliases: []string{"repo-shared", "shared-platform"}}}
	tokens := relationships.CatalogPayloadAnchors(catalog)

	bufStart := time.Now()
	wantEnvs, wantStats, err := backfill.LoadAnchorScopedRelationshipFactsBudgetPaged(ctx, counting, catalog, catalog, backfill.RelationshipFactLoadBudget{}, 500)
	bufDur := time.Since(bufStart)
	if err != nil || len(wantEnvs) != 6236 {
		t.Fatalf("buffered control got (%d, %v), want (6236, nil)", len(wantEnvs), err)
	}
	perPartBudget := backfill.RelationshipFactLoadBudget{MaxBytes: wantStats.Bytes / 10}
	if _, _, bufErr := backfill.LoadAnchorScopedRelationshipFactsBudgetPaged(ctx, counting, catalog, catalog, perPartBudget, 500); !errors.Is(bufErr, backfill.ErrRelationshipFactLoadBudgetExceeded) {
		t.Fatalf("buffered control at budget err = %v, want ErrRelationshipFactLoadBudgetExceeded", bufErr)
	}
	t.Logf("buffered control: rows=%d bytes=%d wall=%s", wantStats.Rows, wantStats.Bytes, bufDur.Round(time.Microsecond))

	for _, pageSize := range []int{100, 500} {
		wantParts, wantChunks := expectedHydrationChunks(t, ctx, database, tokens, pageSize)
		if wantParts != matchedCorpusScopes {
			t.Fatalf("direct key scans span %d partitions, want %d", wantParts, matchedCorpusScopes)
		}
		for run := 0; run < 3; run++ {
			counting.reset()
			var gotParts []backfill.ScopeGenerationPartition
			var gotEnvs []facts.Envelope
			seen := make(map[backfill.ScopeGenerationPartition]struct{})
			start := time.Now()
			gotStats, err := backfill.StreamAnchorScopedRelationshipFactsByPartitionPaged(ctx, counting, catalog, perPartBudget, pageSize,
				func(_ context.Context, part backfill.ScopeGenerationPartition, group []facts.Envelope) error {
					if _, dup := seen[part]; dup {
						t.Fatalf("partition %+v delivered more than once", part)
					}
					seen[part] = struct{}{}
					gotParts, gotEnvs = append(gotParts, part), append(gotEnvs, group...)
					return nil
				})
			wall := time.Since(start)
			if err != nil || len(gotParts) != matchedCorpusScopes || gotStats != wantStats {
				t.Fatalf("stream got (parts=%d, stats=%+v, err=%v), want (%d, %+v, nil)", len(gotParts), gotStats, err, matchedCorpusScopes, wantStats)
			}
			for i := 1; i < len(gotParts); i++ {
				if gotParts[i-1].ScopeID >= gotParts[i].ScopeID {
					t.Fatalf("partitions out of COLLATE C order: %q >= %q", gotParts[i-1].ScopeID, gotParts[i].ScopeID)
				}
			}
			sort.Slice(gotEnvs, func(i, j int) bool {
				if !gotEnvs[i].ObservedAt.Equal(gotEnvs[j].ObservedAt) {
					return gotEnvs[i].ObservedAt.Before(gotEnvs[j].ObservedAt)
				}
				return gotEnvs[i].FactID < gotEnvs[j].FactID
			})
			if !reflect.DeepEqual(gotEnvs, wantEnvs) {
				t.Fatalf("stream vs buffered parity mismatch: got=%d want=%d", len(gotEnvs), len(wantEnvs))
			}
			queryA := counting.count(backfill.ListKeyedUnconditionalMarkerCandidateKeysQuery)
			queryB := counting.count(backfill.ListKeyedCatalogAnchorCandidateKeysQuery)
			hydrations := counting.count(backfill.HydratePartitionRelationshipFactRecordsQuery)
			total := counting.total()
			// The stream issues one Query A, one Query B, and one hydration per
			// chunk. #12922 retired the readiness-marker probe that used to add
			// a third fixed query, so total is 2+chunks.
			if queryA != 1 || queryB != 1 || hydrations != wantChunks || total != 2+wantChunks {
				t.Fatalf("pageSize=%d queries A=%d B=%d hydrate=%d total=%d, want 1/1/%d/%d", pageSize, queryA, queryB, hydrations, total, wantChunks, 2+wantChunks)
			}
			t.Logf("AFTER pageSize=%d run=%d wall=%s parts=%d rows=%d bytes=%d queryB=%d queryA=%d hydrate=%d total_queries=%d",
				pageSize, run, wall.Round(time.Microsecond), len(gotParts), gotStats.Rows, gotStats.Bytes, queryB, queryA, hydrations, total)
		}
	}

	conn, err := database.Conn(ctx)
	if err != nil {
		t.Fatalf("open explain conn: %v", err)
	}
	defer func() { _ = conn.Close() }()
	queryAPlan := explainBoundsShape(t, ctx, database, backfill.ListKeyedUnconditionalMarkerCandidateKeysQuery)
	if !strings.Contains(queryAPlan, "relationship_reference_candidate_keys_unconditional_markers_idx") {
		t.Fatalf("Query A keys missing _unconditional_markers_idx:\n%s", queryAPlan)
	}
	if loops := maxScopeGenerationsProbeLoops(t, "query_a_keys", queryAPlan); loops > matchedCorpusScopes {
		t.Fatalf("Query A keys probed scope_generations %d times, want <= %d matched scopes:\n%s", loops, matchedCorpusScopes, queryAPlan)
	}
	logPlanSummary(t, "query_a_keys (no parameters: one plan)", queryAPlan)
	t.Logf("query_a_keys plan:\n%s", queryAPlan)

	tokenArg := "ARRAY['" + strings.Join(tokens, "','") + "']::text[]"
	// One 100-key chunk that spans two partitions, in key order: the last 50
	// anchor facts of scope_038, then the first 50 of scope-039.
	var hydrateIDs, hydrateScopes, hydrateGens []string
	for _, span := range []struct {
		scope, gen, prefix string
		from               int
	}{{"git:scope_038", "gen-038", "anc-038", 51}, {"git:scope-039", "gen-039", "anc-039", 1}} {
		for k := span.from; k < span.from+50; k++ {
			hydrateIDs = append(hydrateIDs, fmt.Sprintf("'%s-%04d'", span.prefix, k))
			hydrateScopes = append(hydrateScopes, "'"+span.scope+"'")
			hydrateGens = append(hydrateGens, "'"+span.gen+"'")
		}
	}
	hydrateArg := "ARRAY[" + strings.Join(hydrateIDs, ",") + "]::text[], ARRAY[" + strings.Join(hydrateScopes, ",") +
		"]::text[], ARRAY[" + strings.Join(hydrateGens, ",") + "]::text[]"
	// The gcp_cloud_relationship row hydrates cleanly through the
	// cloud_infra arm: the code arm misses, the UNION ALL falls through,
	// and the outer scope/generation/kind filters keep the row.
	gcpRows, err := database.QueryContext(ctx, backfill.HydratePartitionRelationshipFactRecordsQuery,
		array.StringArray([]string{"gcp-038-0001"}),
		array.StringArray([]string{"git:scope_038"}),
		array.StringArray([]string{"gen-038"}))
	if err != nil {
		t.Fatalf("hydrate gcp_cloud_relationship row: %v", err)
	}
	if !gcpRows.Next() {
		_ = gcpRows.Close()
		t.Fatal("hydrate gcp_cloud_relationship row returned no envelope")
	}
	gcpEnv, _, err := backfill.ScanFactEnvelopeWithPayloadSize(gcpRows)
	if err != nil {
		_ = gcpRows.Close()
		t.Fatalf("scan gcp_cloud_relationship envelope: %v", err)
	}
	if gcpRows.Next() {
		_ = gcpRows.Close()
		t.Fatal("hydrate gcp_cloud_relationship row returned more than one envelope")
	}
	_ = gcpRows.Close()
	if err := gcpRows.Err(); err != nil {
		t.Fatalf("hydrate gcp_cloud_relationship rows: %v", err)
	}
	if gcpEnv.FactKind != "gcp_cloud_relationship" || gcpEnv.FactID != "gcp-038-0001" {
		t.Fatalf("hydrate gcp_cloud_relationship row got (%s, %s), want (gcp_cloud_relationship, gcp-038-0001)", gcpEnv.FactKind, gcpEnv.FactID)
	}
	hydrateGCPArg := "ARRAY['gcp-038-0001']::text[], ARRAY['git:scope_038']::text[], ARRAY['gen-038']::text[]"
	for _, mode := range []string{"auto", "force_generic_plan"} {
		queryBPlan := explainPreparedPlan(t, ctx, conn, "qb_keys", backfill.ListKeyedCatalogAnchorCandidateKeysQuery, mode, "text[]", tokenArg)
		if !strings.Contains(queryBPlan, "relationship_reference_candidate_keys_tokens_gin_idx") {
			t.Fatalf("Query B keys (%s) missing _tokens_gin_idx:\n%s", mode, queryBPlan)
		}
		if strings.Contains(queryBPlan, "Seq Scan on relationship_reference_candidate_keys") {
			t.Fatalf("Query B keys (%s) seq-scans the sidecar:\n%s", mode, queryBPlan)
		}
		if loops := maxScopeGenerationsProbeLoops(t, "query_b_keys("+mode+")", queryBPlan); loops > matchedCorpusScopes {
			t.Fatalf("Query B keys (%s) probed scope_generations %d times of %d scopes, want <= %d matched:\n%s", mode, loops, totalScopes, matchedCorpusScopes, queryBPlan)
		}
		logPlanSummary(t, "query_b_keys("+mode+")", queryBPlan)
		t.Logf("query_b_keys (%s) plan:\n%s", mode, queryBPlan)

		hydratePlan := explainPreparedPlan(t, ctx, conn, "hydrate", backfill.HydratePartitionRelationshipFactRecordsQuery, mode, "text[], text[], text[]", hydrateArg)
		loops := assertFactRecordsPkeyLoopsBounded(t, "hydrate("+mode+")", hydratePlan, len(hydrateIDs))
		if !strings.Contains(hydratePlan, "Index Scan using fact_records_code_pkey on fact_records_code") {
			t.Fatalf("hydrate (%s) never probed the code partition PK:\n%s", mode, hydratePlan)
		}
		if !strings.Contains(hydratePlan, "domain_family = 'code'") {
			t.Fatalf("hydrate (%s) code probe is not an exact (domain_family, fact_id) lookup:\n%s", mode, hydratePlan)
		}
		if infraPkeyNeverExecutedPattern.FindString(hydratePlan) == "" {
			t.Fatalf("hydrate (%s) of code facts must leave fact_records_cloud_infra_pkey unexecuted:\n%s", mode, hydratePlan)
		}
		logPlanSummary(t, fmt.Sprintf("hydrate(%s) pkey_loops=%d of %d fact_ids", mode, loops, len(hydrateIDs)), hydratePlan)
		t.Logf("hydrate (%s) plan:\n%s", mode, hydratePlan)

		gcpPlan := explainPreparedPlan(t, ctx, conn, "hydrate_gcp", backfill.HydratePartitionRelationshipFactRecordsQuery, mode, "text[], text[], text[]", hydrateGCPArg)
		if !strings.Contains(gcpPlan, "Index Scan using fact_records_code_pkey on fact_records_code") {
			t.Fatalf("hydrate_gcp (%s) never probed the code partition PK first:\n%s", mode, gcpPlan)
		}
		if !strings.Contains(gcpPlan, "Index Scan using fact_records_cloud_infra_pkey on fact_records_cloud_infra") {
			t.Fatalf("hydrate_gcp (%s) never probed the cloud_infra partition PK:\n%s", mode, gcpPlan)
		}
		if !strings.Contains(gcpPlan, "domain_family = 'cloud_infra'") {
			t.Fatalf("hydrate_gcp (%s) cloud_infra probe is not an exact (domain_family, fact_id) lookup:\n%s", mode, gcpPlan)
		}
		if line := infraPkeyNeverExecutedPattern.FindString(gcpPlan); line != "" {
			t.Fatalf("hydrate_gcp (%s) left the cloud_infra PK unexecuted:\n%s", mode, gcpPlan)
		}
		for _, other := range []string{
			"fact_records_documentation",
			"fact_records_identity_secrets",
			"fact_records_kubernetes_runtime",
			"fact_records_supply_chain",
			"fact_records_operations",
			"fact_records_reducer_derived",
		} {
			if strings.Contains(hydratePlan, other) || strings.Contains(gcpPlan, other) {
				t.Fatalf("hydrate plan (%s) touched unexpected partition %s", mode, other)
			}
		}
		logPlanSummary(t, "hydrate_gcp("+mode+")", gcpPlan)
		t.Logf("hydrate_gcp (%s) plan:\n%s", mode, gcpPlan)
	}
}

// referenceOldPagedBudgetLoad derives the expected buffered result from the
// pre-#13037 shipped constants: unpaged keyed Query A, unpaged keyed Query B,
// then the legacy LIKE ANY corpus query for the oversized anchor, deduplicated
// in that order and sorted by (observed_at, fact_id).
func referenceOldPagedBudgetLoad(t *testing.T, ctx context.Context, database *sql.DB, indexed []string, oversized string) ([]facts.Envelope, backfill.RelationshipFactLoadStats) {
	t.Helper()
	seen := make(map[string]struct{})
	var envs []facts.Envelope
	var stats backfill.RelationshipFactLoadStats
	run := func(query string, args ...any) {
		rows, err := database.QueryContext(ctx, query, args...)
		if err != nil {
			t.Fatalf("reference query: %v", err)
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			env, size, err := backfill.ScanFactEnvelopeWithPayloadSize(rows)
			if err != nil {
				t.Fatalf("reference scan: %v", err)
			}
			if _, dup := seen[env.FactID]; dup {
				continue
			}
			seen[env.FactID] = struct{}{}
			stats.Rows++
			stats.Bytes += int64(size)
			envs = append(envs, env)
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("reference rows: %v", err)
		}
	}
	run(backfill.ListKeyedUnconditionalMarkerRelationshipFactRecordsQuery)
	run(backfill.ListKeyedCatalogAnchorRelationshipFactRecordsQuery, array.StringArray(indexed))
	run(backfill.ListOnboardedRepoScopedRelationshipFactRecordsQuery, array.StringArray([]string{"%" + oversized + "%"}))
	sort.Slice(envs, func(i, j int) bool {
		if !envs[i].ObservedAt.Equal(envs[j].ObservedAt) {
			return envs[i].ObservedAt.Before(envs[j].ObservedAt)
		}
		return envs[i].FactID < envs[j].FactID
	})
	return envs, stats
}

// expectedKeyOrderBudgetStats independently replays the consumer contract
// from the shipped key and hydrate constants: keys sorted bytewise, hydrated
// in pageSize chunks, every unique row charged until the first breach.
func expectedKeyOrderBudgetStats(t *testing.T, ctx context.Context, database *sql.DB, indexed []string, pageSize int, maxBytes int64) backfill.RelationshipFactLoadStats {
	t.Helper()
	type key struct{ scope, gen, fact string }
	var keys []key
	for _, scan := range []struct {
		query string
		args  []any
	}{
		{backfill.ListKeyedUnconditionalMarkerCandidateKeysQuery, nil},
		{backfill.ListKeyedCatalogAnchorCandidateKeysQuery, []any{array.StringArray(indexed)}},
	} {
		rows, err := database.QueryContext(ctx, scan.query, scan.args...)
		if err != nil {
			t.Fatalf("budget key scan: %v", err)
		}
		for rows.Next() {
			var k key
			if err := rows.Scan(&k.scope, &k.gen, &k.fact); err != nil {
				_ = rows.Close()
				t.Fatalf("budget key: %v", err)
			}
			keys = append(keys, k)
		}
		_ = rows.Close()
		if err := rows.Err(); err != nil {
			t.Fatalf("budget key rows: %v", err)
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].scope != keys[j].scope {
			return keys[i].scope < keys[j].scope
		}
		if keys[i].gen != keys[j].gen {
			return keys[i].gen < keys[j].gen
		}
		return keys[i].fact < keys[j].fact
	})
	seen := make(map[string]struct{})
	var stats backfill.RelationshipFactLoadStats
	for offset := 0; offset < len(keys); offset += pageSize {
		end := min(offset+pageSize, len(keys))
		var ids, scopes, gens []string
		chunkSeen := make(map[key]struct{})
		for _, k := range keys[offset:end] {
			if _, dup := chunkSeen[k]; dup {
				continue
			}
			chunkSeen[k] = struct{}{}
			ids, scopes, gens = append(ids, k.fact), append(scopes, k.scope), append(gens, k.gen)
		}
		rows, err := database.QueryContext(ctx, backfill.HydratePartitionRelationshipFactRecordsQuery,
			array.StringArray(ids), array.StringArray(scopes), array.StringArray(gens))
		if err != nil {
			t.Fatalf("budget hydrate: %v", err)
		}
		breached := false
		for rows.Next() {
			env, size, err := backfill.ScanFactEnvelopeWithPayloadSize(rows)
			if err != nil {
				_ = rows.Close()
				t.Fatalf("budget hydrate scan: %v", err)
			}
			if _, dup := seen[env.FactID]; dup {
				continue
			}
			seen[env.FactID] = struct{}{}
			stats.Rows++
			stats.Bytes += int64(size)
			if stats.Bytes > maxBytes {
				breached = true
				break
			}
		}
		_ = rows.Close()
		if breached {
			return stats
		}
	}
	t.Fatalf("budget %d never breached in key-order replay (stats=%+v)", maxBytes, stats)
	return stats
}

// TestLoadAnchorScopedRelationshipFactsKeyedBudgetSinglePassLiveProof is the
// #13037 live differential: the v3 whole-load budget loader (single-pass keys
// + chunked hydrate) against the old paged reference on one seeded fixture.
func TestLoadAnchorScopedRelationshipFactsKeyedBudgetSinglePassLiveProof(t *testing.T) {
	dsn := backfillBoundsProofDSN(t)
	ctx, database := postgresproof.OpenDisposableBootstrapDatabase(
		t, dsn, os.Getenv("ESHU_BACKFILL_BOUNDS_PROOF_DISPOSABLE"), 10*time.Minute,
		func(ctx context.Context, database *sql.DB) error {
			return postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: database})
		},
	)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()

	seedPartitionStreamCorpus(t, ctx, database, false)
	at := time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)
	oversized := strings.Repeat("z", relationships.MaxCatalogReferenceTokenBytes+16)
	if _, err := database.ExecContext(ctx, `INSERT INTO fact_records
(fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
VALUES ('gcp-038-0001', 'git:scope_038', 'gen-038', 'gcp_cloud_relationship', fact_domain_family('gcp_cloud_relationship'),
        'st-gcp-038-0001', 'git', 'sf-gcp-038-0001', $1::timestamptz + INTERVAL '1 second', $1::timestamptz, FALSE,
        jsonb_build_object('repo_id','repo-38','content_path','app.yaml','content','kind: Application shared-platform')),
       ('legacy-oversized-0001', 'git:scope-001', 'gen-001', 'content', fact_domain_family('content'),
        'st-legacy-oversized-0001', 'git', 'sf-legacy-oversized-0001', $1::timestamptz + INTERVAL '2 seconds', $1::timestamptz, FALSE,
        jsonb_build_object('repo_id','repo-1','content_path','big.txt','content',$2::text))`, at, oversized); err != nil {
		t.Fatalf("seed gcp + oversized facts: %v", err)
	}
	if _, err := database.ExecContext(ctx, `INSERT INTO relationship_reference_candidate_keys
(fact_id, scope_id, generation_id, source_repo_id, reference_key, keys_version, um_kind_application, reference_tokens)
VALUES ('gcp-038-0001', 'git:scope_038', 'gen-038', 'repo-38', '|shared-platform|', 3, TRUE, ARRAY['shared-platform'])`); err != nil {
		t.Fatalf("seed gcp sidecar key: %v", err)
	}
	if _, err := database.ExecContext(ctx, `ANALYZE fact_records, relationship_reference_candidate_keys`); err != nil {
		t.Fatalf("analyze: %v", err)
	}

	catalog := []relationships.CatalogEntry{{RepoID: "repo-shared", Aliases: []string{"repo-shared", "shared-platform", oversized}}}
	var indexed []string
	for _, anchor := range relationships.CatalogPayloadAnchors(catalog) {
		if len(anchor) <= relationships.MaxCatalogReferenceTokenBytes {
			indexed = append(indexed, anchor)
		}
	}

	refStart := time.Now()
	wantEnvs, wantStats := referenceOldPagedBudgetLoad(t, ctx, database, indexed, oversized)
	refDur := time.Since(refStart)

	counting := newQueryCountingDB(database)
	gotStart := time.Now()
	gotEnvs, gotStats, err := backfill.LoadAnchorScopedRelationshipFactsBudgetPaged(ctx, counting, catalog, catalog, backfill.RelationshipFactLoadBudget{}, 100)
	gotDur := time.Since(gotStart)
	if err != nil {
		t.Fatalf("single-pass budget load: %v", err)
	}
	if !reflect.DeepEqual(gotEnvs, wantEnvs) || gotStats != wantStats {
		t.Fatalf("parity mismatch: got (%d, %+v), want (%d, %+v)", len(gotEnvs), gotStats, len(wantEnvs), wantStats)
	}
	found := make(map[string]bool)
	for _, env := range gotEnvs {
		found[env.FactID] = true
	}
	for _, want := range []string{"gcp-038-0001", "legacy-oversized-0001", "um-001-01", "anc-001-0002"} {
		if !found[want] {
			t.Fatalf("fact %q missing from single-pass result", want)
		}
	}
	_, wantChunks := expectedHydrationChunks(t, ctx, database, indexed, 100)
	keyA, keyB, hyd := counting.count(backfill.ListKeyedUnconditionalMarkerCandidateKeysQuery),
		counting.count(backfill.ListKeyedCatalogAnchorCandidateKeysQuery),
		counting.count(backfill.HydratePartitionRelationshipFactRecordsQuery)
	paged := counting.count(backfill.ListKeyedCatalogAnchorRelationshipFactRecordsFirstPageQuery) +
		counting.count(backfill.ListKeyedCatalogAnchorRelationshipFactRecordsCursorPageQuery) +
		counting.count(backfill.ListKeyedUnconditionalMarkerRelationshipFactRecordsFirstPageQuery) +
		counting.count(backfill.ListKeyedUnconditionalMarkerRelationshipFactRecordsCursorPageQuery)
	if keyA != 1 || keyB != 1 || hyd != wantChunks || paged != 0 {
		t.Fatalf("queries keyA=%d keyB=%d hydrate=%d paged=%d, want 1/1/%d/0", keyA, keyB, hyd, paged, wantChunks)
	}
	if legacy := counting.count(backfill.ListOnboardedRepoScopedRelationshipFactRecordsFirstPageQuery); legacy != 1 {
		t.Fatalf("oversized legacy pages = %d, want 1", legacy)
	}
	t.Logf("BEFORE old-paged reference wall=%s rows=%d bytes=%d; AFTER single-pass wall=%s", refDur.Round(time.Microsecond), wantStats.Rows, wantStats.Bytes, gotDur.Round(time.Microsecond))

	budget := backfill.RelationshipFactLoadBudget{MaxBytes: 5000}
	_, budgetStats, budgetErr := backfill.LoadAnchorScopedRelationshipFactsBudgetPaged(ctx, counting, catalog, catalog, budget, 100)
	if !errors.Is(budgetErr, backfill.ErrRelationshipFactLoadBudgetExceeded) {
		t.Fatalf("tight budget err = %v, want ErrRelationshipFactLoadBudgetExceeded", budgetErr)
	}
	if want := expectedKeyOrderBudgetStats(t, ctx, database, indexed, 100, budget.MaxBytes); budgetStats != want {
		t.Fatalf("budget stats = %+v, want key-order replay %+v", budgetStats, want)
	}
	t.Logf("budget breach stats rows=%d bytes=%d budget=%d", budgetStats.Rows, budgetStats.Bytes, budget.MaxBytes)

	beforePlan := explainBoundsShape(t, ctx, database, backfill.ListKeyedCatalogAnchorRelationshipFactRecordsFirstPageQuery, array.StringArray(indexed), 100)
	afterKeysPlan := explainBoundsShape(t, ctx, database, backfill.ListKeyedCatalogAnchorCandidateKeysQuery, array.StringArray(indexed))
	afterHydratePlan := explainBoundsShape(t, ctx, database, backfill.HydratePartitionRelationshipFactRecordsQuery,
		array.StringArray([]string{"anc-001-0001"}), array.StringArray([]string{"git:scope-001"}), array.StringArray([]string{"gen-001"}))
	if !strings.Contains(afterKeysPlan, "relationship_reference_candidate_keys_tokens_gin_idx") {
		t.Fatalf("AFTER keys plan missing _tokens_gin_idx:\n%s", afterKeysPlan)
	}
	if !strings.Contains(afterHydratePlan, "fact_records_code_pkey") {
		t.Fatalf("AFTER hydrate plan missing code PK probe:\n%s", afterHydratePlan)
	}
	beforeShared := parseExplainTopSharedBuffers(t, beforePlan)
	afterKeyShared := parseExplainTopSharedBuffers(t, afterKeysPlan)
	afterHydrateShared := parseExplainTopSharedBuffers(t, afterHydratePlan)
	if beforeShared < 1000 {
		t.Fatalf("BEFORE old paged Query B shared buffers = %d, want >= 1000 to prove materialized scan cost:\n%s", beforeShared, beforePlan)
	}
	if afterKeyShared*10 >= beforeShared {
		t.Fatalf("AFTER single-pass Query B shared buffers = %d did not cut BEFORE %d by >10x:\nBEFORE:\n%s\nAFTER:\n%s", afterKeyShared, beforeShared, beforePlan, afterKeysPlan)
	}
	if afterHydrateShared > 20 {
		t.Fatalf("AFTER single-key hydrate shared buffers = %d, want <= 20:\n%s", afterHydrateShared, afterHydratePlan)
	}
	logPlanSummary(t, "BEFORE old paged Query B first page", beforePlan)
	logPlanSummary(t, "AFTER single-pass Query B keys", afterKeysPlan)
	logPlanSummary(t, "AFTER hydrate one key", afterHydratePlan)
	t.Logf("asserted shared buffers: BEFORE=%d AFTER_KEYS=%d (%.1fx reduction) AFTER_HYDRATE_ONE=%d",
		beforeShared, afterKeyShared, float64(beforeShared)/float64(afterKeyShared), afterHydrateShared)
	t.Logf("BEFORE plan:\n%s\nAFTER keys plan:\n%s\nAFTER hydrate plan:\n%s", beforePlan, afterKeysPlan, afterHydratePlan)
}

var explainSharedBufTokenPattern = regexp.MustCompile(`(?:hit|read)=([0-9]+)`)

// parseExplainTopSharedBuffers extracts the root execution node's inclusive
// shared buffer count (hit + read) from an EXPLAIN (ANALYZE, BUFFERS) plan,
// ignoring Planning: buffer lines.
func parseExplainTopSharedBuffers(t *testing.T, plan string) int {
	t.Helper()
	for _, rawLine := range strings.Split(plan, "\n") {
		line := strings.TrimSpace(rawLine)
		if strings.HasPrefix(line, "Planning") {
			break
		}
		if !strings.HasPrefix(line, "Buffers:") || !strings.Contains(line, "shared ") {
			continue
		}
		matches := explainSharedBufTokenPattern.FindAllStringSubmatch(line, -1)
		total := 0
		for _, m := range matches {
			n, err := strconv.Atoi(m[1])
			if err != nil {
				t.Fatalf("parse buffer count %q in %q: %v", m[1], line, err)
			}
			total += n
		}
		if total > 0 {
			return total
		}
	}
	t.Fatalf("missing root execution shared Buffers line in plan:\n%s", plan)
	return 0
}
