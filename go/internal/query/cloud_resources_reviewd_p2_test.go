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
				case strings.Contains(query, "FROM graph_node_owner AS owner") && strings.Contains(query, "AS owner_origin"):
					return queuedSQLResult{cols: []string{"uid", "resource_type", "owner_origin", "group_key"}, rows: [][]driver.Value{{"uid-uses-only", "aws_ec2_instance", "observed", "aws_ec2_instance"}}}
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
					if strings.Contains(c.query, "AS owner_origin") {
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
				case strings.Contains(query, "AS owner_origin"):
					return queuedSQLResult{cols: []string{"uid", "resource_type", "owner_origin", "group_key"}, rows: [][]driver.Value{{"uid-0000", "aws_ec2_instance", "observed", "aws_ec2_instance"}}}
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

	t.Run("canonical owning_repo_id consistency under multi-USES and ledger-owned rows", func(t *testing.T) {
		t.Parallel()

		// Simulate a graph where uid-shared is used by BOTH repository:a and repository:b,
		// so its canonical WorkloadInstance owner (min(wi.repo_id)) is repository:a.
		// Also simulate uid-ledger-owned which has a USES edge from repository:b,
		// while the Postgres owner ledger already records owning_repo_id = repository:a.
		usesEdges := map[string][]string{
			"uid-shared":       {"repository:a", "repository:b"},
			"uid-ledger-owned": {"repository:b"},
		}
		evalGraphUsesOwner := func(cypher string, params map[string]any) []map[string]any {
			repoID := params["repo_id"].(string)
			excludesSmaller := strings.Contains(cypher, "OPTIONAL MATCH (other:WorkloadInstance)-[:USES]->(n)") &&
				strings.Contains(cypher, "other.repo_id < $repo_id") &&
				strings.Contains(cypher, "WHERE other IS NULL")
			var out []map[string]any
			for _, uid := range []string{"uid-ledger-owned", "uid-shared"} {
				repos := usesEdges[uid]
				if !slices.Contains(repos, repoID) {
					continue
				}
				if excludesSmaller {
					hasSmaller := false
					for _, r := range repos {
						if r != "" && r < repoID {
							hasSmaller = true
							break
						}
					}
					if hasSmaller {
						continue
					}
				}
				out = append(out, map[string]any{"uid": uid})
			}
			return out
		}

		// Unit-level SQL check: ExtraOwningRepoUIDs must be gated on empty or matching ledger owning_repo_id.
		listSQL, _ := buildCloudResourceIdentityListQueryWithMatches(CloudResourceListPageFilter{
			OwningRepoID:        "repository:b",
			ExtraOwningRepoUIDs: []string{"uid-ledger-owned"},
			Limit:               10,
			AllScopes:           true,
		}, cloudResourceFactMatches{})
		if !strings.Contains(listSQL, "COALESCE(owner.winning_row->>'owning_repo_id', '') = '' OR owner.winning_row->>'owning_repo_id' =") {
			t.Fatalf("ExtraOwningRepoUIDs SQL missing ledger owning_repo_id guard:\n%s", listSQL)
		}

		type ledgerRow struct {
			uid          string
			resourceType string
			ledgerOwner  string
		}
		ledger := []ledgerRow{
			{uid: "uid-shared", resourceType: "aws_ec2_instance", ledgerOwner: ""},
			{uid: "uid-ledger-owned", resourceType: "aws_ec2_instance", ledgerOwner: "repository:a"},
		}
		matchingLedger := func(query string, args []any) []ledgerRow {
			var repoID string
			var extraUIDs []string
			for _, a := range args {
				if s, ok := a.(string); ok && strings.HasPrefix(s, "repository:") {
					repoID = s
				}
				if ss, ok := a.([]string); ok {
					extraUIDs = append(extraUIDs, ss...)
				}
			}
			hasLedgerGuard := strings.Contains(query, "COALESCE(owner.winning_row->>'owning_repo_id', '') = ''")
			var out []ledgerRow
			for _, row := range ledger {
				if row.ledgerOwner == repoID {
					out = append(out, row)
					continue
				}
				if slices.Contains(extraUIDs, row.uid) {
					if !hasLedgerGuard || row.ledgerOwner == "" || row.ledgerOwner == repoID {
						out = append(out, row)
					}
				}
			}
			return out
		}

		var sqlCalls []recordedSQLCall
		db := sql.OpenDB(&recordingSQLConnector{
			calls: &sqlCalls,
			respond: func(query string, args []any) queuedSQLResult {
				switch {
				case strings.Contains(query, "FROM graph_node_owner AS owner") && strings.Contains(query, "AS owner_origin"):
					rows := matchingLedger(query, args)
					vals := make([][]driver.Value, 0, len(rows))
					for _, r := range rows {
						vals = append(vals, []driver.Value{r.uid, r.resourceType, "observed", r.resourceType})
					}
					return queuedSQLResult{cols: []string{"uid", "resource_type", "owner_origin", "group_key"}, rows: vals}
				case strings.Contains(query, "FROM graph_node_owner AS owner") && strings.Contains(query, "ORDER BY owner.winning_row->>'resource_type', owner.uid"):
					rows := matchingLedger(query, args)
					vals := make([][]driver.Value, 0, len(rows))
					for _, r := range rows {
						vals = append(vals, []driver.Value{r.uid, r.resourceType})
					}
					return queuedSQLResult{cols: []string{"uid", "resource_type"}, rows: vals}
				case strings.Contains(query, "COALESCE(owner.winning_row->>'source_fact_id'"):
					var wantUIDs []string
					for _, a := range args {
						if ss, ok := a.([]string); ok {
							wantUIDs = ss
						}
					}
					var vals [][]driver.Value
					for _, r := range ledger {
						if slices.Contains(wantUIDs, r.uid) {
							vals = append(vals, []driver.Value{r.uid, r.resourceType, "src-" + r.uid, "arn:aws:ec2:us-east-1:123:instance/" + r.uid, "observed", r.ledgerOwner, ""})
						}
					}
					return queuedSQLResult{
						cols: []string{"uid", "resource_type", "source_fact_id", "arn", "owner_management_origin", "owner_owning_repo_id", "owner_state_address"},
						rows: vals,
					}
				default:
					return queuedSQLResult{}
				}
			},
		})
		t.Cleanup(func() { _ = db.Close() })

		var capturedOwnershipCyphers []string
		graph := &routingCloudGraphQuery{runFn: func(cypher string, params map[string]any) ([]map[string]any, error) {
			switch {
			case strings.Contains(cypher, "MATCH (wi:WorkloadInstance {repo_id: $repo_id})-[:USES]->(n:CloudResource)"):
				capturedOwnershipCyphers = append(capturedOwnershipCyphers, cypher)
				return evalGraphUsesOwner(cypher, params), nil
			case strings.Contains(cypher, "MATCH (wi:WorkloadInstance)-[:USES]->(n:CloudResource)"):
				uids := params["uids"].([]string)
				var out []map[string]any
				for _, uid := range uids {
					repos := usesEdges[uid]
					if len(repos) == 0 {
						continue
					}
					minRepo := repos[0]
					for _, r := range repos[1:] {
						if r < minRepo {
							minRepo = r
						}
					}
					out = append(out, map[string]any{"uid": uid, "repo_id": minRepo})
				}
				return out, nil
			case strings.Contains(cypher, "WHERE n.uid IN $uids"):
				uids := params["uids"].([]string)
				var out []map[string]any
				for _, uid := range uids {
					row := cloudRow(uid, "aws_ec2_instance", "name-"+uid)
					for _, lr := range ledger {
						if lr.uid == uid && lr.ledgerOwner != "" {
							row["owning_repo_id"] = lr.ledgerOwner
						}
					}
					out = append(out, row)
				}
				return out, nil
			default:
				return nil, nil
			}
		}}
		mux := newPagedCloudHandler(graph, NewPostgresCloudResourceListStore(db))

		// owning_repo_id=repository:a must return both uid-ledger-owned and uid-shared with owning_repo_id == "repository:a".
		recA := httptest.NewRecorder()
		mux.ServeHTTP(recA, httptest.NewRequest(http.MethodGet, "/api/v0/cloud/resources?owning_repo_id=repository:a&limit=10", nil))
		if recA.Code != http.StatusOK {
			t.Fatalf("list(repository:a) status = %d, want 200; body = %s", recA.Code, recA.Body.String())
		}
		resA := decodeCloudBody(t, recA)["resources"].([]any)
		if len(resA) != 2 {
			t.Fatalf("list(repository:a) len = %d, want 2: %#v", len(resA), resA)
		}
		for _, item := range resA {
			m := item.(map[string]any)
			if got := m["owning_repo_id"]; got != "repository:a" {
				t.Fatalf("list(repository:a) row %v owning_repo_id = %v, want repository:a", m["id"], got)
			}
		}

		// owning_repo_id=repository:b must NOT return uid-shared (canonical min USES owner is repository:a)
		// and must NOT return uid-ledger-owned (ledger owner is repository:a).
		recB := httptest.NewRecorder()
		mux.ServeHTTP(recB, httptest.NewRequest(http.MethodGet, "/api/v0/cloud/resources?owning_repo_id=repository:b&limit=10", nil))
		if recB.Code != http.StatusOK {
			t.Fatalf("list(repository:b) status = %d, want 200; body = %s", recB.Code, recB.Body.String())
		}
		resB := decodeCloudBody(t, recB)["resources"].([]any)
		if len(resB) != 0 {
			t.Fatalf("list(repository:b) returned %#v, want empty (canonical owner is repository:a)", resB)
		}

		sumB := httptest.NewRecorder()
		mux.ServeHTTP(sumB, httptest.NewRequest(http.MethodGet, "/api/v0/cloud/resources/summary?owning_repo_id=repository:b&group_by=resource_type&limit=10", nil))
		if sumB.Code != http.StatusOK {
			t.Fatalf("summary(repository:b) status = %d, want 200; body = %s", sumB.Code, sumB.Body.String())
		}
		if got := int(decodeCloudBody(t, sumB)["total"].(float64)); got != 0 {
			t.Fatalf("summary(repository:b) total = %d, want 0", got)
		}

		for _, c := range capturedOwnershipCyphers {
			if strings.Contains(c, "COUNT {") {
				t.Fatalf("ownership Cypher must not use COUNT { ... }:\n%s", c)
			}
			if !strings.Contains(c, "OPTIONAL MATCH (other:WorkloadInstance)-[:USES]->(n)") || !strings.Contains(c, "WHERE other IS NULL") {
				t.Fatalf("ownership Cypher missing OPTIONAL MATCH exclusion:\n%s", c)
			}
		}

		// Handler post-hydration guard: even if Postgres returns a row whose hydrated
		// canonical OwningRepoID resolves to repository:a (e.g. from graph node property
		// or enrichment), listCloudResources must not emit it under owning_repo_id=repository:b.
		mismatchDB := sql.OpenDB(&recordingSQLConnector{
			calls: new([]recordedSQLCall),
			respond: func(query string, _ []any) queuedSQLResult {
				switch {
				case strings.Contains(query, "ORDER BY owner.winning_row->>'resource_type', owner.uid"):
					return queuedSQLResult{cols: []string{"uid", "resource_type"}, rows: [][]driver.Value{{"uid-mismatch", "aws_ec2_instance"}}}
				case strings.Contains(query, "COALESCE(owner.winning_row->>'source_fact_id'"):
					return queuedSQLResult{
						cols: []string{"uid", "resource_type", "source_fact_id", "arn", "owner_management_origin", "owner_owning_repo_id", "owner_state_address"},
						rows: [][]driver.Value{{"uid-mismatch", "aws_ec2_instance", "src-m", "arn:aws:ec2:us-east-1:123:instance/m", "observed", "", ""}},
					}
				default:
					return queuedSQLResult{}
				}
			},
		})
		t.Cleanup(func() { _ = mismatchDB.Close() })
		mismatchGraph := &routingCloudGraphQuery{runFn: func(cypher string, _ map[string]any) ([]map[string]any, error) {
			if strings.Contains(cypher, "WHERE n.uid IN $uids") {
				row := cloudRow("uid-mismatch", "aws_ec2_instance", "mismatch-box")
				row["owning_repo_id"] = "repository:a"
				return []map[string]any{row}, nil
			}
			return nil, nil
		}}
		mismatchMux := newPagedCloudHandler(mismatchGraph, NewPostgresCloudResourceListStore(mismatchDB))
		recMismatch := httptest.NewRecorder()
		mismatchMux.ServeHTTP(recMismatch, httptest.NewRequest(http.MethodGet, "/api/v0/cloud/resources?owning_repo_id=repository:b&limit=10", nil))
		if recMismatch.Code != http.StatusOK {
			t.Fatalf("mismatch list status = %d, want 200; body = %s", recMismatch.Code, recMismatch.Body.String())
		}
		if resMismatch := decodeCloudBody(t, recMismatch)["resources"].([]any); len(resMismatch) != 0 {
			t.Fatalf("post-hydration guard failed: owning_repo_id=repository:b returned %#v", resMismatch)
		}
	})
}

