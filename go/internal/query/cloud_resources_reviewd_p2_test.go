// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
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

func TestCloudResourcesOwningRepoIDGraphParityAndFailClosed(t *testing.T) {
	t.Parallel()

	t.Run("list and summary include resource owned only via WorkloadInstance USES", func(t *testing.T) {
		t.Parallel()

		var calls []recordedSQLCall
		db := sql.OpenDB(&recordingSQLConnector{
			calls: &calls,
			respond: func(query string, _ []any) queuedSQLResult {
				switch {
				case strings.Contains(query, "FROM graph_node_owner AS owner") && strings.Contains(query, "WITH grouped AS"):
					return queuedSQLResult{cols: []string{"group_key", "group_count", "total_count"}, rows: [][]driver.Value{{"aws_ec2_instance", int64(1), int64(1)}}}
				case strings.Contains(query, "FROM graph_node_owner AS owner") && strings.Contains(query, "ORDER BY owner.winning_row->>'resource_type', owner.uid"):
					return queuedSQLResult{cols: []string{"uid", "resource_type"}, rows: [][]driver.Value{{"uid-uses-only", "aws_ec2_instance"}}}
				case strings.Contains(query, "COALESCE(owner.winning_row->>'source_fact_id'"):
					return queuedSQLResult{cols: []string{"uid", "resource_type", "source_fact_id", "arn", "owner_management_origin", "owner_owning_repo_id", "owner_state_address"}, rows: [][]driver.Value{{"uid-uses-only", "aws_ec2_instance", "src-1", "arn:aws:ec2:us-east-1:123456789012:instance/i-uses", "observed", "", ""}}}
				default:
					return queuedSQLResult{}
				}
			},
		})
		t.Cleanup(func() { _ = db.Close() })

		var ownershipCyphers []string
		graph := &routingCloudGraphQuery{runFn: func(cypher string, params map[string]any) ([]map[string]any, error) {
			switch {
			case strings.Contains(cypher, "MATCH (wi:WorkloadInstance {repo_id: $repo_id})-[:USES]->(n:CloudResource)"):
				ownershipCyphers = append(ownershipCyphers, cypher)
				if got := params["repo_id"]; got != "repository:app-uses" {
					t.Fatalf("repo_id param = %v, want repository:app-uses", got)
				}
				if got, ok := params["limit"].(int); !ok || got != cloudResourceGraphOwnershipCap+1 {
					t.Fatalf("limit param = %#v, want %d", params["limit"], cloudResourceGraphOwnershipCap+1)
				}
				return []map[string]any{{"uid": "uid-uses-only"}}, nil
			case strings.Contains(cypher, "MATCH (wi:WorkloadInstance)-[:USES]->(n:CloudResource)"):
				return []map[string]any{{"uid": "uid-uses-only", "repo_id": "repository:app-uses"}}, nil
			case strings.Contains(cypher, "WHERE n.uid IN $uids"):
				return []map[string]any{cloudRow("uid-uses-only", "aws_ec2_instance", "app-uses-ec2")}, nil
			default:
				return nil, nil
			}
		}}
		mux := newPagedCloudHandler(graph, NewPostgresCloudResourceListStore(db))
		authCtx := ContextWithAuthContext(context.Background(), AuthContext{
			Mode:                 AuthModeScoped,
			TenantID:             "tenant-uses",
			AllowedRepositoryIDs: []string{"repository:app-uses"},
		})

		listRec := httptest.NewRecorder()
		mux.ServeHTTP(listRec, httptest.NewRequest(http.MethodGet, "/api/v0/cloud/resources?owning_repo_id=repository:app-uses&limit=10", nil).WithContext(authCtx))
		if listRec.Code != http.StatusOK {
			t.Fatalf("list status = %d, want 200; body = %s", listRec.Code, listRec.Body.String())
		}
		listBody := decodeCloudBody(t, listRec)
		resources := listBody["resources"].([]any)
		if len(resources) != 1 || resources[0].(map[string]any)["id"] != "uid-uses-only" {
			t.Fatalf("list resources = %#v, want [uid-uses-only]", resources)
		}
		if truncated, _ := listBody["truncated"].(bool); truncated {
			t.Fatalf("list truncated = true, want false")
		}
		sumRec := httptest.NewRecorder()
		mux.ServeHTTP(sumRec, httptest.NewRequest(http.MethodGet, "/api/v0/cloud/resources/summary?owning_repo_id=repository:app-uses&group_by=resource_type&limit=10", nil).WithContext(authCtx))
		if sumRec.Code != http.StatusOK {
			t.Fatalf("summary status = %d, want 200; body = %s", sumRec.Code, sumRec.Body.String())
		}
		sumBody := decodeCloudBody(t, sumRec)
		if got := int(sumBody["total"].(float64)); got != 1 {
			t.Fatalf("summary total = %d, want 1", got)
		}
		if got, ok := sumBody["truncated"].(bool); ok && got {
			t.Fatalf("summary truncated = true, want false")
		}
		if len(ownershipCyphers) != 2 {
			t.Fatalf("ownershipCyphers count = %d, want 2 (list + summary)", len(ownershipCyphers))
		}
		var sawListOwnerUID, sawSummaryOwnerUID bool
		for _, c := range calls {
			if !strings.Contains(c.query, "owner.uid = ANY(") {
				continue
			}
			for _, a := range c.args {
				if ss, ok := a.([]string); ok && slices.Contains(ss, "uid-uses-only") {
					if strings.Contains(c.query, "WITH grouped AS") {
						sawSummaryOwnerUID = true
					} else {
						sawListOwnerUID = true
					}
				}
			}
		}
		if !sawListOwnerUID || !sawSummaryOwnerUID {
			t.Fatalf("Postgres queries missing graph-derived uid-uses-only (list=%t, summary=%t)", sawListOwnerUID, sawSummaryOwnerUID)
		}
	})

	t.Run("ungranted and empty grants fail closed with zero Neo4j and Postgres calls", func(t *testing.T) {
		t.Parallel()

		var sqlCalls, graphCalls int
		db := sql.OpenDB(&recordingSQLConnector{
			calls:   new([]recordedSQLCall),
			respond: func(string, []any) queuedSQLResult { sqlCalls++; return queuedSQLResult{} },
		})
		t.Cleanup(func() { _ = db.Close() })
		graph := &routingCloudGraphQuery{runFn: func(string, map[string]any) ([]map[string]any, error) {
			graphCalls++
			return nil, nil
		}}
		mux := newPagedCloudHandler(graph, NewPostgresCloudResourceListStore(db))

		cases := []AuthContext{
			{Mode: AuthModeScoped, TenantID: "t-empty"},
			{Mode: AuthModeScoped, TenantID: "t-other", AllowedRepositoryIDs: []string{"repository:other"}, AllowedScopeIDs: []string{"aws:scope"}},
			{Mode: AuthModeScoped, TenantID: "t-cloud-only", AllowedScopeIDs: []string{"aws:scope"}},
		}
		for _, authCtx := range cases {
			for _, path := range []string{
				"/api/v0/cloud/resources?owning_repo_id=repository:secret&limit=10",
				"/api/v0/cloud/resources/summary?owning_repo_id=repository:secret&limit=10",
			} {
				req := httptest.NewRequest(http.MethodGet, path, nil).WithContext(ContextWithAuthContext(context.Background(), authCtx))
				rec := httptest.NewRecorder()
				mux.ServeHTTP(rec, req)
				if rec.Code != http.StatusOK {
					t.Fatalf("%s status = %d, want 200", path, rec.Code)
				}
				if count, _ := decodeCloudBody(t, rec)["count"].(float64); count != 0 {
					t.Fatalf("%s count = %v, want 0", path, count)
				}
			}
		}
		if graphCalls != 0 || sqlCalls != 0 {
			t.Fatalf("ungranted/empty grants touched backends: graphCalls=%d sqlCalls=%d", graphCalls, sqlCalls)
		}
	})

	t.Run("graph truncation propagates to list and summary truncated=true", func(t *testing.T) {
		t.Parallel()

		var calls []recordedSQLCall
		db := sql.OpenDB(&recordingSQLConnector{
			calls: &calls,
			respond: func(query string, _ []any) queuedSQLResult {
				switch {
				case strings.Contains(query, "WITH grouped AS"):
					return queuedSQLResult{cols: []string{"group_key", "group_count", "total_count"}, rows: [][]driver.Value{{"aws_ec2_instance", int64(1), int64(1)}}}
				case strings.Contains(query, "ORDER BY owner.winning_row->>'resource_type', owner.uid"):
					return queuedSQLResult{cols: []string{"uid", "resource_type"}, rows: [][]driver.Value{{"uid-0000", "aws_ec2_instance"}}}
				case strings.Contains(query, "COALESCE(owner.winning_row->>'source_fact_id'"):
					return queuedSQLResult{cols: []string{"uid", "resource_type", "source_fact_id", "arn", "owner_management_origin", "owner_owning_repo_id", "owner_state_address"}, rows: [][]driver.Value{{"uid-0000", "aws_ec2_instance", "src-0", "arn:aws:ec2:us-east-1:123:instance/i-0", "observed", "", ""}}}
				default:
					return queuedSQLResult{}
				}
			},
		})
		t.Cleanup(func() { _ = db.Close() })

		graph := &routingCloudGraphQuery{runFn: func(cypher string, params map[string]any) ([]map[string]any, error) {
			if strings.Contains(cypher, "MATCH (wi:WorkloadInstance {repo_id: $repo_id})-[:USES]->(n:CloudResource)") {
				limit := params["limit"].(int)
				out := make([]map[string]any, 0, limit)
				for i := range limit {
					out = append(out, map[string]any{"uid": fmt.Sprintf("uid-%04d", i)})
				}
				return out, nil
			}
			if strings.Contains(cypher, "WHERE n.uid IN $uids") {
				return []map[string]any{cloudRow("uid-0000", "aws_ec2_instance", "box-0")}, nil
			}
			return nil, nil
		}}
		mux := newPagedCloudHandler(graph, NewPostgresCloudResourceListStore(db))

		listRec := httptest.NewRecorder()
		mux.ServeHTTP(listRec, httptest.NewRequest(http.MethodGet, "/api/v0/cloud/resources?owning_repo_id=repository:big&limit=10", nil))
		if listRec.Code != http.StatusOK {
			t.Fatalf("list status = %d, want 200; body = %s", listRec.Code, listRec.Body.String())
		}
		if truncated, _ := decodeCloudBody(t, listRec)["truncated"].(bool); !truncated {
			t.Fatalf("list truncated = false, want true when graph ownership hits cap")
		}

		sumRec := httptest.NewRecorder()
		mux.ServeHTTP(sumRec, httptest.NewRequest(http.MethodGet, "/api/v0/cloud/resources/summary?owning_repo_id=repository:big&limit=10", nil))
		if sumRec.Code != http.StatusOK {
			t.Fatalf("summary status = %d, want 200; body = %s", sumRec.Code, sumRec.Body.String())
		}
		if truncated, _ := decodeCloudBody(t, sumRec)["truncated"].(bool); !truncated {
			t.Fatalf("summary truncated = false, want true when graph ownership hits cap")
		}
		var sawCappedList bool
		for _, c := range calls {
			if strings.Contains(c.query, "owner.uid = ANY(") {
				for _, a := range c.args {
					if ss, ok := a.([]string); ok && len(ss) == cloudResourceGraphOwnershipCap {
						sawCappedList = true
					}
				}
			}
		}
		if !sawCappedList {
			t.Fatalf("expected Postgres query to receive capped %d UIDs", cloudResourceGraphOwnershipCap)
		}
	})

	t.Run("graph error fails closed before querying Postgres", func(t *testing.T) {
		t.Parallel()

		var calls []recordedSQLCall
		db := sql.OpenDB(&recordingSQLConnector{calls: &calls})
		t.Cleanup(func() { _ = db.Close() })
		graph := &routingCloudGraphQuery{runFn: func(string, map[string]any) ([]map[string]any, error) {
			return nil, errors.New("neo4j unavailable")
		}}
		mux := newPagedCloudHandler(graph, NewPostgresCloudResourceListStore(db))

		for _, path := range []string{
			"/api/v0/cloud/resources?owning_repo_id=repository:app&limit=10",
			"/api/v0/cloud/resources/summary?owning_repo_id=repository:app&limit=10",
		} {
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
			if rec.Code < 500 {
				t.Fatalf("%s status = %d, want 5xx on graph error", path, rec.Code)
			}
		}
		if len(calls) != 0 {
			t.Fatalf("Postgres was queried on graph error: %d calls", len(calls))
		}
	})
}
