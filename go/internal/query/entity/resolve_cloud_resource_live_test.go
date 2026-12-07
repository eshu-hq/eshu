// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_nornicdb_answer_truth

// Live Neo4j proof for CloudResource resolution (#12315 / #12334 follow-up):
//  1. Proves on a worst-case 1,500-node CloudResource corpus where all 1,500
//     nodes share a 3-rune prefix ("qpr") that the prior `ORDER BY CASE` shape
//     reads and Top-sorts all 1,500 nodes, whereas `ORDER BY n.<prop> ASC LIMIT
//     $limit` stops early via index order (`NodeIndexSeekByRange` /
//     `NodeUniqueIndexSeekByRange`), uses zero Sort/Top/NodeByLabelScan, and
//     stays within <= 500 DB hits at 100% prefix match.
//  2. Proves `n.uid STARTS WITH $name` resolution (`cloud_resource_uid_unique`
//     RANGE index) through the real `Handler.ResolveEntity` surface, honoring
//     scope grants (`n.repo_id` and `WorkloadInstance-[:USES]`) and the
//     3-rune prefix floor.
package entity

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/graph"
	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/testutil"
	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"
)

type cloudResourceProfileMetrics struct {
	operators []string
	dbHits    int64
	rows      int64
}

func openCloudResourceLiveDriver(t *testing.T) (neo4jdriver.DriverWithContext, graph.SchemaBackend, string) {
	t.Helper()
	uri := strings.TrimSpace(os.Getenv("ESHU_NEO4J_URI"))
	if uri == "" {
		t.Fatal("ESHU_NEO4J_URI is required")
	}
	backend, database := liveGraphBackend()
	if backend != graph.SchemaBackendNeo4j {
		t.Fatalf("CloudResource PROFILE and index-order bounds proof requires ESHU_LIVE_GRAPH_BACKEND=neo4j, got %q", backend)
	}
	driverAuth := neo4jdriver.NoAuth()
	if user := strings.TrimSpace(os.Getenv("ESHU_NEO4J_USERNAME")); user != "" {
		driverAuth = neo4jdriver.BasicAuth(user, os.Getenv("ESHU_NEO4J_PASSWORD"), "")
	}
	driver, err := neo4jdriver.NewDriverWithContext(uri, driverAuth)
	if err != nil {
		t.Fatalf("open Neo4j driver: %v", err)
	}
	t.Cleanup(func() { _ = driver.Close(context.Background()) })
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := driver.VerifyConnectivity(ctx); err != nil {
		t.Fatalf("verify Neo4j connectivity: %v", err)
	}
	if err := graph.EnsureSchemaWithBackendStrict(ctx, liveSchemaExecutor{driver: driver, database: database}, nil, backend); err != nil {
		t.Fatalf("apply schema: %v", err)
	}
	return driver, backend, database
}

func profileCloudResourceCypher(
	ctx context.Context,
	t *testing.T,
	driver neo4jdriver.DriverWithContext,
	database string,
	cypher string,
	params map[string]any,
) cloudResourceProfileMetrics {
	t.Helper()
	session := driver.NewSession(ctx, neo4jdriver.SessionConfig{
		AccessMode:   neo4jdriver.AccessModeRead,
		DatabaseName: database,
	})
	defer func() { _ = session.Close(context.Background()) }()
	result, err := session.Run(ctx, "PROFILE "+cypher, params)
	if err != nil {
		t.Fatalf("PROFILE %s: %v", cypher, err)
	}
	records, err := result.Collect(ctx)
	if err != nil {
		t.Fatalf("collect PROFILE records: %v", err)
	}
	summary, err := result.Consume(ctx)
	if err != nil {
		t.Fatalf("consume PROFILE summary: %v", err)
	}
	plan := summary.Profile()
	if plan == nil {
		t.Fatalf("PROFILE returned nil plan for:\n%s", cypher)
	}
	var ops []string
	var hits int64
	var walk func(neo4jdriver.ProfiledPlan)
	walk = func(p neo4jdriver.ProfiledPlan) {
		if p == nil {
			return
		}
		op, _, _ := strings.Cut(p.Operator(), "@")
		ops = append(ops, op)
		hits += p.DbHits()
		for _, child := range p.Children() {
			walk(child)
		}
	}
	walk(plan)
	return cloudResourceProfileMetrics{
		operators: ops,
		dbHits:    hits,
		rows:      int64(len(records)),
	}
}