func TestCloudResourcesOwningRepoIDScopedTokenParityNoCrossTenantOracle(t *testing.T) {
	t.Parallel()

	// uid-shared has WorkloadInstance USES edges from both repository:a (ungranted)
	// and repository:b (granted). A token granted only ["repository:b"] + a cloud
	// scope must scope the OPTIONAL MATCH exclusion to $allowed_repo_ids so
	// repository:a neither hides uid-shared nor acts as a cross-tenant oracle,
	// matching hydrateCloudResourceGraphOwnership's min(wi.repo_id) over granted repos.
	usesEdges := map[string][]string{
		"uid-shared": {"repository:a", "repository:b"},
	}
	hasSharedUIDArg := func(args []any) bool {
		for _, a := range args {
			if ss, ok := a.([]string); ok && slices.Contains(ss, "uid-shared") {
				return true
			}
		}
		return false
	}
	db := sql.OpenDB(&recordingSQLConnector{
		calls: new([]recordedSQLCall),
		respond: func(query string, args []any) queuedSQLResult {
			switch {
			case strings.Contains(query, "FROM graph_node_owner AS owner") && strings.Contains(query, "AS owner_origin"):
				if !hasSharedUIDArg(args) {
					return queuedSQLResult{cols: []string{"uid", "resource_type", "owner_origin", "group_key"}}
				}
				return queuedSQLResult{
					cols: []string{"uid", "resource_type", "owner_origin", "group_key"},
					rows: [][]driver.Value{{"uid-shared", "aws_ec2_instance", "observed", "aws_ec2_instance"}},
				}
			case strings.Contains(query, "FROM graph_node_owner AS owner") && strings.Contains(query, "ORDER BY owner.winning_row->>'resource_type', owner.uid"):
				if !hasSharedUIDArg(args) {
					return queuedSQLResult{cols: []string{"uid", "resource_type"}}
				}
				return queuedSQLResult{
					cols: []string{"uid", "resource_type"},
					rows: [][]driver.Value{{"uid-shared", "aws_ec2_instance"}},
				}
			case strings.Contains(query, "COALESCE(owner.winning_row->>'source_fact_id'"):
				return queuedSQLResult{
					cols: []string{"uid", "resource_type", "source_fact_id", "arn", "owner_management_origin", "owner_owning_repo_id", "owner_state_address"},
					rows: [][]driver.Value{{"uid-shared", "aws_ec2_instance", "src-shared", "arn:aws:ec2:us-east-1:123456789012:instance/i-shared", "observed", "", ""}},
				}
			default:
				return queuedSQLResult{}
			}
		},
	})
	t.Cleanup(func() { _ = db.Close() })

	type capturedOwnershipCall struct {
		cypher string
		params map[string]any
	}
	var ownershipCalls []capturedOwnershipCall
	graph := &routingCloudGraphQuery{runFn: func(cypher string, params map[string]any) ([]map[string]any, error) {
		switch {
		case strings.Contains(cypher, "MATCH (wi:WorkloadInstance {repo_id: $repo_id})-[:USES]->(n:CloudResource)"):
			ownershipCalls = append(ownershipCalls, capturedOwnershipCall{cypher: cypher, params: params})
			repoID := params["repo_id"].(string)
			scoped := strings.Contains(cypher, "other.repo_id IN $allowed_repo_ids")
			allowed, _ := params["allowed_repo_ids"].([]string)
			var out []map[string]any
			for uid, repos := range usesEdges {
				if !slices.Contains(repos, repoID) {
					continue
				}
				hasSmaller := false
				for _, r := range repos {
					if scoped && !slices.Contains(allowed, r) {
						continue
					}
					if r != "" && r < repoID {
						hasSmaller = true
						break
					}
				}
				if !hasSmaller {
					out = append(out, map[string]any{"uid": uid})
				}
			}
			return out, nil
		case strings.Contains(cypher, "MATCH (wi:WorkloadInstance)-[:USES]->(n:CloudResource)"):
			allowed, _ := params["allowed_repo_ids"].([]string)
			var out []map[string]any
			for _, uid := range params["uids"].([]string) {
				var minRepo string
				for _, r := range usesEdges[uid] {
					if len(allowed) > 0 && !slices.Contains(allowed, r) {
						continue
					}
					if minRepo == "" || r < minRepo {
						minRepo = r
					}
				}
				if minRepo != "" {
					out = append(out, map[string]any{"uid": uid, "repo_id": minRepo})
				}
			}
			return out, nil
		case strings.Contains(cypher, "WHERE n.uid IN $uids"):
			return []map[string]any{cloudRow("uid-shared", "aws_ec2_instance", "shared-ec2")}, nil
		default:
			return nil, nil
		}
	}}

	mux := newPagedCloudHandler(graph, NewPostgresCloudResourceListStore(db))
	authCtx := ContextWithAuthContext(context.Background(), AuthContext{
		Mode:                 AuthModeScoped,
		TenantID:             "tenant-b",
		AllowedRepositoryIDs: []string{"repository:b"},
		AllowedScopeIDs:      []string{"aws:acct-1"},
	})

	listRec := httptest.NewRecorder()
	mux.ServeHTTP(listRec, httptest.NewRequest(http.MethodGet, "/api/v0/cloud/resources?owning_repo_id=repository:b&limit=10", nil).WithContext(authCtx))
	if listRec.Code != http.StatusOK {
		t.Fatalf("list status = %d, want 200; body = %s", listRec.Code, listRec.Body.String())
	}
	listResources := decodeCloudBody(t, listRec)["resources"].([]any)
	if len(listResources) != 1 {
		t.Fatalf("list resources len = %d, want 1 (uid-shared visible under granted repository:b); body = %s", len(listResources), listRec.Body.String())
	}
	row := listResources[0].(map[string]any)
	if row["id"] != "uid-shared" || row["owning_repo_id"] != "repository:b" {
		t.Fatalf("list row = %#v, want id=uid-shared owning_repo_id=repository:b", row)
	}

	sumRec := httptest.NewRecorder()
	mux.ServeHTTP(sumRec, httptest.NewRequest(http.MethodGet, "/api/v0/cloud/resources/summary?owning_repo_id=repository:b&group_by=resource_type&limit=10", nil).WithContext(authCtx))
	if sumRec.Code != http.StatusOK {
		t.Fatalf("summary status = %d, want 200; body = %s", sumRec.Code, sumRec.Body.String())
	}
	if got := int(decodeCloudBody(t, sumRec)["total"].(float64)); got != 1 {
		t.Fatalf("summary total = %d, want 1", got)
	}

	if len(ownershipCalls) != 2 {
		t.Fatalf("ownershipCalls count = %d, want 2 (list + summary)", len(ownershipCalls))
	}
	for i, call := range ownershipCalls {
		if !strings.Contains(call.cypher, "other.repo_id IN $allowed_repo_ids") {
			t.Fatalf("ownershipCall[%d] missing scoped predicate other.repo_id IN $allowed_repo_ids:\n%s", i, call.cypher)
		}
		gotAllowed, ok := call.params["allowed_repo_ids"].([]string)
		if !ok || !slices.Equal(gotAllowed, []string{"repository:b"}) {
			t.Fatalf("ownershipCall[%d] allowed_repo_ids = %#v, want [repository:b]", i, call.params["allowed_repo_ids"])
		}
	}
}

