// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

func TestListCloudResourcesMarksTruncatedWhenOriginScanHitsBatchCap(t *testing.T) {
	t.Parallel()

	// Build a SQL responder for GET /api/v0/cloud/resources?management_origin=observed&limit=10:
	// - Arm 2 returns an empty override batch (exhausted).
	// - Arm 1 returns 50 full batches of 50 rows (cloudOriginMaxBatches), and for every
	//   batch, queryEffectiveManagementOriginsForUIDs overrides every UID to "applied",
	//   so 0 rows survive into the returned page while Arm 1 is NOT exhausted.
	responses := make([]queuedSQLResult, 0, 1+2*cloudOriginMaxBatches)
	responses = append(responses, queuedSQLResult{
		cols: []string{"uid", "origin"},
	})
	for b := range cloudOriginMaxBatches {
		ownerRows := make([][]driver.Value, 0, 50)
		overrideRows := make([][]driver.Value, 0, 50)
		for i := range 50 {
			uid := fmt.Sprintf("uid-b%02d-r%02d", b, i)
			ownerRows = append(ownerRows, []driver.Value{uid, "aws_ec2_instance"})
			overrideRows = append(overrideRows, []driver.Value{uid, "applied"})
		}
		responses = append(responses,
			queuedSQLResult{cols: []string{"uid", "resource_type"}, rows: ownerRows},
			queuedSQLResult{cols: []string{"uid", "origin"}, rows: overrideRows},
		)
	}

	db := sql.OpenDB(&queuedSQLConnector{responses: responses})
	t.Cleanup(func() { _ = db.Close() })

	store := NewPostgresCloudResourceListStore(db)
	graph := &stubCloudGraphQuery{}
	mux := newPagedCloudHandler(graph, store)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/cloud/resources?management_origin=observed&limit=10", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if got, want := w.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
	}
	body := decodeCloudBody(t, w)
	if truncated, _ := body["truncated"].(bool); !truncated {
		t.Fatalf("truncated = %v, want true when origin scan hits batch cap without exhausting arm; body = %s", body["truncated"], w.Body.String())
	}
}

func TestSummarizeCloudResourcesMarksTruncatedWhenOriginOverrideScanHitsBatchCap(t *testing.T) {
	t.Parallel()

	// Base summary query returns 1 bucket; override scan returns cloudOriginMaxBatches
	// full batches of cloudOriginOverrideBatchSize rows without exhausting overrides.
	responses := make([]queuedSQLResult, 0, 1+2*cloudOriginMaxBatches)
	responses = append(responses, queuedSQLResult{
		cols: []string{"group_key", "group_count", "total_count"},
		rows: [][]driver.Value{{"observed", int64(100), int64(100)}},
	})
	for b := range cloudOriginMaxBatches {
		batchRows := make([][]driver.Value, 0, cloudOriginOverrideBatchSize)
		for i := range cloudOriginOverrideBatchSize {
			batchRows = append(batchRows, []driver.Value{fmt.Sprintf("uid-ov-%02d-%04d", b, i), "observed"})
		}
		responses = append(responses,
			queuedSQLResult{cols: []string{"uid", "origin"}, rows: batchRows},
			queuedSQLResult{cols: []string{"uid", "owner_origin", "group_key"}},
		)
	}

	db := sql.OpenDB(&queuedSQLConnector{responses: responses})
	t.Cleanup(func() { _ = db.Close() })

	store := NewPostgresCloudResourceListStore(db)
	summary, err := store.SummarizeCloudResources(context.Background(), CloudResourceSummaryFilter{
		GroupBy:   "management_origin",
		Limit:     10,
		AllScopes: true,
	})
	if err != nil {
		t.Fatalf("SummarizeCloudResources: %v", err)
	}
	if !summary.Truncated {
		t.Fatalf("summary.Truncated = false, want true when origin override scan hits cloudOriginMaxBatches cap")
	}
}

