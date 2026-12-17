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
	if err != nil || len(wantEnvs) != 6235 {
		t.Fatalf("buffered control got (%d, %v), want (6235, nil)", len(wantEnvs), err)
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
			if queryA != 1 || queryB != 1 || hydrations != wantChunks || total != 1+2+wantChunks {
				t.Fatalf("pageSize=%d queries A=%d B=%d hydrate=%d total=%d, want 1/1/%d/%d", pageSize, queryA, queryB, hydrations, total, wantChunks, 1+2+wantChunks)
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
		logPlanSummary(t, fmt.Sprintf("hydrate(%s) pkey_loops=%d of %d fact_ids", mode, loops, len(hydrateIDs)), hydratePlan)
		t.Logf("hydrate (%s) plan:\n%s", mode, hydratePlan)
	}
}