func TestListCloudResourcesNextCursorUsesLastScannedIdentityOnPostHydrationDrop(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		owners    map[string]string
		wantCount int
	}{
		{
			name:      "all rows dropped on truncated page",
			owners:    map[string]string{"uid-1": "repository:a", "uid-2": "repository:a"},
			wantCount: 0,
		},
		{
			name:      "last row dropped on truncated page",
			owners:    map[string]string{"uid-1": "repository:b", "uid-2": "repository:a"},
			wantCount: 1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			db := sql.OpenDB(&recordingSQLConnector{
				calls: new([]recordedSQLCall),
				respond: func(query string, _ []any) queuedSQLResult {
					switch {
					case strings.Contains(query, "ORDER BY owner.winning_row->>'resource_type', owner.uid"):
						// limit=2 requests 3 identities (limit+1); returning 3 sets truncated=true
						// and trims identities to [uid-1, uid-2], so identities[len-1] is uid-2 / aws_s3_bucket.
						return queuedSQLResult{
							cols: []string{"uid", "resource_type"},
							rows: [][]driver.Value{
								{"uid-1", "aws_ec2_instance"},
								{"uid-2", "aws_s3_bucket"},
								{"uid-3", "aws_s3_bucket"},
							},
						}
					case strings.Contains(query, "COALESCE(owner.winning_row->>'source_fact_id'"):
						return queuedSQLResult{
							cols: []string{"uid", "resource_type", "source_fact_id", "arn", "owner_management_origin", "owner_owning_repo_id", "owner_state_address"},
							rows: [][]driver.Value{
								{"uid-1", "aws_ec2_instance", "src-1", "arn:aws:ec2:us-east-1:123:instance/1", "observed", "", ""},
								{"uid-2", "aws_s3_bucket", "src-2", "arn:aws:s3:::bucket-2", "observed", "", ""},
							},
						}
					default:
						return queuedSQLResult{}
					}
				},
			})
			t.Cleanup(func() { _ = db.Close() })

			graph := &routingCloudGraphQuery{runFn: func(cypher string, _ map[string]any) ([]map[string]any, error) {
				if strings.Contains(cypher, "WHERE n.uid IN $uids") {
					r1 := cloudRow("uid-1", "aws_ec2_instance", "ec2-1")
					r1["owning_repo_id"] = tc.owners["uid-1"]
					r2 := cloudRow("uid-2", "aws_s3_bucket", "bucket-2")
					r2["owning_repo_id"] = tc.owners["uid-2"]
					return []map[string]any{r1, r2}, nil
				}
				return nil, nil
			}}

			mux := newPagedCloudHandler(graph, NewPostgresCloudResourceListStore(db))
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v0/cloud/resources?owning_repo_id=repository:b&limit=2", nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
			}
			body := decodeCloudBody(t, rec)
			if got := int(body["count"].(float64)); got != tc.wantCount {
				t.Fatalf("count = %d, want %d; body = %s", got, tc.wantCount, rec.Body.String())
			}
			if truncated, _ := body["truncated"].(bool); !truncated {
				t.Fatalf("truncated = %v, want true", body["truncated"])
			}
			cursor, ok := body["next_cursor"].(map[string]any)
			if !ok {
				t.Fatalf("next_cursor missing on truncated page after post-hydration drop; body = %s", rec.Body.String())
			}
			if got, want := cursor["after_resource_type"], "aws_s3_bucket"; got != want {
				t.Fatalf("next_cursor.after_resource_type = %v, want %v", got, want)
			}
			if got, want := cursor["after_id"], "uid-2"; got != want {
				t.Fatalf("next_cursor.after_id = %v, want %v", got, want)
			}
		})
	}
}