func TestLiveNeo4jCloudResourcePrefixBoundsAndUID(t *testing.T) {
	driver, _, database := openCloudResourceLiveDriver(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	nonce := fmt.Sprintf("n%d", time.Now().UnixNano()%1_000_000_000)
	const prefix3 = "qpr"
	repoOwned := "cloud-live-repo-owned-" + nonce
	repoUses := "cloud-live-repo-uses-" + nonce
	repoForeign := "cloud-live-repo-foreign-" + nonce
	uidPrefix := prefix3 + ":uid:" + nonce + ":"
	runWrite := func(writeCtx context.Context, cypher string, params map[string]any) error {
		return retryLiveWrite(writeCtx, func() error {
			session := driver.NewSession(writeCtx, neo4jdriver.SessionConfig{
				AccessMode:   neo4jdriver.AccessModeWrite,
				DatabaseName: database,
			})
			defer func() { _ = session.Close(context.Background()) }()
			res, err := session.Run(writeCtx, cypher, params)
			if err != nil {
				return err
			}
			_, err = res.Consume(writeCtx)
			return err
		})
	}
	cleanup := func() {
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cleanCancel()
		if err := runWrite(cleanCtx, "MATCH (n:CloudResource) WHERE n.uid STARTS WITH $p DETACH DELETE n", map[string]any{"p": uidPrefix}); err != nil {
			t.Errorf("cleanup CloudResource nodes (%s): %v", uidPrefix, err)
		}
		if err := runWrite(cleanCtx, "MATCH (w:WorkloadInstance) WHERE w.id STARTS WITH $p DETACH DELETE w", map[string]any{"p": "wi-cloud-live-" + nonce}); err != nil {
			t.Errorf("cleanup WorkloadInstance nodes (%s): %v", nonce, err)
		}
	}
	cleanup()
	t.Cleanup(cleanup)

	seedWrite := func(cypher string, params map[string]any) {
		if err := runWrite(ctx, cypher, params); err != nil {
			t.Fatalf("seed write %s: %v", cypher, err)
		}
	}

	seedWrite(`UNWIND range(1, 1500) AS i
CREATE (:CloudResource {
  uid: $uid_prefix + right('0000' + toString(i), 4),
  id: $uid_prefix + right('0000' + toString(i), 4),
  name: $prefix3 + '-name-' + $nonce + '-' + right('0000' + toString(i), 4),
  resource_id: $prefix3 + '-rid-' + $nonce + '-' + right('0000' + toString(i), 4),
  arn: $prefix3 + ':arn:' + $nonce + ':' + right('0000' + toString(i), 4),
  resource_type: 'aws_ec2_instance',
  data_type: 'aws_ec2_instance',
  provider: 'aws',
  source_system: 'aws',
  account_id: '123456789012',
  region: 'us-east-1',
  environment: 'prod',
  repo_id: CASE WHEN i % 2 = 0 THEN $repo_owned ELSE $repo_foreign END
})`, map[string]any{
		"uid_prefix":   uidPrefix,
		"prefix3":      prefix3,
		"nonce":        nonce,
		"repo_owned":   repoOwned,
		"repo_foreign": repoForeign,
	})

	// Also attach a WorkloadInstance -[:USES]-> relationship to a foreign-owned node
	// so UID prefix resolution via USES scope grants is proven end-to-end.
	usesTargetUID := uidPrefix + "0041"
	seedWrite(`MATCH (n:CloudResource {uid: $uid})
CREATE (:WorkloadInstance {id: $wi_id, repo_id: $repo_uses})-[:USES]->(n)`, map[string]any{
		"uid":       usesTargetUID,
		"wi_id":     "wi-cloud-live-" + nonce + "-0041",
		"repo_uses": repoUses,
	})
	seedWrite("CALL db.awaitIndexes(120)", nil)

	t.Run("worst_case_three_rune_prefix_profile_before_vs_after", func(t *testing.T) {
		beforeCypher := "MATCH (n:CloudResource)\n" +
			"WHERE n.name STARTS WITH $name AND " + cloudResourceLegacyAppSyncExclusion + "\n" +
			cloudResourceReturnProjection + "\n" +
			"ORDER BY CASE WHEN coalesce(n.name, '') <> '' THEN n.name WHEN coalesce(n.resource_id, '') <> '' THEN n.resource_id WHEN coalesce(n.arn, '') <> '' THEN n.arn ELSE coalesce(n.uid, n.id) END ASC, coalesce(n.uid, n.id) ASC\nLIMIT $limit"
		before := profileCloudResourceCypher(ctx, t, driver, database, beforeCypher, map[string]any{
			"name":  prefix3,
			"limit": 10,
		})
		if !slices.Contains(before.operators, "Top") {
			t.Fatalf("expected BEFORE ORDER BY CASE plan to contain Top operator, got %v", before.operators)
		}
		if before.dbHits <= 5000 {
			t.Fatalf("expected BEFORE worst-case 1500-node scan to exceed 5000 DB hits, got %d", before.dbHits)
		}
		t.Logf("BEFORE (ORDER BY CASE, 1500/1500 match %q): dbHits=%d rows=%d operators=%v", prefix3, before.dbHits, before.rows, before.operators)

		cases := []struct {
			name       string
			prop       string
			operator   string
			query      string
			wantAnchor string
			wantRows   int64
			maxDBHits  int64
		}{
			{
				name:       "exact_name",
				prop:       "name",
				operator:   "=",
				query:      prefix3 + "-name-" + nonce + "-0500",
				wantAnchor: "NodeIndexSeek",
				wantRows:   1,
				maxDBHits:  50,
			},
			{
				name:       "prefix_name_3_rune_100pct_match",
				prop:       "name",
				operator:   "STARTS WITH",
				query:      prefix3,
				wantAnchor: "NodeIndexSeekByRange",
				wantRows:   10,
				maxDBHits:  500,
			},
			{
				name:       "prefix_resource_id_3_rune_100pct_match",
				prop:       "resource_id",
				operator:   "STARTS WITH",
				query:      prefix3,
				wantAnchor: "NodeIndexSeekByRange",
				wantRows:   10,
				maxDBHits:  500,
			},
			{
				name:       "prefix_arn_3_rune_100pct_match",
				prop:       "arn",
				operator:   "STARTS WITH",
				query:      prefix3,
				wantAnchor: "NodeIndexSeekByRange",
				wantRows:   10,
				maxDBHits:  500,
			},
			{
				name:       "prefix_uid_3_rune_100pct_match",
				prop:       "uid",
				operator:   "STARTS WITH",
				query:      prefix3,
				wantAnchor: "NodeUniqueIndexSeekByRange",
				wantRows:   10,
				maxDBHits:  500,
			},
		}

		for _, tc := range cases {
			afterCypher := BuildCloudResourceSeekQuery(tc.prop, tc.operator, "")
			after := profileCloudResourceCypher(ctx, t, driver, database, afterCypher, map[string]any{
				"name":  tc.query,
				"limit": 10,
			})
			for _, forbidden := range []string{"AllNodesScan", "NodeByLabelScan", "Sort", "Top", "PartialSort", "PartialTop"} {
				if slices.Contains(after.operators, forbidden) {
					t.Fatalf("%s plan contains forbidden operator %s: %v", tc.name, forbidden, after.operators)
				}
			}
			if !slices.Contains(after.operators, tc.wantAnchor) {
				t.Fatalf("%s plan missing %s: %v", tc.name, tc.wantAnchor, after.operators)
			}
			if after.rows != tc.wantRows {
				t.Fatalf("%s rows = %d, want %d", tc.name, after.rows, tc.wantRows)
			}
			if after.dbHits > tc.maxDBHits {
				t.Fatalf("%s dbHits = %d, want <= %d", tc.name, after.dbHits, tc.maxDBHits)
			}
			t.Logf("AFTER (%s): dbHits=%d rows=%d operators=%v", tc.name, after.dbHits, after.rows, after.operators)
		}

		scopedClause, scopedParams := BuildCloudResourceScopePredicate("", querycontract.RepositoryAccessFilter{
			AllowedRepositoryIDs: []string{repoOwned},
			Allowed:              map[string]struct{}{repoOwned: {}},
		}, querycontract.GraphBackendNeo4j)
		scopedParams["name"] = prefix3
		scopedParams["limit"] = 10
		scopedAfter := profileCloudResourceCypher(ctx, t, driver, database, BuildCloudResourceSeekQuery("name", "STARTS WITH", scopedClause), scopedParams)
		for _, forbidden := range []string{"AllNodesScan", "NodeByLabelScan", "Sort", "Top", "PartialSort", "PartialTop"} {
			if slices.Contains(scopedAfter.operators, forbidden) {
				t.Fatalf("scoped prefix plan contains forbidden operator %s: %v", forbidden, scopedAfter.operators)
			}
		}
		if !slices.Contains(scopedAfter.operators, "NodeIndexSeekByRange") {
			t.Fatalf("scoped prefix plan missing NodeIndexSeekByRange: %v", scopedAfter.operators)
		}
		if scopedAfter.rows != 10 {
			t.Fatalf("scoped prefix rows = %d, want 10", scopedAfter.rows)
		}
		if scopedAfter.dbHits > 500 {
			t.Fatalf("scoped prefix dbHits = %d, want <= 500", scopedAfter.dbHits)
		}
		t.Logf("AFTER (scoped prefix name): dbHits=%d rows=%d operators=%v", scopedAfter.dbHits, scopedAfter.rows, scopedAfter.operators)
	})

	t.Run("uid_prefix_handler_resolution_honors_scope_and_floor", func(t *testing.T) {
		handler := &Handler{
			GraphBackend: querycontract.GraphBackendNeo4j,
			Neo4j:        entityLiveReader{driver: driver, database: database},
			Profile:      querycontract.ProfileLocalAuthoritative,
		}

		// Matches 10 nodes: 0040..0049 only via n.uid STARTS WITH $name (distinct from name/resource_id/arn).
		rec := doCloudResourceResolve(handler, fmt.Sprintf(`{"name":%q,"type":"cloud_resource","limit":10}`, uidPrefix+"004"), allScopesContext(ctx))
		if rec.Code != http.StatusOK {
			t.Fatalf("all-scopes UID prefix status = %d body=%s", rec.Code, rec.Body.String())
		}
		allRows := testutil.DecodeResponseBody(t, rec)["entities"].([]any)
		if len(allRows) != 10 {
			t.Fatalf("all-scopes UID prefix len = %d, want 10", len(allRows))
		}
		if got := allRows[0].(map[string]any)["id"]; got != uidPrefix+"0040" {
			t.Fatalf("first UID prefix row = %v, want %s", got, uidPrefix+"0040")
		}

		// Scoped grant for repoOwned returns only even nodes 0040, 0042, 0044, 0046, 0048.
		ownedCtx := auth.ContextWithAuthContext(ctx, auth.AuthContext{
			Mode:                 auth.AuthModeScoped,
			AllowedRepositoryIDs: []string{repoOwned},
		})
		recOwned := doCloudResourceResolve(handler, fmt.Sprintf(`{"name":%q,"type":"cloud_resource","limit":10}`, uidPrefix+"004"), ownedCtx)
		if recOwned.Code != http.StatusOK {
			t.Fatalf("owned-scope UID prefix status = %d", recOwned.Code)
		}
		ownedRows := testutil.DecodeResponseBody(t, recOwned)["entities"].([]any)
		if len(ownedRows) != 5 {
			t.Fatalf("owned-scope UID prefix len = %d, want 5 (%#v)", len(ownedRows), ownedRows)
		}

		// Scoped grant for repoUses returns 0041 via WorkloadInstance-[:USES]->(n).
		usesCtx := auth.ContextWithAuthContext(ctx, auth.AuthContext{
			Mode:                 auth.AuthModeScoped,
			AllowedRepositoryIDs: []string{repoUses},
		})
		recUses := doCloudResourceResolve(handler, fmt.Sprintf(`{"name":%q,"type":"cloud_resource","limit":10}`, uidPrefix+"004"), usesCtx)
		if recUses.Code != http.StatusOK {
			t.Fatalf("uses-scope UID prefix status = %d", recUses.Code)
		}
		usesRows := testutil.DecodeResponseBody(t, recUses)["entities"].([]any)
		if len(usesRows) != 1 || usesRows[0].(map[string]any)["id"] != usesTargetUID {
			t.Fatalf("uses-scope UID prefix rows = %#v, want [%s]", usesRows, usesTargetUID)
		}

		// Unauthorized grant must return empty.
		unauthCtx := auth.ContextWithAuthContext(ctx, auth.AuthContext{
			Mode:                 auth.AuthModeScoped,
			AllowedRepositoryIDs: []string{"cloud-live-repo-ungranted-" + nonce},
		})
		recUnauth := doCloudResourceResolve(handler, fmt.Sprintf(`{"name":%q,"type":"cloud_resource","limit":10}`, uidPrefix+"004"), unauthCtx)
		if recUnauth.Code != http.StatusOK {
			t.Fatalf("unauth UID prefix status = %d", recUnauth.Code)
		}
		if unauthRows := testutil.DecodeResponseBody(t, recUnauth)["entities"].([]any); len(unauthRows) != 0 {
			t.Fatalf("unauth UID prefix rows = %#v, want empty", unauthRows)
		}

		// 2-rune prefix must skip prefix seek and return empty when no exact match exists.
		recShort := doCloudResourceResolve(handler, `{"name":"qp","type":"cloud_resource","limit":10}`, allScopesContext(ctx))
		if recShort.Code != http.StatusOK {
			t.Fatalf("2-rune UID query status = %d", recShort.Code)
		}
		if shortRows := testutil.DecodeResponseBody(t, recShort)["entities"].([]any); len(shortRows) != 0 {
			t.Fatalf("2-rune query rows = %#v, want empty", shortRows)
		}
	})
}
