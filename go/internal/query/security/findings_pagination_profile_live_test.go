// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_nornicdb_answer_truth

// Live Neo4j PROFILE, latency, and pagination exactness proof for
// GET /api/v0/security/findings and GET /api/v0/security/toxic-combinations
// (#12416). Seeds 5,000 :CloudSecurityFinding nodes (linked to :CloudResource
// via :AFFECTS) and 1,000 :ToxicCombinationFinding nodes under production Neo4j
// schema DDL, proving indexed anchors (no NodeByLabelScan/AllNodesScan), exact
// scoped/unscoped counts, handler skip-count on non-truncated pages, and
// max count latency < 250 ms across 1 warmup + 5 measured runs.
package security

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/graph"
	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"
)

const (
	profileCorpusFindingsCount = 5000
	profileCorpusToxicCount    = 1000
	profileCorpusResourceCount = 100
	profileMeasuredRuns        = 5
	profileCountLatencyBudget  = 250 * time.Millisecond
)

type securityLiveClient struct {
	driver   neo4jdriver.DriverWithContext
	database string
	queries  []string
	record   bool
}

func openSecurityLiveClient(t *testing.T) *securityLiveClient {
	t.Helper()
	if backend := strings.TrimSpace(os.Getenv("ESHU_LIVE_GRAPH_BACKEND")); backend != "" && backend != "neo4j" {
		t.Skipf("ESHU_LIVE_GRAPH_BACKEND=%q; security pagination PROFILE proof requires neo4j", backend)
	}
	uri := cmp.Or(strings.TrimSpace(os.Getenv("ESHU_NEO4J_URI")), strings.TrimSpace(os.Getenv("ESHU_CYPHER_BOLT_DSN")))
	if uri == "" {
		t.Fatal("ESHU_NEO4J_URI is required when running -tags live_nornicdb_answer_truth")
	}
	database := cmp.Or(
		strings.TrimSpace(os.Getenv("ESHU_LIVE_GRAPH_DATABASE")),
		strings.TrimSpace(os.Getenv("ESHU_NEO4J_DATABASE")),
		strings.TrimSpace(os.Getenv("ESHU_CYPHER_BOLT_DATABASE")),
		"neo4j",
	)
	authToken := neo4jdriver.NoAuth()
	if user := strings.TrimSpace(os.Getenv("ESHU_NEO4J_USERNAME")); user != "" {
		authToken = neo4jdriver.BasicAuth(user, os.Getenv("ESHU_NEO4J_PASSWORD"), "")
	}
	driver, err := neo4jdriver.NewDriverWithContext(uri, authToken)
	if err != nil {
		t.Fatalf("open Neo4j driver %q: %v", uri, err)
	}
	t.Cleanup(func() { _ = driver.Close(context.Background()) })

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := driver.VerifyConnectivity(ctx); err != nil {
		t.Fatalf("verify Neo4j connectivity %q: %v", uri, err)
	}
	client := &securityLiveClient{driver: driver, database: database}
	if err := graph.EnsureSchemaWithBackendStrict(ctx, client, slog.New(slog.DiscardHandler), graph.SchemaBackendNeo4j); err != nil {
		t.Fatalf("apply production Neo4j schema: %v", err)
	}
	if err := client.execWrite(ctx, "CALL db.awaitIndexes(300)", nil); err != nil {
		t.Fatalf("CALL db.awaitIndexes(300): %v", err)
	}
	return client
}

func (c *securityLiveClient) ExecuteCypher(ctx context.Context, stmt graph.CypherStatement) error {
	return c.execWrite(ctx, stmt.Cypher, stmt.Parameters)
}

func (c *securityLiveClient) execWrite(ctx context.Context, cypher string, params map[string]any) error {
	session := c.driver.NewSession(ctx, neo4jdriver.SessionConfig{AccessMode: neo4jdriver.AccessModeWrite, DatabaseName: c.database})
	defer func() { _ = session.Close(context.Background()) }()
	res, err := session.Run(ctx, cypher, params)
	if err != nil {
		return err
	}
	_, err = res.Consume(ctx)
	return err
}