func TestCloudResourcesListSummaryOwningRepoCanonicalParity(t *testing.T) {
	t.Parallel()

	type simResource struct {
		uid            string
		resourceType   string
		arn            string
		ownerOrigin    string
		ownerRepo      string
		identityOrigin string
		identityRepo   string
		driftRepo      string
		usesRepos      []string
	}
	resources := []simResource{
		{
			uid:            "uid-conflict",
			resourceType:   "aws_ec2_instance",
			arn:            "arn:aws:ec2:us-east-1:123456789012:instance/i-conflict",
			ownerOrigin:    "observed",
			identityOrigin: "applied",
			identityRepo:   "repository:a",
			driftRepo:      "repository:b",
		},
		{
			uid:          "uid-uses-only",
			resourceType: "aws_s3_bucket",
			arn:          "arn:aws:s3:::bucket-uses-only",
			ownerOrigin:  "observed",
			usesRepos:    []string{"repository:b"},
		},
		{
			uid:          "uid-uses-overridden",
			resourceType: "aws_s3_bucket",
			arn:          "arn:aws:s3:::bucket-uses-overridden",
			ownerOrigin:  "observed",
			identityRepo: "repository:a",
			usesRepos:    []string{"repository:b"},
		},
	}

	candidateRows := func(query string, args []any) []simResource {
		var repoID string
		var uidSets [][]string
		var originFilter string
		for _, a := range args {
			switch v := a.(type) {
			case string:
				if strings.HasPrefix(v, "repository:") {
					repoID = v
				} else if v == "applied" || v == "observed" || v == "declared" {
					originFilter = v
				}
			case []string:
				uidSets = append(uidSets, v)
			}
		}
		inAnySet := func(val string) bool {
			for _, set := range uidSets {
				if slices.Contains(set, val) {
					return true
				}
			}
			return false
		}
		hasOriginPred := strings.Contains(query, "owner.winning_row->>'management_origin' = ")
		isOverrideVerify := strings.Contains(query, "COALESCE(NULLIF(BTRIM(owner.winning_row->>'management_origin'), ''), '') <> ")
		var out []simResource
		for _, r := range resources {
			if isOverrideVerify && (len(uidSets) == 0 || !slices.Contains(uidSets[0], r.uid)) {
				continue
			}
			if hasOriginPred && originFilter != "" && r.ownerOrigin != originFilter {
				continue
			}
			if r.ownerRepo == repoID || inAnySet(r.uid) || inAnySet(r.arn) {
				out = append(out, r)
			}
		}
		return out
	}

	db := sql.OpenDB(&recordingSQLConnector{
		calls: new([]recordedSQLCall),
		respond: func(query string, args []any) queuedSQLResult {
			switch {
			case strings.Contains(query, "SELECT DISTINCT COALESCE(NULLIF(BTRIM(fact.payload->>'cloud_resource_uid')"):
				var repoID string
				for _, a := range args {
					if s, ok := a.(string); ok && strings.HasPrefix(s, "repository:") {
						repoID = s
						break
					}
				}
				var vals [][]driver.Value
				for _, r := range resources {
					if r.identityRepo == repoID {
						vals = append(vals, []driver.Value{r.uid, ""})
					}
					if r.driftRepo == repoID {
						vals = append(vals, []driver.Value{r.uid, r.arn})
					}
				}
				return queuedSQLResult{cols: []string{"uid", "arn"}, rows: vals}
			case strings.Contains(query, "fact.fact_kind = 'terraform_state_snapshot'"):
				return queuedSQLResult{cols: []string{"scope_id", "backend_kind", "locator_hash"}}
			case strings.Contains(query, "identity_facts AS ("):
				var wantUIDs []string
				for _, a := range args {
					if ss, ok := a.([]string); ok {
						wantUIDs = append(wantUIDs, ss...)
					}
				}
				var vals [][]driver.Value
				for _, r := range resources {
					if slices.Contains(wantUIDs, r.uid) && (r.identityRepo != "" || r.identityOrigin != "") {
						vals = append(vals, []driver.Value{"identity_fact", r.uid, r.identityOrigin, r.identityRepo, "", "", "", "", []byte("{}")})
					}
					if slices.Contains(wantUIDs, r.arn) && r.driftRepo != "" {
						vals = append(vals, []driver.Value{"drift_arn", r.arn, "", r.driftRepo, "", "", "", "", []byte("{}")})
					}
				}
				return queuedSQLResult{
					cols: []string{"row_kind", "match_key", "management_origin", "owning_repo_id", "terraform_state_address", "drift_config_scope_id", "state_backend_kind", "state_locator_hash", "attributes"},
					rows: vals,
				}
			case strings.Contains(query, "WITH batch_uids AS"):
				var vals [][]driver.Value
				for _, r := range resources {
					if r.identityOrigin != "" {
						vals = append(vals, []driver.Value{r.uid, r.identityOrigin})
					}
				}
				return queuedSQLResult{cols: []string{"uid", "origin"}, rows: vals}
			case strings.Contains(query, "SELECT DISTINCT ON (fact.payload->>'cloud_resource_uid')") &&
				strings.Contains(query, "BTRIM(fact.payload->>'management_origin')"):
				var wantUIDs []string
				for _, a := range args {
					if ss, ok := a.([]string); ok {
						wantUIDs = ss
					}
				}
				var vals [][]driver.Value
				for _, r := range resources {
					if r.identityOrigin != "" && slices.Contains(wantUIDs, r.uid) {
						vals = append(vals, []driver.Value{r.uid, r.identityOrigin})
					}
				}
				return queuedSQLResult{cols: []string{"uid", "origin"}, rows: vals}
			case strings.Contains(query, "FROM graph_node_owner AS owner") && strings.Contains(query, "WITH grouped AS"):
				matched := candidateRows(query, args)
				counts := map[string]int64{}
				var total int64
				for _, r := range matched {
					counts[r.resourceType]++
					total++
				}
				var vals [][]driver.Value
				for k, c := range counts {
					vals = append(vals, []driver.Value{k, c, total})
				}
				return queuedSQLResult{cols: []string{"group_key", "group_count", "total_count"}, rows: vals}
			case strings.Contains(query, "FROM graph_node_owner AS owner") && strings.Contains(query, "AS owner_origin"):
				matched := candidateRows(query, args)
				vals := make([][]driver.Value, 0, len(matched))
				for _, r := range matched {
					vals = append(vals, []driver.Value{r.uid, r.resourceType, r.ownerOrigin, r.resourceType})
				}
				return queuedSQLResult{cols: []string{"uid", "resource_type", "owner_origin", "group_key"}, rows: vals}
			case strings.Contains(query, "FROM graph_node_owner AS owner") && strings.Contains(query, "ORDER BY owner.winning_row->>'resource_type', owner.uid"):
				matched := candidateRows(query, args)
				vals := make([][]driver.Value, 0, len(matched))
				for _, r := range matched {
					vals = append(vals, []driver.Value{r.uid, r.resourceType})
				}
				return queuedSQLResult{cols: []string{"uid", "resource_type"}, rows: vals}
			case strings.Contains(query, "COALESCE(owner.winning_row->>'source_fact_id'"):
				var wantUIDs []string
				for _, a := range args {
					if ss, ok := a.([]string); ok {
						wantUIDs = ss
					}
				}
				var vals [][]driver.Value
				for _, r := range resources {
					if slices.Contains(wantUIDs, r.uid) {
						vals = append(vals, []driver.Value{r.uid, r.resourceType, "src-" + r.uid, r.arn, r.ownerOrigin, r.ownerRepo, ""})
					}
				}
				return queuedSQLResult{
					cols: []string{"uid", "resource_type", "source_fact_id", "arn", "owner_management_origin", "owner_owning_repo_id", "owner_state_address"},
					rows: vals,
				}
			default:
				return queuedSQLResult{}
			}
		},
	})
	t.Cleanup(func() { _ = db.Close() })

	graph := &routingCloudGraphQuery{runFn: func(cypher string, params map[string]any) ([]map[string]any, error) {
		switch {
		case strings.Contains(cypher, "MATCH (wi:WorkloadInstance {repo_id: $repo_id})-[:USES]->(n:CloudResource)"):
			repoID := params["repo_id"].(string)
			var out []map[string]any
			for _, r := range resources {
				if slices.Contains(r.usesRepos, repoID) {
					out = append(out, map[string]any{"uid": r.uid})
				}
			}
			return out, nil
		case strings.Contains(cypher, "MATCH (wi:WorkloadInstance)-[:USES]->(n:CloudResource)"):
			uids := params["uids"].([]string)
			var out []map[string]any
			for _, r := range resources {
				if slices.Contains(uids, r.uid) && len(r.usesRepos) > 0 {
					out = append(out, map[string]any{"uid": r.uid, "repo_id": r.usesRepos[0]})
				}
			}
			return out, nil
		case strings.Contains(cypher, "WHERE n.uid IN $uids"):
			uids := params["uids"].([]string)
			var out []map[string]any
			for _, r := range resources {
				if slices.Contains(uids, r.uid) {
					row := cloudRow(r.uid, r.resourceType, "name-"+r.uid)
					row["arn"] = r.arn
					row["management_origin"] = r.ownerOrigin
					out = append(out, row)
				}
			}
			return out, nil
		default:
			return nil, nil
		}
	}}

	mux := newPagedCloudHandler(graph, NewPostgresCloudResourceListStore(db))

	cases := []struct {
		name    string
		query   string
		wantIDs []string
		wantTot int
	}{
		{
			name:    "repository:b keeps only uid-uses-only and drops drift/USES conflicts owned by repository:a",
			query:   "owning_repo_id=repository:b",
			wantIDs: []string{"uid-uses-only"},
			wantTot: 1,
		},
		{
			name:    "repository:a keeps both identity-owned resources",
			query:   "owning_repo_id=repository:a",
			wantIDs: []string{"uid-conflict", "uid-uses-overridden"},
			wantTot: 2,
		},
		{
			name:    "repository:a with management_origin=applied keeps overridden uid-conflict in both list and summary",
			query:   "owning_repo_id=repository:a&management_origin=applied",
			wantIDs: []string{"uid-conflict"},
			wantTot: 1,
		},
		{
			name:    "repository:a with management_origin=observed excludes overridden uid-conflict in both list and summary",
			query:   "owning_repo_id=repository:a&management_origin=observed",
			wantIDs: []string{"uid-uses-overridden"},
			wantTot: 1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			listRec := httptest.NewRecorder()
			mux.ServeHTTP(listRec, httptest.NewRequest(http.MethodGet, "/api/v0/cloud/resources?"+tc.query+"&limit=10", nil))
			if listRec.Code != http.StatusOK {
				t.Fatalf("list status = %d, want 200; body = %s", listRec.Code, listRec.Body.String())
			}
			listRows := decodeCloudBody(t, listRec)["resources"].([]any)
			gotIDs := make([]string, 0, len(listRows))
			for _, item := range listRows {
				gotIDs = append(gotIDs, item.(map[string]any)["id"].(string))
			}
			slices.Sort(gotIDs)
			wantSorted := slices.Clone(tc.wantIDs)
			slices.Sort(wantSorted)
			if !slices.Equal(gotIDs, wantSorted) {
				t.Fatalf("list IDs = %v, want %v", gotIDs, wantSorted)
			}

			sumRec := httptest.NewRecorder()
			mux.ServeHTTP(sumRec, httptest.NewRequest(http.MethodGet, "/api/v0/cloud/resources/summary?"+tc.query+"&group_by=resource_type&limit=10", nil))
			if sumRec.Code != http.StatusOK {
				t.Fatalf("summary status = %d, want 200; body = %s", sumRec.Code, sumRec.Body.String())
			}
			gotTot := int(decodeCloudBody(t, sumRec)["total"].(float64))
			if gotTot != tc.wantTot {
				t.Fatalf("summary total = %d, want %d (list count = %d); body = %s", gotTot, tc.wantTot, len(gotIDs), sumRec.Body.String())
			}
		})
	}

	t.Run("repository:a with group_by=management_origin reflects effective origin override", func(t *testing.T) {
		sumRec := httptest.NewRecorder()
		mux.ServeHTTP(sumRec, httptest.NewRequest(http.MethodGet, "/api/v0/cloud/resources/summary?owning_repo_id=repository:a&group_by=management_origin&limit=10", nil))
		if sumRec.Code != http.StatusOK {
			t.Fatalf("summary status = %d, want 200; body = %s", sumRec.Code, sumRec.Body.String())
		}
		body := decodeCloudBody(t, sumRec)
		if got := int(body["total"].(float64)); got != 2 {
			t.Fatalf("summary total = %d, want 2; body = %s", got, sumRec.Body.String())
		}
		gotBuckets := map[string]int{}
		for _, item := range body["groups"].([]any) {
			g := item.(map[string]any)
			gotBuckets[g["key"].(string)] = int(g["count"].(float64))
		}
		if gotBuckets["applied"] != 1 || gotBuckets["observed"] != 1 {
			t.Fatalf("management_origin buckets = %v, want applied=1 observed=1", gotBuckets)
		}
	})
}

