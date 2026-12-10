// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_nornicdb_answer_truth

package codeowners

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"

	"github.com/eshu-hq/eshu/go/internal/graph"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

type liveCodeownersGraph struct {
	driver neo4jdriver.DriverWithContext
}

func (g liveCodeownersGraph) Run(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	session := g.driver.NewSession(ctx, neo4jdriver.SessionConfig{
		DatabaseName: "neo4j",
		AccessMode:   neo4jdriver.AccessModeRead,
	})
	defer func() { _ = session.Close(ctx) }()

	result, err := session.Run(ctx, cypher, params)
	if err != nil {
		return nil, err
	}
	records, err := result.Collect(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(records))
	for _, rec := range records {
		out = append(out, rec.AsMap())
	}
	return out, nil
}

func (g liveCodeownersGraph) RunSingle(ctx context.Context, cypher string, params map[string]any) (map[string]any, error) {
	rows, err := g.Run(ctx, cypher, params)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}

func (g liveCodeownersGraph) profile(t *testing.T, cypher string, params map[string]any) (int64, []string, int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	session := g.driver.NewSession(ctx, neo4jdriver.SessionConfig{
		DatabaseName: "neo4j",
		AccessMode:   neo4jdriver.AccessModeRead,
	})
	defer func() { _ = session.Close(ctx) }()

	result, err := session.Run(ctx, "PROFILE "+cypher, params)
	if err != nil {
		t.Fatalf("PROFILE query failed: %v\ncypher:\n%s", err, cypher)
	}
	records, err := result.Collect(ctx)
	if err != nil {
		t.Fatalf("collect PROFILE records: %v", err)
	}
	summary, err := result.Consume(ctx)
	if err != nil {
		t.Fatalf("consume PROFILE summary: %v", err)
	}
	profile := summary.Profile()
	if profile == nil {
		t.Fatalf("Neo4j returned nil PROFILE plan")
	}
	var hits int64
	var ops []string
	var walk func(p neo4jdriver.ProfiledPlan)
	walk = func(p neo4jdriver.ProfiledPlan) {
		if p == nil {
			return
		}
		hits += p.DbHits()
		ops = append(ops, p.Operator())
		for _, child := range p.Children() {
			walk(child)
		}
	}
	walk(profile)
	return hits, ops, len(records)
}

func (g liveCodeownersGraph) write(t *testing.T, cypher string, params map[string]any) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	session := g.driver.NewSession(ctx, neo4jdriver.SessionConfig{
		DatabaseName: "neo4j",
		AccessMode:   neo4jdriver.AccessModeWrite,
	})
	defer func() { _ = session.Close(ctx) }()

	result, err := session.Run(ctx, cypher, params)
	if err != nil {
		t.Fatalf("write failed: %v", err)
	}
	if _, err := result.Consume(ctx); err != nil {
		t.Fatalf("consume write failed: %v", err)
	}
}