func (c *securityLiveClient) Run(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	if c.record {
		c.queries = append(c.queries, cypher)
	}
	session := c.driver.NewSession(ctx, neo4jdriver.SessionConfig{AccessMode: neo4jdriver.AccessModeRead, DatabaseName: c.database})
	defer func() { _ = session.Close(context.Background()) }()
	res, err := session.Run(ctx, cypher, params)
	if err != nil {
		return nil, err
	}
	recs, err := res.Collect(ctx)
	if err != nil {
		return nil, err
	}
	rows := make([]map[string]any, 0, len(recs))
	for _, rec := range recs {
		rows = append(rows, rec.AsMap())
	}
	return rows, nil
}

func (c *securityLiveClient) RunSingle(ctx context.Context, cypher string, params map[string]any) (map[string]any, error) {
	rows, err := c.Run(ctx, cypher, params)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}

func (c *securityLiveClient) profile(ctx context.Context, t *testing.T, cypher string, params map[string]any) (ops []string, anchor string, hits int64, rows []map[string]any) {
	t.Helper()
	session := c.driver.NewSession(ctx, neo4jdriver.SessionConfig{AccessMode: neo4jdriver.AccessModeRead, DatabaseName: c.database})
	defer func() { _ = session.Close(context.Background()) }()
	res, err := session.Run(ctx, "PROFILE "+cypher, params)
	if err != nil {
		t.Fatalf("PROFILE failed: %v\nCypher:\n%s", err, cypher)
	}
	recs, err := res.Collect(ctx)
	if err != nil {
		t.Fatalf("collect PROFILE records: %v", err)
	}
	summary, err := res.Consume(ctx)
	if err != nil || summary.Profile() == nil {
		t.Fatalf("consume PROFILE summary: err=%v plan=%v", err, summary)
	}
	var walk func(neo4jdriver.ProfiledPlan)
	walk = func(p neo4jdriver.ProfiledPlan) {
		if p == nil {
			return
		}
		op, _, _ := strings.Cut(p.Operator(), "@")
		ops = append(ops, op)
		if isIndexSeekOp(op) {
			anchor = fmt.Sprintf("%s(%v)", op, p.Arguments()["Details"])
		}
		hits += p.DbHits()
		for _, child := range p.Children() {
			walk(child)
		}
	}
	walk(summary.Profile())
	rows = make([]map[string]any, 0, len(recs))
	for _, rec := range recs {
		rows = append(rows, rec.AsMap())
	}
	return ops, anchor, hits, rows
}

func (c *securityLiveClient) measure(ctx context.Context, t *testing.T, cypher string, params map[string]any) (p50, maxDur time.Duration) {
	t.Helper()
	if _, err := c.Run(ctx, cypher, params); err != nil {
		t.Fatalf("warmup run failed: %v", err)
	}
	durs := make([]time.Duration, 0, profileMeasuredRuns)
	for range profileMeasuredRuns {
		start := time.Now()
		if _, err := c.Run(ctx, cypher, params); err != nil {
			t.Fatalf("measured run failed: %v", err)
		}
		durs = append(durs, time.Since(start))
	}
	slices.Sort(durs)
	return durs[len(durs)/2], durs[len(durs)-1]
}

type seededSecurityCorpus struct {
	findingPrefix, toxicPrefix, resPrefix  string
	accounts, toxicAccounts                []string
	scopePrefix, scopeShared, tScopePrefix string
	wantFindingsActiveAll                  int
	wantFindingsAcc0, wantFindingsGD       int
	wantFindingsCritical, wantFindingsAll3 int
	wantFindingsScope0, wantFindingsShared int
	wantToxicAll, wantToxicAcc0            int
	wantToxicCritProdMin4, wantToxicScope0 int
	wantToxicAcc0CritProdMin4              int
}