func TestSummarizeCloudResourcesOwningRepoMarksTruncatedAtBatchCap(t *testing.T) {
	t.Parallel()

	responses := make([]queuedSQLResult, 0, 2+3*cloudOriginMaxBatches)
	responses = append(responses,
		queuedSQLResult{cols: []string{"uid", "arn"}},
		queuedSQLResult{cols: []string{"scope_id", "backend_kind", "locator_hash"}},
	)
	for b := range cloudOriginMaxBatches {
		candRows := make([][]driver.Value, 0, cloudOriginOverrideBatchSize)
		targetRows := make([][]driver.Value, 0, cloudOriginOverrideBatchSize)
		for i := range cloudOriginOverrideBatchSize {
			uid := fmt.Sprintf("uid-cap-%02d-%04d", b, i)
			candRows = append(candRows, []driver.Value{uid, "aws_ec2_instance", "observed", "aws_ec2_instance"})
			targetRows = append(targetRows, []driver.Value{uid, "aws_ec2_instance", "src-" + uid, "arn:aws:ec2:us-east-1:123:instance/" + uid, "observed", "repository:a", ""})
		}
		responses = append(responses,
			queuedSQLResult{cols: []string{"uid", "resource_type", "owner_origin", "group_key"}, rows: candRows},
			queuedSQLResult{cols: []string{"uid", "resource_type", "source_fact_id", "arn", "owner_management_origin", "owner_owning_repo_id", "owner_state_address"}, rows: targetRows},
			queuedSQLResult{cols: []string{"row_kind", "match_key", "management_origin", "owning_repo_id", "terraform_state_address", "drift_config_scope_id", "state_backend_kind", "state_locator_hash", "attributes"}},
		)
	}

	db := sql.OpenDB(&queuedSQLConnector{responses: responses})
	t.Cleanup(func() { _ = db.Close() })

	store := NewPostgresCloudResourceListStore(db)
	summary, err := store.SummarizeCloudResources(context.Background(), CloudResourceSummaryFilter{
		GroupBy:      "resource_type",
		OwningRepoID: "repository:a",
		Limit:        10,
		AllScopes:    true,
	})
	if err != nil {
		t.Fatalf("SummarizeCloudResources: %v", err)
	}
	if !summary.Truncated {
		t.Fatalf("summary.Truncated = false, want true when owning_repo_id scan hits batch cap")
	}
	wantTotal := int64(cloudOriginMaxBatches * cloudOriginOverrideBatchSize)
	if summary.Total != wantTotal {
		t.Fatalf("summary.Total = %d, want %d", summary.Total, wantTotal)
	}
}