func TestHydrateCloudResourceGraphOwnershipDeterministicMinAndNoStarvation(t *testing.T) {
	t.Parallel()

	t.Run("picks lexicographically smallest repo_id regardless of row order across all three queries", func(t *testing.T) {
		t.Parallel()

		var capturedCypher []string
		var capturedLimits []int
		graph := &routingCloudGraphQuery{runFn: func(cypher string, params map[string]any) ([]map[string]any, error) {
			capturedCypher = append(capturedCypher, cypher)
			if lim, ok := params["limit"].(int); ok {
				capturedLimits = append(capturedLimits, lim)
			}
			switch {
			case strings.Contains(cypher, "MATCH (wi:WorkloadInstance)-[:USES]->(n:CloudResource)"):
				return []map[string]any{
					{"uid": "uid-1", "repo_id": "repository:z-app"},
					{"uid": "uid-1", "repo_id": "repository:a-app"},
					{"uid": "uid-1", "repo_id": "repository:m-app"},
				}, nil
			case strings.Contains(cypher, "MATCH (s:TerraformStateResource)"):
				return []map[string]any{
					{"address": "aws_s3_bucket.cfg", "repo_id": "repository:z-cfg"},
					{"address": "aws_s3_bucket.cfg", "repo_id": "repository:b-cfg"},
				}, nil
			case strings.Contains(cypher, "MATCH (c:TerraformResource)-[:MATCHES_STATE]->(s:TerraformStateResource)"):
				return []map[string]any{
					{"address": "aws_s3_bucket.edge", "repo_id": "repository:z-edge"},
					{"address": "aws_s3_bucket.edge", "repo_id": "repository:c-edge"},
				}, nil
			default:
				return nil, nil
			}
		}}

		results := []CloudResourceRow{
			{ID: "uid-1"},
			{ID: "uid-2", TerraformStateAddress: "aws_s3_bucket.cfg"},
			{ID: "uid-3", TerraformStateAddress: "aws_s3_bucket.edge"},
		}
		if err := hydrateCloudResourceGraphOwnership(
			context.Background(),
			graph,
			results,
			querycontract.RepositoryAccessFilter{AllScopes: true},
		); err != nil {
			t.Fatalf("hydrateCloudResourceGraphOwnership: %v", err)
		}

		if got := results[0].OwningRepoID; got != "repository:a-app" {
			t.Fatalf("uid-1 OwningRepoID = %q, want repository:a-app", got)
		}
		if got := results[1].OwningRepoID; got != "repository:b-cfg" {
			t.Fatalf("uid-2 OwningRepoID = %q, want repository:b-cfg", got)
		}
		if got := results[2].OwningRepoID; got != "repository:c-edge" {
			t.Fatalf("uid-3 OwningRepoID = %q, want repository:c-edge", got)
		}

		if len(capturedCypher) != 3 {
			t.Fatalf("capturedCypher len = %d, want 3", len(capturedCypher))
		}
		wantSubs := []struct {
			idx     int
			minExpr string
			orderBy string
			limit   int
		}{
			{0, "min(wi.repo_id)", "ORDER BY uid", 3},
			{1, "min(s.config_repo_id)", "ORDER BY address", 2},
			{2, "min(c.repo_id)", "ORDER BY address", 1},
		}
		for _, want := range wantSubs {
			q := capturedCypher[want.idx]
			if !strings.Contains(q, want.minExpr) || !strings.Contains(q, want.orderBy) {
				t.Fatalf("query[%d] missing %q / %q:\n%s", want.idx, want.minExpr, want.orderBy, q)
			}
			if capturedLimits[want.idx] != want.limit {
				t.Fatalf("query[%d] limit = %d, want exact %d (no len*4 shared-limit starvation)", want.idx, capturedLimits[want.idx], want.limit)
			}
		}
	})

	t.Run("one uid with >4 edges cannot starve another uid under aggregated LIMIT", func(t *testing.T) {
		t.Parallel()

		// Simulate a graph evaluator that executes per-uid min() + ORDER BY + LIMIT when
		// present in Cypher, or truncates raw rows at LIMIT otherwise (demonstrating the old bug).
		rawEdges := []struct{ uid, repo string }{
			{"uid-busy", "repository:repo-06"},
			{"uid-busy", "repository:repo-05"},
			{"uid-busy", "repository:repo-04"},
			{"uid-busy", "repository:repo-03"},
			{"uid-busy", "repository:repo-02"},
			{"uid-busy", "repository:repo-01"},
			{"uid-busy", "repository:repo-07"},
			{"uid-busy", "repository:repo-08"},
			{"uid-busy", "repository:repo-09"},
			{"uid-other", "repository:repo-other"},
		}
		graph := &routingCloudGraphQuery{runFn: func(cypher string, params map[string]any) ([]map[string]any, error) {
			limit := params["limit"].(int)
			if strings.Contains(cypher, "min(wi.repo_id)") && strings.Contains(cypher, "ORDER BY uid") {
				minByUID := map[string]string{}
				for _, e := range rawEdges {
					if cur, ok := minByUID[e.uid]; !ok || e.repo < cur {
						minByUID[e.uid] = e.repo
					}
				}
				var out []map[string]any
				for _, uid := range []string{"uid-busy", "uid-other"} {
					if repo, ok := minByUID[uid]; ok {
						out = append(out, map[string]any{"uid": uid, "repo_id": repo})
					}
				}
				if len(out) > limit {
					out = out[:limit]
				}
				return out, nil
			}
			// Legacy unaggregated Cypher: LIMIT applies to raw edge rows, starving uid-other!
			var out []map[string]any
			for _, e := range rawEdges {
				out = append(out, map[string]any{"uid": e.uid, "repo_id": e.repo})
				if len(out) >= limit {
					break
				}
			}
			return out, nil
		}}

		results := []CloudResourceRow{
			{ID: "uid-busy"},
			{ID: "uid-other"},
		}
		if err := hydrateCloudResourceGraphOwnership(
			context.Background(),
			graph,
			results,
			querycontract.RepositoryAccessFilter{AllScopes: true},
		); err != nil {
			t.Fatalf("hydrateCloudResourceGraphOwnership: %v", err)
		}
		if results[0].OwningRepoID != "repository:repo-01" {
			t.Fatalf("uid-busy OwningRepoID = %q, want repository:repo-01", results[0].OwningRepoID)
		}
		if results[1].OwningRepoID != "repository:repo-other" {
			t.Fatalf("uid-other OwningRepoID = %q, want repository:repo-other (starved by uid-busy)", results[1].OwningRepoID)
		}
	})
}