func openLiveCodeownersGraph(t *testing.T) liveCodeownersGraph {
	t.Helper()
	uri := strings.TrimSpace(os.Getenv("ESHU_NEO4J_URI"))
	if uri == "" {
		t.Fatal("ESHU_NEO4J_URI must point to a disposable Neo4j store")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	driver, err := neo4jdriver.NewDriverWithContext(uri, neo4jdriver.NoAuth())
	if err != nil {
		t.Fatalf("open Neo4j driver: %v", err)
	}
	t.Cleanup(func() { _ = driver.Close(context.Background()) })
	if err := driver.VerifyConnectivity(ctx); err != nil {
		t.Fatalf("verify Neo4j connectivity: %v", err)
	}
	g := liveCodeownersGraph{driver: driver}
	stmts, err := graph.SchemaStatementsForBackend(graph.SchemaBackendNeo4j)
	if err != nil {
		t.Fatalf("load Neo4j schema statements: %v", err)
	}
	for _, stmt := range stmts {
		if strings.Contains(stmt, ":Repository)") || strings.Contains(stmt, ":CodeownerTeam)") {
			g.write(t, stmt, nil)
		}
	}
	return g
}

func measureLatencies(t *testing.T, warmups, runs int, fn func()) (p50, p95 time.Duration) {
	t.Helper()
	for i := 0; i < warmups; i++ {
		fn()
	}
	samples := make([]time.Duration, 0, runs)
	for i := 0; i < runs; i++ {
		start := time.Now()
		fn()
		samples = append(samples, time.Since(start))
	}
	slices.Sort(samples)
	p50 = samples[(len(samples)-1)/2]
	p95Idx := int(float64(len(samples)-1) * 0.95)
	p95 = samples[p95Idx]
	return p50, p95
}

// TestCodeownersLiveScaleAndProfile proves scaled Neo4j behavior on a
// production-like 1,000-repository / 15,600-edge corpus:
//   - Before/after comparison of 200 sequential single-repo reads vs 1 bulk
//     fleet page + 1 edge hydration query.
//   - First-page unfiltered fleet aggregation (BulkOwnershipReposCypher),
//     keyset cursor page 2, and owner_ref-filtered bulk page.
//   - 10k-edge hydration overflow page (10,500 edges across 150 dense repos)
//     hitting the 10,001 safety probe and trimming cleanly to complete repos
//     without partial-repo leakage.
//   - Before/after comparison of 100 sequential single-selector lookups vs 1
//     batched 6-OR bulkRepositorySelectorsCypher call over 1,000 repositories.
//   - LastMatchOwnerCypher catch-all precedence returning all co-owners.
func TestCodeownersLiveScaleAndProfile(t *testing.T) {
	g := openLiveCodeownersGraph(t)
	runPrefix := fmt.Sprintf("live12460-%d", time.Now().UnixNano())
	repoPrefix := "repository:" + runPrefix + "-"
	teamPrefix := "@acme/" + runPrefix + "-"

	cleanup := func() {
		g.write(t, `MATCH (r:Repository) WHERE r.id STARTS WITH $prefix DETACH DELETE r`, map[string]any{"prefix": repoPrefix})
		g.write(t, `MATCH (t:CodeownerTeam) WHERE t.ref STARTS WITH $prefix DETACH DELETE t`, map[string]any{"prefix": teamPrefix})
	}
	cleanup()
	t.Cleanup(cleanup)

	const (
		totalRepos      = 1000
		denseRepos      = 150
		denseEdgesEach  = 70 // 150 * 70 = 10,500 edges -> overflows 10,000 cap on a 200-repo page
		normalEdgesEach = 6  // 850 * 6  =  5,100 edges -> 15,600 total edges
		teamCount       = 20
		p95Budget       = 1000 * time.Millisecond
	)

	// Seed 20 teams.
	teamRows := make([]map[string]any, 0, teamCount)
	for i := 0; i < teamCount; i++ {
		teamRows = append(teamRows, map[string]any{
			"ref": fmt.Sprintf("%steam-%02d", teamPrefix, i),
		})
	}
	g.write(t, `UNWIND $rows AS row MERGE (:CodeownerTeam {ref: row.ref})`, map[string]any{"rows": teamRows})

	// Seed 1,000 repositories and 15,600 DECLARES_CODEOWNER edges in batches.
	repoRows := make([]map[string]any, 0, totalRepos)
	allRepoIDs := make([]string, 0, totalRepos)
	for i := 0; i < totalRepos; i++ {
		id := fmt.Sprintf("%s%04d", repoPrefix, i)
		name := fmt.Sprintf("%s-svc-%04d", runPrefix, i)
		slug := fmt.Sprintf("acme/%s", name)
		allRepoIDs = append(allRepoIDs, id)
		repoRows = append(repoRows, map[string]any{
			"id":         id,
			"name":       name,
			"path":       "/repos/" + slug,
			"local_path": "/workspace/" + slug,
			"remote_url": "https://github.com/" + slug + ".git",
			"repo_slug":  slug,
		})
	}
	for start := 0; start < len(repoRows); start += 250 {
		end := min(start+250, len(repoRows))
		g.write(t, `
UNWIND $rows AS row
MERGE (r:Repository {id: row.id})
SET r.name = row.name,
    r.path = row.path,
    r.local_path = row.local_path,
    r.remote_url = row.remote_url,
    r.repo_slug = row.repo_slug`, map[string]any{"rows": repoRows[start:end]})
	}

	edgeRows := make([]map[string]any, 0, denseRepos*denseEdgesEach+(totalRepos-denseRepos)*normalEdgesEach)
	for i := 0; i < totalRepos; i++ {
		repoID := allRepoIDs[i]
		edgeCount := normalEdgesEach
		if i < denseRepos {
			edgeCount = denseEdgesEach
		}
		// Order 1: catch-all "*" with two co-owners.
		edgeRows = append(edgeRows,
			map[string]any{
				"repo_id":     repoID,
				"team_ref":    fmt.Sprintf("%steam-%02d", teamPrefix, i%teamCount),
				"pattern":     "*",
				"source_path": ".github/CODEOWNERS",
				"order_index": 1,
			},
			map[string]any{
				"repo_id":     repoID,
				"team_ref":    fmt.Sprintf("%steam-%02d", teamPrefix, (i+1)%teamCount),
				"pattern":     "*",
				"source_path": ".github/CODEOWNERS",
				"order_index": 1,
			},
		)
		// Remaining edges: trailing path overrides (order_index >= 2) that must not shadow catch-all "*".
		for e := 2; e < edgeCount; e++ {
			edgeRows = append(edgeRows, map[string]any{
				"repo_id":     repoID,
				"team_ref":    fmt.Sprintf("%steam-%02d", teamPrefix, (i+e)%teamCount),
				"pattern":     fmt.Sprintf("/services/mod-%02d/", e),
				"source_path": ".github/CODEOWNERS",
				"order_index": e,
			})
		}
	}
	for start := 0; start < len(edgeRows); start += 1000 {
		end := min(start+1000, len(edgeRows))
		g.write(t, `
UNWIND $rows AS row
MATCH (r:Repository {id: row.repo_id})
MATCH (t:CodeownerTeam {ref: row.team_ref})
CREATE (r)-[:DECLARES_CODEOWNER {
  pattern: row.pattern,
  source_path: row.source_path,
  order_index: row.order_index
}]->(t)`, map[string]any{"rows": edgeRows[start:end]})
	}

	ctx := context.Background()
	unscoped := querycontract.RepositoryAccessFilter{AllScopes: true}

	// 1. First-page unfiltered fleet listing (BulkOwnershipReposCypher, limit=201).
	fleetCypher, fleetParams := BulkOwnershipReposCypher("", unscoped, 201)
	fleetHits, fleetOps, fleetRows := g.profile(t, fleetCypher, fleetParams)
	if fleetRows < 200 {
		t.Fatalf("BulkOwnershipReposCypher returned %d rows, want >= 200", fleetRows)
	}
	fleetP50, fleetP95 := measureLatencies(t, 2, 10, func() {
		if _, err := g.Run(ctx, fleetCypher, fleetParams); err != nil {
			t.Fatalf("fleet listing run: %v", err)
		}
	})
	if fleetP95 > p95Budget {
		t.Fatalf("first-page fleet listing p95=%s exceeded budget %s", fleetP95, p95Budget)
	}
	t.Logf("SCALED_PERF bulk_fleet_first_page repos=%d edges=%d rows=%d db_hits=%d p50=%s p95=%s ops=%v",
		totalRepos, len(edgeRows), fleetRows, fleetHits, fleetP50, fleetP95, fleetOps)

	// 2. Cursor page 2 (keyset range seek on Repository.id).
	cursorCypher, cursorParams := BulkOwnershipReposCypher(allRepoIDs[199], unscoped, 201)
	cursorHits, cursorOps, cursorRows := g.profile(t, cursorCypher, cursorParams)
	cursorP50, cursorP95 := measureLatencies(t, 2, 10, func() {
		if _, err := g.Run(ctx, cursorCypher, cursorParams); err != nil {
			t.Fatalf("cursor page run: %v", err)
		}
	})
	if cursorP95 > p95Budget {
		t.Fatalf("cursor page 2 p95=%s exceeded budget %s", cursorP95, p95Budget)
	}
	t.Logf("SCALED_PERF bulk_cursor_page2 rows=%d db_hits=%d p50=%s p95=%s ops=%v",
		cursorRows, cursorHits, cursorP50, cursorP95, cursorOps)

	// 3. Owner-filtered bulk page (anchored on CodeownerTeam.ref).
	ownerRef := fmt.Sprintf("%steam-00", teamPrefix)
	ownerCypher, ownerParams := BulkOwnershipReposByOwnerCypher(ownerRef, nil, "", unscoped, 201)
	ownerHits, ownerOps, ownerRows := g.profile(t, ownerCypher, ownerParams)
	if ownerRows == 0 {
		t.Fatalf("BulkOwnershipReposByOwnerCypher(%q) returned 0 rows", ownerRef)
	}
	ownerP50, ownerP95 := measureLatencies(t, 2, 10, func() {
		if _, err := g.Run(ctx, ownerCypher, ownerParams); err != nil {
			t.Fatalf("owner_ref page run: %v", err)
		}
	})
	if ownerP95 > p95Budget {
		t.Fatalf("owner_ref page p95=%s exceeded budget %s", ownerP95, p95Budget)
	}
	t.Logf("SCALED_PERF bulk_owner_ref rows=%d db_hits=%d p50=%s p95=%s ops=%v",
		ownerRows, ownerHits, ownerP50, ownerP95, ownerOps)

	// 4. 10k-edge hydration overflow page: 200 repos containing 150*70 + 50*6 = 10,800 edges.
	densePageIDs := allRepoIDs[:200]
	hydrateCypher, hydrateParams := BulkOwnershipEdgesForReposCypher(densePageIDs, codeownersBulkMaxEdgeLimit+1)
	hydrateHits, hydrateOps, hydrateRows := g.profile(t, hydrateCypher, hydrateParams)
	if hydrateRows != codeownersBulkMaxEdgeLimit+1 {
		t.Fatalf("10k-edge hydration probe returned %d rows, want %d", hydrateRows, codeownersBulkMaxEdgeLimit+1)
	}
	hydrateP50, hydrateP95 := measureLatencies(t, 2, 10, func() {
		if _, err := g.Run(ctx, hydrateCypher, hydrateParams); err != nil {
			t.Fatalf("10k-edge hydration run: %v", err)
		}
	})
	if hydrateP95 > p95Budget {
		t.Fatalf("10k-edge hydration p95=%s exceeded budget %s", hydrateP95, p95Budget)
	}
	t.Logf("SCALED_PERF bulk_10k_edge_hydration rows=%d db_hits=%d p50=%s p95=%s ops=%v",
		hydrateRows, hydrateHits, hydrateP50, hydrateP95, hydrateOps)

	// End-to-end HTTP proof on the 10k-edge overflow page: complete-repo trimming,
	// no partial repo, valid next_cursor, and Before (200 sequential single-repo reads) vs After.
	handler := &Handler{Neo4j: g}
	mux := http.NewServeMux()
	handler.Mount(mux)

	afterHTTPP50, afterHTTPP95 := measureLatencies(t, 1, 5, func() {
		req := httptest.NewRequest(http.MethodGet, "/api/v0/codeowners/ownership?limit=200&after_repository_id="+repoPrefix[:len(repoPrefix)-1], nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("bulk HTTP status=%d body=%s", rec.Code, rec.Body.String())
		}
		var payload struct {
			Repositories []struct {
				RepositoryID  string   `json:"repository_id"`
				DefaultOwners []string `json:"default_owners"`
				RuleCount     int      `json:"rule_count"`
			} `json:"repositories"`
			Truncated  bool `json:"truncated"`
			NextCursor struct {
				AfterRepositoryID string `json:"after_repository_id"`
			} `json:"next_cursor"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatalf("decode bulk response: %v", err)
		}
		if !payload.Truncated || payload.NextCursor.AfterRepositoryID == "" {
			t.Fatalf("expected truncated=true with next_cursor on 10k-edge page, got truncated=%v next_cursor=%+v", payload.Truncated, payload.NextCursor)
		}
		// 142 * 70 = 9,940 <= 10,000; repo 143 overflows 10,000 and must be trimmed completely.
		if len(payload.Repositories) != 142 {
			t.Fatalf("trimmed complete repos = %d, want 142 (142*70=9940 <= 10000)", len(payload.Repositories))
		}
		for _, repo := range payload.Repositories {
			if repo.RuleCount != denseEdgesEach {
				t.Fatalf("repo %s rule_count=%d, want complete %d (partial repo leaked)", repo.RepositoryID, repo.RuleCount, denseEdgesEach)
			}
			if len(repo.DefaultOwners) != 2 {
				t.Fatalf("repo %s default_owners=%v, want 2 catch-all co-owners", repo.RepositoryID, repo.DefaultOwners)
			}
		}
	})

	// Before baseline: 200 sequential single-repo reads via legacy OwnershipCyphers.
	beforeSingleStart := time.Now()
	for _, repoID := range allRepoIDs[:200] {
		q := OwnershipCyphers(repoID, codeownersOwnershipNoCursor, "", "", 200)[0]
		if _, err := g.Run(ctx, q.Cypher, q.params); err != nil {
			t.Fatalf("baseline single-repo read %s: %v", repoID, err)
		}
	}
	before200Single := time.Since(beforeSingleStart)
	t.Logf("SCALED_PERF before_vs_after_200_repos before_200_single_queries=%s after_bulk_http_p50=%s after_bulk_http_p95=%s",
		before200Single, afterHTTPP50, afterHTTPP95)

	// 5. Batched 6-OR selector lookup (100 non-canonical slug/name selectors) vs 100 sequential single-selector lookups.
	selectors100 := make([]string, 0, 100)
	for i := 0; i < 100; i++ {
		if i%2 == 0 {
			selectors100 = append(selectors100, fmt.Sprintf("acme/%s-svc-%04d", runPrefix, i*10))
		} else {
			selectors100 = append(selectors100, fmt.Sprintf("%s-svc-%04d", runPrefix, i*10))
		}
	}
	selCypher, selParams := bulkRepositorySelectorsCypher(selectors100, unscoped, codeownersBulkMaxSelectorRows)
	selHits, selOps, selRows := g.profile(t, selCypher, selParams)
	if selRows != 100 {
		t.Fatalf("bulkRepositorySelectorsCypher(100 selectors) returned %d rows, want 100", selRows)
	}
	selP50, selP95 := measureLatencies(t, 2, 10, func() {
		rows, err := g.Run(ctx, selCypher, selParams)
		if err != nil || len(rows) != 100 {
			t.Fatalf("bulk selector run: rows=%d err=%v", len(rows), err)
		}
	})
	if selP95 > p95Budget {
		t.Fatalf("batched 6-OR 100-selector lookup p95=%s exceeded budget %s", selP95, p95Budget)
	}

	beforeSelStart := time.Now()
	for _, sel := range selectors100 {
		c, p := bulkRepositorySelectorsCypher([]string{sel}, unscoped, 10)
		rows, err := g.Run(ctx, c, p)
		if err != nil || len(rows) != 1 {
			t.Fatalf("baseline sequential selector %q: rows=%d err=%v", sel, len(rows), err)
		}
	}
	before100Selectors := time.Since(beforeSelStart)
	t.Logf("SCALED_PERF before_vs_after_100_selectors before_100_sequential=%s after_batched_p50=%s after_batched_p95=%s db_hits=%d ops=%v",
		before100Selectors, selP50, selP95, selHits, selOps)

	// 6. LastMatchOwnerCypher catch-all precedence returning all co-owners in one row.
	lastCypher, lastParams := LastMatchOwnerCypher(allRepoIDs[0])
	lastHits, lastOps, lastRows := g.profile(t, lastCypher, lastParams)
	if lastRows != 1 {
		t.Fatalf("LastMatchOwnerCypher(%s) returned %d rows, want 1", allRepoIDs[0], lastRows)
	}
	lastRes, err := g.RunSingle(ctx, lastCypher, lastParams)
	if err != nil {
		t.Fatalf("LastMatchOwnerCypher RunSingle: %v", err)
	}
	rawOwners, _ := lastRes["owner_refs"].([]any)
	if len(rawOwners) != 2 {
		t.Fatalf("LastMatchOwnerCypher(%s) owner_refs = %#v, want 2 catch-all co-owners", allRepoIDs[0], lastRes["owner_refs"])
	}
	lastP50, lastP95 := measureLatencies(t, 2, 10, func() {
		if _, err := g.Run(ctx, lastCypher, lastParams); err != nil {
			t.Fatalf("LastMatchOwnerCypher run: %v", err)
		}
	})
	t.Logf("SCALED_PERF last_match_owner rows=%d owners=%d db_hits=%d p50=%s p95=%s ops=%v",
		lastRows, len(rawOwners), lastHits, lastP50, lastP95, lastOps)
}