func TestCloudResourcesRejectsShortQueryAndAllowsThreeRuneQuery(t *testing.T) {
	t.Parallel()

	var sqlCalls, graphCalls int
	db := sql.OpenDB(&recordingSQLConnector{
		calls: new([]recordedSQLCall),
		respond: func(query string, _ []any) queuedSQLResult {
			sqlCalls++
			switch {
			case strings.Contains(query, "WITH grouped AS"):
				return queuedSQLResult{
					cols: []string{"group_key", "group_count", "total_count"},
					rows: [][]driver.Value{{"aws_lambda_function", int64(1), int64(1)}},
				}
			case strings.Contains(query, "ORDER BY owner.winning_row->>'resource_type', owner.uid"):
				return queuedSQLResult{
					cols: []string{"uid", "resource_type"},
					rows: [][]driver.Value{{"uid-fn", "aws_lambda_function"}},
				}
			default:
				return queuedSQLResult{}
			}
		},
	})
	t.Cleanup(func() { _ = db.Close() })

	graph := &routingCloudGraphQuery{runFn: func(cypher string, _ map[string]any) ([]map[string]any, error) {
		graphCalls++
		if strings.Contains(cypher, "WHERE n.uid IN $uids") {
			return []map[string]any{cloudRow("uid-fn", "aws_lambda_function", "fn-short")}, nil
		}
		return nil, nil
	}}
	mux := newPagedCloudHandler(graph, NewPostgresCloudResourceListStore(db))

	for _, path := range []string{
		"/api/v0/cloud/resources?q=fn",
		"/api/v0/cloud/resources?q=a",
		"/api/v0/cloud/resources?q=%20ab%20",
		"/api/v0/cloud/resources?q=%E6%97%A5%E6%9C%AC",
		"/api/v0/cloud/resources/summary?q=a",
		"/api/v0/cloud/resources/summary?q=fn",
		"/api/v0/cloud/resources/summary?q=%E6%97%A5%E6%9C%AC",
	} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if got, want := rec.Code, http.StatusBadRequest; got != want {
			t.Fatalf("%s status = %d, want %d; body = %s", path, got, want, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "q must be at least 3 characters") {
			t.Fatalf("%s body = %s, want 'q must be at least 3 characters'", path, rec.Body.String())
		}
	}
	if sqlCalls != 0 || graphCalls != 0 {
		t.Fatalf("short q validation should reject before hitting backends: sqlCalls=%d graphCalls=%d", sqlCalls, graphCalls)
	}

	for _, path := range []string{
		"/api/v0/cloud/resources?q=fn-&limit=10",
		"/api/v0/cloud/resources?q=%E6%97%A5%E6%9C%AC%E8%AA%9E&limit=10",
		"/api/v0/cloud/resources/summary?q=fn-&limit=10",
		"/api/v0/cloud/resources/summary?q=%E6%97%A5%E6%9C%AC%E8%AA%9E&limit=10",
	} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if got, want := rec.Code, http.StatusOK; got != want {
			t.Fatalf("%s status = %d, want %d; body = %s", path, got, want, rec.Body.String())
		}
	}
}