func seedScaledSecurityCorpus(ctx context.Context, t *testing.T, client *securityLiveClient) seededSecurityCorpus {
	t.Helper()
	nonce := fmt.Sprintf("p12416-%d", time.Now().UnixNano()%1_000_000_000)
	c := seededSecurityCorpus{
		findingPrefix: "csf:" + nonce + ":", toxicPrefix: "tcf:" + nonce + ":", resPrefix: "cr:" + nonce + ":",
		accounts:      []string{"124160000001", "124160000002", "124160000003", "124160000004", "124160000005"},
		toxicAccounts: []string{"124161000001", "124161000002", "124161000003", "124161000004"},
		scopePrefix:   "aws:sec-scope:" + nonce + ":", scopeShared: "aws:sec-shared:" + nonce, tScopePrefix: "aws:toxic-scope:" + nonce + ":",
	}

	t.Cleanup(func() {
		cleanCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = client.execWrite(cleanCtx, "MATCH (n:CloudSecurityFinding) WHERE n.uid STARTS WITH $p DETACH DELETE n", map[string]any{"p": c.findingPrefix})
		_ = client.execWrite(cleanCtx, "MATCH (n:ToxicCombinationFinding) WHERE n.uid STARTS WITH $p DETACH DELETE n", map[string]any{"p": c.toxicPrefix})
		_ = client.execWrite(cleanCtx, "MATCH (n:CloudResource) WHERE n.uid STARTS WITH $p DETACH DELETE n", map[string]any{"p": c.resPrefix})
	})

	if err := client.execWrite(ctx, `UNWIND range(0, $n - 1) AS i
WITH i, $res_prefix + right('000' + toString(i), 3) AS uid, $accounts[i % size($accounts)] AS acc
CREATE (:CloudResource {uid: uid, id: uid, arn: 'arn:aws:ec2:us-east-1:' + acc + ':instance/i-' + right('00000' + toString(i), 5), resource_id: 'i-' + right('00000' + toString(i), 5), resource_type: 'aws_ec2_instance'})`,
		map[string]any{"n": profileCorpusResourceCount, "res_prefix": c.resPrefix, "accounts": c.accounts}); err != nil {
		t.Fatalf("seed CloudResource nodes: %v", err)
	}

	for i := range profileCorpusFindingsCount {
		if i%20 >= 17 {
			continue
		}
		c.wantFindingsActiveAll++
		isAcc0, isCrit, srcIdx := i%len(c.accounts) == 0, (i/5)%5 == 0, (i/25)%4
		isGD := srcIdx == 0 || (srcIdx == 1 && i%2 == 0)
		if isAcc0 {
			c.wantFindingsAcc0++
			c.wantFindingsScope0++
		}
		if isGD {
			c.wantFindingsGD++
		}
		if isCrit {
			c.wantFindingsCritical++
		}
		if isAcc0 && isGD && isCrit {
			c.wantFindingsAll3++
		}
		if i%10 == 1 {
			c.wantFindingsShared++
		}
	}
	findingParams := map[string]any{
		"accounts": c.accounts, "prefix": c.findingPrefix, "nonce": nonce,
		"scope_prefix": c.scopePrefix, "scope_shared": c.scopeShared, "res_prefix": c.resPrefix, "res_count": profileCorpusResourceCount,
	}
	for start := 0; start < profileCorpusFindingsCount; start += 1000 {
		findingParams["start"], findingParams["end"] = start, min(start+1000, profileCorpusFindingsCount)-1
		if err := client.execWrite(ctx, `UNWIND range($start, $end) AS i
WITH i, $accounts[i % 5] AS acc, ['CRITICAL','HIGH','MEDIUM','LOW','INFORMATIONAL'][(i/5)%5] AS sev, [5,4,3,2,1][(i/5)%5] AS sev_rank,
  ['guardduty','securityhub','inspector','macie'][(i/25)%4] AS src,
  CASE WHEN i % 20 < 17 THEN 'ACTIVE' WHEN i % 20 < 19 THEN 'ARCHIVED' ELSE 'SUPPRESSED' END AS state,
  $scope_prefix + toString(i % 5) AS primary_scope
MATCH (r:CloudResource {uid: $res_prefix + right('000' + toString(i % $res_count), 3)})
CREATE (:CloudSecurityFinding {
  uid: $prefix + right('00000' + toString(i), 5), scope_id: primary_scope,
  scope_ids: CASE WHEN i % 10 = 1 THEN [primary_scope, $scope_shared] ELSE [primary_scope] END,
  provider: 'aws', source_service: src,
  source_services: CASE WHEN src = 'securityhub' AND i % 2 = 0 THEN ['securityhub', 'guardduty'] ELSE [src] END,
  account_id: acc, region: ['us-east-1', 'us-west-2'][i % 2],
  finding_id: 'fid-' + right('00000' + toString(i), 5), dedup_key: 'dk:' + $nonce + ':' + right('00000' + toString(i), 5),
  finding_type: 'UnauthorizedAccess:EC2/SSHBruteForce', severity_label: sev, severity_rank: sev_rank, record_state: state,
  category: ['network', 'iam', 'malware', 'data'][i % 4], title: 'Finding ' + right('00000' + toString(i), 5),
  last_seen_at: '2026-12-01T00:' + right('00' + toString((i / 60) % 60), 2) + ':' + right('00' + toString(i % 60), 2) + 'Z'
})-[:AFFECTS]->(r)`, findingParams); err != nil {
			t.Fatalf("seed CloudSecurityFinding batch [%d]: %v", start, err)
		}
	}

	for i := range profileCorpusToxicCount {
		c.wantToxicAll++
		isAcc0 := i%len(c.toxicAccounts) == 0
		if isAcc0 {
			c.wantToxicAcc0++
			c.wantToxicScope0++
		}
		if (i/4)%4 == 0 && (i/16)%3 == 0 && 2+(i%5) >= 4 {
			c.wantToxicCritProdMin4++
			if isAcc0 {
				c.wantToxicAcc0CritProdMin4++
			}
		}
	}
	if err := client.execWrite(ctx, `UNWIND range(0, $n - 1) AS i
WITH i, $res_prefix + right('000' + toString(i % $res_count), 3) AS host_uid
CREATE (:ToxicCombinationFinding {
  uid: $prefix + right('0000' + toString(i), 4), scope_id: $tscope_prefix + toString(i % 4),
  rule_id: 'internet_exposed_imdsv1', title: 'Toxic finding ' + right('0000' + toString(i), 4),
  severity: ['critical','high','medium','low'][(i/4)%4], risk_score: 50 + (i % 50), factor_count: 2 + (i % 5),
  factors_json: '[]', evidence_ids: ['ev-1'], omitted_collectors: [], host_uid: host_uid,
  host_resource_id: 'i-' + right('00000' + toString(i % $res_count), 5),
  host_name: 'host-' + right('000' + toString(i % $res_count), 3),
  account_id: $accounts[i % 4], region: 'us-east-1', environment: ['prod','staging','dev'][(i/16)%3]
})`, map[string]any{
		"n": profileCorpusToxicCount, "prefix": c.toxicPrefix, "tscope_prefix": c.tScopePrefix,
		"accounts": c.toxicAccounts, "res_prefix": c.resPrefix, "res_count": profileCorpusResourceCount,
	}); err != nil {
		t.Fatalf("seed ToxicCombinationFinding nodes: %v", err)
	}
	// Refresh index selectivity stats after bulk seeding so Neo4j's planner sees
	// steady-state cardinality instead of empty-index stats.
	for _, stmt := range []string{"CALL db.awaitIndexes(300)", "CALL db.resampleOutdatedIndexes()"} {
		if err := client.execWrite(ctx, stmt, nil); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	return c
}

func isIndexSeekOp(op string) bool {
	return op == "NodeIndexSeek" || op == "NodeIndexSeekByRange" ||
		op == "NodeUniqueIndexSeek" || op == "NodeUniqueIndexSeekByRange"
}

func assertIndexedPlan(t *testing.T, name string, ops []string) {
	t.Helper()
	for _, forbidden := range []string{"NodeByLabelScan", "AllNodesScan"} {
		if slices.Contains(ops, forbidden) {
			t.Fatalf("%s PROFILE fell back to %s: %v", name, forbidden, ops)
		}
	}
	if !slices.ContainsFunc(ops, isIndexSeekOp) {
		t.Fatalf("%s PROFILE missing indexed anchor (NodeIndexSeek/NodeIndexSeekByRange): %v", name, ops)
	}
}

type securityProfileCase struct {
	name, cypher string
	params       map[string]any
	isCount      bool
	wantCount    int
}

func buildSecurityProfileCases(corpus seededSecurityCorpus) []securityProfileCase {
	unscoped := querycontract.RepositoryAccessFilter{AllScopes: true}
	scopedF0 := querycontract.RepositoryAccessFilter{AllowedScopeIDs: []string{corpus.scopePrefix + "0"}}
	scopedFShared := querycontract.RepositoryAccessFilter{AllowedScopeIDs: []string{corpus.scopeShared}}
	scopedT0 := querycontract.RepositoryAccessFilter{AllowedScopeIDs: []string{corpus.tScopePrefix + "0"}}
	minFour := 4
	fActive := func(f SecurityFindingsFilters) parsedFindingsQuery {
		f.Status = "ACTIVE"
		return parsedFindingsQuery{Filters: f, Limit: 50}
	}
	var cases []securityProfileCase
	addF := func(name string, access querycontract.RepositoryAccessFilter, filters SecurityFindingsFilters, want int, withPage bool) {
		pq := fActive(filters)
		cc, cp := buildCloudSecurityFindingsCountQuery(access, pq)
		cases = append(cases, securityProfileCase{name: name + "_count", cypher: cc, params: cp, isCount: true, wantCount: want})
		if withPage {
			pc, pp := buildCloudSecurityFindingsQuery(access, pq)
			cases = append(cases, securityProfileCase{name: name + "_page", cypher: pc, params: pp, wantCount: min(want, pq.Limit+1)})
		}
	}
	addT := func(name string, access querycontract.RepositoryAccessFilter, filters Filters, want int, withPage bool) {
		pq := parsedQuery{Filters: filters, Limit: 25}
		cc, cp := buildToxicCombinationsCountQuery(access, pq)
		cases = append(cases, securityProfileCase{name: name + "_count", cypher: cc, params: cp, isCount: true, wantCount: want})
		if withPage {
			pc, pp := buildToxicCombinationsQuery(access, pq)
			cases = append(cases, securityProfileCase{name: name + "_page", cypher: pc, params: pp, wantCount: min(want, pq.Limit+1)})
		}
	}

	addF("findings_unfiltered", unscoped, SecurityFindingsFilters{}, corpus.wantFindingsActiveAll, true)
	addF("findings_account", unscoped, SecurityFindingsFilters{AccountID: corpus.accounts[0]}, corpus.wantFindingsAcc0, true)
	addF("findings_source_service", unscoped, SecurityFindingsFilters{SourceService: "guardduty"}, corpus.wantFindingsGD, false)
	addF("findings_severity", unscoped, SecurityFindingsFilters{Severity: "CRITICAL"}, corpus.wantFindingsCritical, false)
	addF("findings_account_source_sev", unscoped, SecurityFindingsFilters{AccountID: corpus.accounts[0], SourceService: "guardduty", Severity: "CRITICAL"}, corpus.wantFindingsAll3, true)
	addF("findings_scoped", scopedF0, SecurityFindingsFilters{}, corpus.wantFindingsScope0, true)
	addF("findings_scoped_multi_scope", scopedFShared, SecurityFindingsFilters{}, corpus.wantFindingsShared, false)

	addT("toxic_unfiltered", unscoped, Filters{}, corpus.wantToxicAll, true)
	addT("toxic_account", unscoped, Filters{Account: corpus.toxicAccounts[0]}, corpus.wantToxicAcc0, true)
	addT("toxic_sev_env_minfactors", unscoped, Filters{Severity: "critical", Environment: "prod", MinFactors: &minFour}, corpus.wantToxicCritProdMin4, false)
	addT("toxic_scoped", scopedT0, Filters{}, corpus.wantToxicScope0, true)
	return cases
}

func TestLiveNeo4jSecurityPaginationProfileAndBudget(t *testing.T) {
	client := openSecurityLiveClient(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	corpus := seedScaledSecurityCorpus(ctx, t, client)
	cases := buildSecurityProfileCases(corpus)

	t.Run("profile_plans_counts_and_latency_budget", func(t *testing.T) {
		for _, tc := range cases {
			ops, anchor, dbHits, rows := client.profile(ctx, t, tc.cypher, tc.params)
			assertIndexedPlan(t, tc.name, ops)
			if tc.isCount {
				got, ok := extractCypherCount(rows)
				if !ok || got != tc.wantCount {
					t.Fatalf("%s count = (%d, %v), want (%d, true)", tc.name, got, ok, tc.wantCount)
				}
			} else if len(rows) != tc.wantCount {
				t.Fatalf("%s page rows = %d, want %d", tc.name, len(rows), tc.wantCount)
			}
			p50, maxDur := client.measure(ctx, t, tc.cypher, tc.params)
			t.Logf("PROFILE %-34s count=%-5d p50=%6.2fms max=%6.2fms dbHits=%-7d anchor=%s",
				tc.name, tc.wantCount, float64(p50.Microseconds())/1000.0, float64(maxDur.Microseconds())/1000.0, dbHits, anchor)
			if tc.isCount && maxDur >= profileCountLatencyBudget {
				t.Fatalf("%s max latency %v >= budget %v", tc.name, maxDur, profileCountLatencyBudget)
			}
		}
	})

	t.Run("handler_end_to_end_pagination_and_scope_isolation", func(t *testing.T) {
		verifyHandlerEndToEndPagination(ctx, t, client, corpus)
	})
}

func verifyHandlerEndToEndPagination(ctx context.Context, t *testing.T, client *securityLiveClient, corpus seededSecurityCorpus) {
	t.Helper()
	h := &Handler{Neo4j: client, Profile: querycontract.ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	h.Mount(mux)

	doGet := func(rawURL string, authCtx *auth.AuthContext, dst any) bool {
		t.Helper()
		client.queries, client.record = nil, true
		defer func() { client.record = false }()
		req := httptest.NewRequest(http.MethodGet, rawURL, nil)
		req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		if authCtx != nil {
			req = req.WithContext(auth.ContextWithAuthContext(ctx, *authCtx))
		} else {
			req = req.WithContext(ctx)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status=%d body=%s", rawURL, rec.Code, rec.Body.String())
		}
		if err := json.Unmarshal(rec.Body.Bytes(), dst); err != nil {
			t.Fatalf("unmarshal %s: %v", rawURL, err)
		}
		return slices.ContainsFunc(client.queries, func(q string) bool { return strings.Contains(q, "RETURN count(f) AS total") })
	}
	assertPage := func(name string, gotCount int, gotTrunc bool, gotMeta pagination.Metadata, gotRanCount bool, wantCount int, wantTrunc bool, wantTotal int, wantRanCount bool) {
		t.Helper()
		if gotCount != wantCount || gotTrunc != wantTrunc || gotMeta.TotalCountAccuracy != pagination.AccuracyExact || gotMeta.TotalCount != wantTotal || gotRanCount != wantRanCount {
			t.Fatalf("%s mismatch: count=%d(want %d) trunc=%v(want %v) acc=%q total=%d(want %d) ranCount=%v(want %v)",
				name, gotCount, wantCount, gotTrunc, wantTrunc, gotMeta.TotalCountAccuracy, gotMeta.TotalCount, wantTotal, gotRanCount, wantRanCount)
		}
	}

	var fEnv struct {
		Data SecurityFindingsResponse `json:"data"`
	}
	ran := doGet("/api/v0/security/findings?limit=10&account_id="+corpus.accounts[0], nil, &fEnv)
	assertPage("findings_truncated", fEnv.Data.Count, fEnv.Data.Truncated, fEnv.Data.Pagination, ran, 10, true, corpus.wantFindingsAcc0, true)
	if len(fEnv.Data.Findings) == 0 || len(fEnv.Data.Findings[0].AffectedResources) == 0 {
		t.Fatalf("expected hydrated AFFECTS CloudResource on findings page")
	}

	fEnv.Data = SecurityFindingsResponse{}
	ran = doGet("/api/v0/security/findings?limit=200&account_id="+corpus.accounts[0]+"&source_service=guardduty&severity=CRITICAL", nil, &fEnv)
	assertPage("findings_non_truncated", fEnv.Data.Count, fEnv.Data.Truncated, fEnv.Data.Pagination, ran, corpus.wantFindingsAll3, false, corpus.wantFindingsAll3, false)

	fEnv.Data = SecurityFindingsResponse{}
	ran = doGet("/api/v0/security/findings?limit=10", &auth.AuthContext{Mode: auth.AuthModeScoped, AllowedScopeIDs: []string{corpus.scopePrefix + "0"}}, &fEnv)
	assertPage("findings_scoped", fEnv.Data.Count, fEnv.Data.Truncated, fEnv.Data.Pagination, ran, 10, true, corpus.wantFindingsScope0, true)
	for _, item := range fEnv.Data.Findings {
		if !fEnv.Data.Scoped || item.AccountID != corpus.accounts[0] {
			t.Fatalf("scoped findings leaked foreign account %q (scoped=%v)", item.AccountID, fEnv.Data.Scoped)
		}
	}

	var tEnv struct {
		Data ListResponse `json:"data"`
	}
	ran = doGet("/api/v0/security/toxic-combinations?limit=10&account="+corpus.toxicAccounts[0], nil, &tEnv)
	assertPage("toxic_truncated", tEnv.Data.Count, tEnv.Data.Truncated, tEnv.Data.Pagination, ran, 10, true, corpus.wantToxicAcc0, true)

	tEnv.Data = ListResponse{}
	ran = doGet("/api/v0/security/toxic-combinations?limit=100&account="+corpus.toxicAccounts[0]+"&severity=critical&environment=prod&min_factors=4", nil, &tEnv)
	assertPage("toxic_non_truncated", tEnv.Data.Count, tEnv.Data.Truncated, tEnv.Data.Pagination, ran, corpus.wantToxicAcc0CritProdMin4, false, corpus.wantToxicAcc0CritProdMin4, false)

	tEnv.Data = ListResponse{}
	ran = doGet("/api/v0/security/toxic-combinations?limit=10", &auth.AuthContext{Mode: auth.AuthModeScoped, AllowedScopeIDs: []string{corpus.tScopePrefix + "0"}}, &tEnv)
	assertPage("toxic_scoped", tEnv.Data.Count, tEnv.Data.Truncated, tEnv.Data.Pagination, ran, 10, true, corpus.wantToxicScope0, true)
	for _, item := range tEnv.Data.Findings {
		if !tEnv.Data.Scoped || item.Host.AccountID != corpus.toxicAccounts[0] {
			t.Fatalf("scoped toxic leaked foreign account %q (scoped=%v)", item.Host.AccountID, tEnv.Data.Scoped)
		}
	}
}