func TestSummarizeCloudResourcesOriginOverridesPreservesUncappedTotalOver501Groups(t *testing.T) {
	t.Parallel()

	// Simulate 600 distinct account buckets (1 resource each => SQL window total=600)
	// where the capped base summary query returns 501 rows (501 < 600).
	const (
		cappedRows   = cloudResourceSummaryMaxLimit + 1
		uncappedBase = int64(600)
	)
	baseRows := make([][]driver.Value, 0, cappedRows)
	for i := 0; i < cappedRows; i++ {
		baseRows = append(baseRows, []driver.Value{
			fmt.Sprintf("acct-%04d", i),
			int64(1),
			uncappedBase,
		})
	}

	db := sql.OpenDB(&recordingSQLConnector{
		calls: new([]recordedSQLCall),
		respond: func(query string, _ []any) queuedSQLResult {
			switch {
			case strings.Contains(query, "WITH grouped AS"):
				return queuedSQLResult{
					cols: []string{"group_key", "group_count", "total_count"},
					rows: baseRows,
				}
			case strings.Contains(query, "WITH batch_uids AS"):
				// 3 overrides:
				// - uid-out-1 (acct-0001): applied -> observed (-1)
				// - uid-in-1  (acct-0002): declared -> applied (+1)
				// - uid-in-2  (acct-0550, outside top 501): declared -> applied (+1)
				return queuedSQLResult{
					cols: []string{"uid", "origin"},
					rows: [][]driver.Value{
						{"uid-in-1", "applied"},
						{"uid-in-2", "applied"},
						{"uid-out-1", "observed"},
					},
				}
			case strings.Contains(query, "ANY($1::text[])"):
				return queuedSQLResult{
					cols: []string{"uid", "owner_origin", "group_key"},
					rows: [][]driver.Value{
						{"uid-out-1", "applied", "acct-0001"},
						{"uid-in-1", "declared", "acct-0002"},
						{"uid-in-2", "declared", "acct-0550"},
					},
				}
			default:
				return queuedSQLResult{}
			}
		},
	})
	t.Cleanup(func() { _ = db.Close() })

	store := NewPostgresCloudResourceListStore(db)
	got, err := store.SummarizeCloudResources(context.Background(), CloudResourceSummaryFilter{
		GroupBy:          "account_id",
		ManagementOrigin: "applied",
		Limit:            10,
		AllScopes:        true,
	})
	if err != nil {
		t.Fatalf("SummarizeCloudResources() error = %v", err)
	}
	wantTotal := uncappedBase - 1 + 2 // 601
	if got.Total != wantTotal {
		t.Fatalf("Total = %d, want %d (must preserve uncapped SQL window total + override deltas across >501 groups)", got.Total, wantTotal)
	}
	if !got.Truncated {
		t.Fatalf("Truncated = false, want true when >501 groups exceed fetchLimit")
	}
	if len(got.Groups) != 10 {
		t.Fatalf("len(Groups) = %d, want 10", len(got.Groups))
	}
	if got.Groups[0].Key != "acct-0002" || got.Groups[0].Count != 2 {
		t.Fatalf("top group = %+v, want {Key:acct-0002 Count:2}", got.Groups[0])
	}
}
