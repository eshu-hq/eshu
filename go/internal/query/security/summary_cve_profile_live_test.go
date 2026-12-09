// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_nornicdb_answer_truth

package security

import (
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
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"
)

const (
	profileCorpusTotalFindings  = 5000
	profileTargetCVE            = "CVE-2026-912417"
	profileSummaryMaxBudget     = 250 * time.Millisecond
	profileCorrelationMaxBudget = 500 * time.Millisecond
)

type securityProfileRunner struct {
	driver   neo4jdriver.DriverWithContext
	database string
}

type profiledPlanSummary struct {
	ops, seekDetails, scanOps []string
	totalDBHits               int64
}

type seededSecurityCorpus struct {
	prefix, scopeAllowed, accountAllowed      string
	hostAllowed1, hostAllowed2, hostOther     string
	toxicAllowedUID, toxicOtherUID            string
	expectedActiveTotal, expectedScopedActive int
	expectedCVEUIDsAll, expectedCVEUIDsScope  []string
}

func firstNonEmptyEnv(fallback string, keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	return fallback
}

func openSecurityProfileRunner(t *testing.T) *securityProfileRunner {
	t.Helper()
	if liveBackend := strings.TrimSpace(os.Getenv("ESHU_LIVE_GRAPH_BACKEND")); liveBackend != "" && liveBackend != "neo4j" {
		t.Skipf("ESHU_LIVE_GRAPH_BACKEND = %q; Neo4j PROFILE proof runs on Neo4j only", liveBackend)
	}
	dsn := firstNonEmptyEnv("", "ESHU_NEO4J_URI", "ESHU_CYPHER_BOLT_DSN")
	if dsn == "" {
		t.Fatalf("ESHU_NEO4J_URI/ESHU_CYPHER_BOLT_DSN must be set when running -tags live_nornicdb_answer_truth")
	}
	authToken := neo4jdriver.NoAuth()
	if u := strings.TrimSpace(os.Getenv("ESHU_NEO4J_USERNAME")); u != "" {
		authToken = neo4jdriver.BasicAuth(u, os.Getenv("ESHU_NEO4J_PASSWORD"), "")
	}
	driver, err := neo4jdriver.NewDriverWithContext(dsn, authToken)
	if err != nil {
		t.Fatalf("open bolt driver %q: %v", dsn, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := driver.VerifyConnectivity(ctx); err != nil {
		_ = driver.Close(ctx)
		t.Fatalf("verify bolt connectivity %q: %v", dsn, err)
	}
	t.Cleanup(func() { _ = driver.Close(context.Background()) })
	return &securityProfileRunner{driver: driver, database: firstNonEmptyEnv("neo4j", "ESHU_LIVE_GRAPH_DATABASE", "ESHU_NEO4J_DATABASE", "ESHU_CYPHER_BOLT_DATABASE")}
}

func (r *securityProfileRunner) ExecuteCypher(ctx context.Context, stmt graph.CypherStatement) error {
	session := r.driver.NewSession(ctx, neo4jdriver.SessionConfig{AccessMode: neo4jdriver.AccessModeWrite, DatabaseName: r.database})
	defer func() { _ = session.Close(ctx) }()
	res, err := session.Run(ctx, stmt.Cypher, stmt.Parameters)
	if err != nil {
		return err
	}
	_, err = res.Consume(ctx)
	return err
}

func (r *securityProfileRunner) Run(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	session := r.driver.NewSession(ctx, neo4jdriver.SessionConfig{AccessMode: neo4jdriver.AccessModeRead, DatabaseName: r.database})
	defer func() { _ = session.Close(ctx) }()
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

func (r *securityProfileRunner) RunSingle(ctx context.Context, cypher string, params map[string]any) (map[string]any, error) {
	rows, err := r.Run(ctx, cypher, params)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}

func (r *securityProfileRunner) profileRead(ctx context.Context, cypher string, params map[string]any) (profiledPlanSummary, error) {
	session := r.driver.NewSession(ctx, neo4jdriver.SessionConfig{AccessMode: neo4jdriver.AccessModeRead, DatabaseName: r.database})
	defer func() { _ = session.Close(ctx) }()
	res, err := session.Run(ctx, "PROFILE "+cypher, params)
	if err != nil {
		return profiledPlanSummary{}, err
	}
	if _, err := res.Collect(ctx); err != nil {
		return profiledPlanSummary{}, err
	}
	summary, err := res.Consume(ctx)
	if err != nil {
		return profiledPlanSummary{}, err
	}
	profile := summary.Profile()
	if profile == nil {
		return profiledPlanSummary{}, fmt.Errorf("missing Neo4j profile output")
	}
	var out profiledPlanSummary
	var walk func(p neo4jdriver.ProfiledPlan)
	walk = func(p neo4jdriver.ProfiledPlan) {
		op := p.Operator()
		out.totalDBHits += p.DbHits()
		out.ops = append(out.ops, fmt.Sprintf("%s(hits=%d,rows=%d)", op, p.DbHits(), p.Records()))
		if strings.Contains(op, "NodeIndexSeek") || strings.Contains(op, "NodeUniqueIndexSeek") {
			out.seekDetails = append(out.seekDetails, fmt.Sprint(p.Arguments()["Details"]))
		}
		if strings.Contains(op, "NodeByLabelScan") || strings.Contains(op, "AllNodesScan") || strings.Contains(op, "NodeIndexScan") {
			out.scanOps = append(out.scanOps, op)
		}
		for _, child := range p.Children() {
			walk(child)
		}
	}
	walk(profile)
	return out, nil
}

func measureLatencies(t *testing.T, fn func() error) (p50, maxDur time.Duration) {
	t.Helper()
	if err := fn(); err != nil { // 1 warmup run
		t.Fatalf("warmup run failed: %v", err)
	}
	samples := make([]time.Duration, 0, 5)
	for i := 0; i < 5; i++ {
		start := time.Now()
		if err := fn(); err != nil {
			t.Fatalf("measured run %d failed: %v", i, err)
		}
		samples = append(samples, time.Since(start))
	}
	slices.Sort(samples)
	return samples[len(samples)/2], samples[len(samples)-1]
}

func seedScaledSecurityCorpus(ctx context.Context, t *testing.T, r *securityProfileRunner) seededSecurityCorpus {
	t.Helper()
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	prefix := "prof12417-" + suffix + "-"
	accountAllowed := "12417000"
	accounts := []string{accountAllowed, "12417001", "12417002", "12417003", "12417004", "12417005", "12417006", "12417007"}
	scopes := make([]string, len(accounts))
	for i, acct := range accounts {
		scopes[i] = fmt.Sprintf("aws:%s:us-east-1:sec:%s", acct, suffix)
	}
	scopeAllowed, scopeOther := scopes[0], scopes[1]
	hostAllowed1, hostAllowed2, hostOther := prefix+"res-a1", prefix+"res-a2", prefix+"res-o1"
	toxicAllowedUID, toxicOtherUID := prefix+"tcf-a1", prefix+"tcf-o1"

	mustExec := func(label, cypher string, params map[string]any) {
		if err := r.ExecuteCypher(ctx, graph.CypherStatement{Cypher: cypher, Parameters: params}); err != nil {
			t.Fatalf("%s: %v", label, err)
		}
	}
	cleanup := func() {
		cleanCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		for _, label := range []string{"CloudSecurityFinding", "ToxicCombinationFinding", "CloudResource"} {
			_ = r.ExecuteCypher(cleanCtx, graph.CypherStatement{
				Cypher: fmt.Sprintf("MATCH (n:%s) WHERE n.uid STARTS WITH $p DETACH DELETE n", label), Parameters: map[string]any{"p": prefix},
			})
		}
	}
	cleanup()
	t.Cleanup(cleanup)

	const bgCount = 4992
	mustExec("seed background findings", `UNWIND range(0, $last) AS i
WITH i, $accounts[i % size($accounts)] AS acct, $scopes[i % size($scopes)] AS sid,
     $severities[i % size($severities)] AS sev, $ranks[i % size($ranks)] AS rank,
     $sources[i % size($sources)] AS src, $categories[i % size($categories)] AS cat
CREATE (:CloudSecurityFinding {
  uid: $p + 'bg-' + toString(i), provider: 'aws', region: 'us-east-1',
  source_service: src, source_services: CASE WHEN i % 5 = 0 THEN [src, 'securityhub'] ELSE [src] END,
  scope_id: sid, scope_ids: [sid], account_id: acct,
  finding_id: 'fid-' + toString(i), dedup_key: 'dk-' + toString(i),
  finding_type: 'BG_FINDING_TYPE_' + toString(i % 260),
  severity_label: sev, severity_rank: rank, record_state: 'ACTIVE', category: cat,
  title: 'BG finding ' + toString(i), last_seen_at: '2026-12-09T00:00:00Z',
  cve_id: 'CVE-2025-' + toString(10000 + (i % 500)),
  exploit_available: (i % 10 = 0), fix_available: (i % 3 = 0)
})`, map[string]any{
		"p": prefix, "last": bgCount - 1, "accounts": accounts, "scopes": scopes,
		"severities": []string{"CRITICAL", "HIGH", "MEDIUM", "LOW", "INFORMATIONAL"}, "ranks": []int{5, 4, 3, 2, 1},
		"sources": []string{"securityhub", "inspector2", "guardduty", "macie"}, "categories": []string{"vulnerability", "misconfiguration", "threat", "data"},
	})

	mustExec("seed hosts", `UNWIND $hosts AS h MERGE (res:CloudResource {uid: h.uid}) SET res.arn = h.arn, res.resource_id = h.rid, res.resource_type = 'aws_ec2_instance'`,
		map[string]any{"hosts": []map[string]any{
			{"uid": hostAllowed1, "arn": "arn:aws:ec2:us-east-1:12417000:instance/i-a1", "rid": "i-a1"},
			{"uid": hostAllowed2, "arn": "arn:aws:ec2:us-east-1:12417000:instance/i-a2", "rid": "i-a2"},
			{"uid": hostOther, "arn": "arn:aws:ec2:us-east-1:12417001:instance/i-o1", "rid": "i-o1"},
		}})

	// 8 target-CVE findings (7 ACTIVE + 1 ARCHIVED) -> 5,000 CloudSecurityFinding nodes total.
	var allCVE, scopedCVE []string
	targetRows := make([]map[string]any, 0, 8)
	addTarget := func(uid, scope, acct, src, ftype, cve, state, host string) {
		targetRows = append(targetRows, map[string]any{
			"uid": uid, "scope_id": scope, "account_id": acct, "source_service": src,
			"finding_type": ftype, "cve_id": cve, "record_state": state, "host_uid": host,
		})
		if state == "ACTIVE" {
			allCVE = append(allCVE, uid)
			if scope == scopeAllowed {
				scopedCVE = append(scopedCVE, uid)
			}
		}
	}
	const shType, inspType = "Software and Configuration Checks/Vulnerabilities", "PACKAGE_VULNERABILITY/" + profileTargetCVE
	addTarget(prefix+"cve-prop-a1", scopeAllowed, accountAllowed, "securityhub", shType, profileTargetCVE, "ACTIVE", hostAllowed1)
	addTarget(prefix+"cve-prop-a2", scopeAllowed, accountAllowed, "securityhub", shType, profileTargetCVE, "ACTIVE", hostAllowed2)
	addTarget(prefix+"cve-prop-o1", scopeOther, "12417001", "securityhub", shType, profileTargetCVE, "ACTIVE", hostOther)
	addTarget(prefix+"cve-insp-a1", scopeAllowed, accountAllowed, "inspector2", inspType, "", "ACTIVE", hostAllowed1)
	addTarget(prefix+"cve-insp-a2", scopeAllowed, accountAllowed, "inspector2", inspType, "", "ACTIVE", hostAllowed2)
	addTarget(prefix+"cve-insp-o1", scopeOther, "12417001", "inspector2", inspType, "", "ACTIVE", hostOther)
	addTarget(prefix+"cve-both-a1", scopeAllowed, accountAllowed, "inspector2", inspType, profileTargetCVE, "ACTIVE", hostAllowed1)
	addTarget(prefix+"cve-arch-a1", scopeAllowed, accountAllowed, "securityhub", shType, profileTargetCVE, "ARCHIVED", hostAllowed1)
	mustExec("seed target CVE findings", `UNWIND $rows AS row
CREATE (f:CloudSecurityFinding {
  uid: row.uid, provider: 'aws', source_service: row.source_service, source_services: [row.source_service],
  scope_id: row.scope_id, scope_ids: [row.scope_id], account_id: row.account_id, region: 'us-east-1',
  finding_id: row.uid, dedup_key: row.uid, finding_type: row.finding_type, severity_label: 'CRITICAL',
  severity_rank: 5, record_state: row.record_state, category: 'vulnerability', title: 'Target ' + row.uid,
  last_seen_at: '2026-12-09T01:00:00Z', cve_id: row.cve_id, exploit_available: true, fix_available: true
})
WITH f, row MATCH (res:CloudResource {uid: row.host_uid})
CREATE (f)-[:AFFECTS {resource_type: 'aws_ec2_instance'}]->(res)`, map[string]any{"rows": targetRows})

	mustExec("seed background toxic findings", `UNWIND range(0, 199) AS i
CREATE (:ToxicCombinationFinding {
  uid: $p + 'tcf-bg-' + toString(i), rule_id: 'internet_exposed_imdsv1', title: 'BG toxic',
  severity: 'high', risk_score: 70, factor_count: 2, host_uid: $p + 'res-bg-' + toString(i),
  host_arn: '', account_id: $accounts[i % size($accounts)], region: 'us-east-1', scope_id: $scopes[i % size($scopes)]
})`, map[string]any{"p": prefix, "accounts": accounts, "scopes": scopes})

	mustExec("seed target toxic findings", `CREATE
  (:ToxicCombinationFinding {uid: $u1, rule_id: 'internet_exposed_cve_host', title: 'Exposed allowed host', severity: 'critical', risk_score: 98, factor_count: 4, host_uid: $h1, host_arn: 'arn:aws:ec2:us-east-1:12417000:instance/i-a1', account_id: $a1, region: 'us-east-1', scope_id: $s1}),
  (:ToxicCombinationFinding {uid: $u2, rule_id: 'internet_exposed_cve_host', title: 'Exposed foreign host', severity: 'critical', risk_score: 95, factor_count: 3, host_uid: $h2, host_arn: 'arn:aws:ec2:us-east-1:12417001:instance/i-o1', account_id: '12417001', region: 'us-east-1', scope_id: $s2})`,
		map[string]any{"u1": toxicAllowedUID, "h1": hostAllowed1, "a1": accountAllowed, "s1": scopeAllowed, "u2": toxicOtherUID, "h2": hostOther, "s2": scopeOther})

	slices.Sort(allCVE)
	slices.Sort(scopedCVE)
	return seededSecurityCorpus{
		prefix: prefix, scopeAllowed: scopeAllowed, accountAllowed: accountAllowed,
		hostAllowed1: hostAllowed1, hostAllowed2: hostAllowed2, hostOther: hostOther,
		toxicAllowedUID: toxicAllowedUID, toxicOtherUID: toxicOtherUID,
		expectedActiveTotal: bgCount + len(allCVE), expectedScopedActive: (bgCount / len(scopes)) + len(scopedCVE),
		expectedCVEUIDsAll: allCVE, expectedCVEUIDsScope: scopedCVE,
	}
}

func assertPlanIndexSeeks(t *testing.T, label string, plan profiledPlanSummary, mustAll, mustAny []string) {
	t.Helper()
	if len(plan.scanOps) > 0 {
		t.Fatalf("%s PROFILE used scan %v; ops=%s", label, plan.scanOps, strings.Join(plan.ops, " -> "))
	}
	if len(plan.seekDetails) == 0 {
		t.Fatalf("%s PROFILE had zero NodeIndexSeek operators; ops=%s", label, strings.Join(plan.ops, " -> "))
	}
	joined := strings.Join(plan.seekDetails, " | ")
	for _, want := range mustAll {
		if !strings.Contains(joined, want) {
			t.Fatalf("%s PROFILE missing required seek %q; seeks=%s; ops=%s", label, want, joined, strings.Join(plan.ops, " -> "))
		}
	}
	if len(mustAny) > 0 && !slices.ContainsFunc(mustAny, func(w string) bool { return strings.Contains(joined, w) }) {
		t.Fatalf("%s PROFILE missing any seek of %v; seeks=%s; ops=%s", label, mustAny, joined, strings.Join(plan.ops, " -> "))
	}
}

func assertRequiredIndexesOnline(ctx context.Context, t *testing.T, r *securityProfileRunner) {
	t.Helper()
	want := []string{
		"cloud_security_finding_cve_id", "cloud_security_finding_finding_type",
		"cloud_security_finding_record_state", "cloud_security_finding_account_id",
		"cloud_security_finding_scope_id", "toxic_combination_finding_host_uid", "toxic_combination_finding_scope_id",
	}
	rows, err := r.Run(ctx, `SHOW INDEXES YIELD name, state WHERE name IN $names RETURN name, state`, map[string]any{"names": want})
	if err != nil {
		t.Fatalf("SHOW INDEXES: %v", err)
	}
	online := make(map[string]string, len(rows))
	for _, row := range rows {
		online[stringValue(row["name"])] = stringValue(row["state"])
	}
	for _, name := range want {
		if online[name] != "ONLINE" {
			t.Fatalf("required Neo4j index %q state = %q, want ONLINE", name, online[name])
		}
	}
}

// TestLiveNeo4jSecuritySummaryAndCVECorrelationProfile proves production Neo4j
// index-seek plans (zero NodeByLabelScan/AllNodesScan), exact cross-source CVE
// correlation and scoped-grant isolation, <= 4 KiB summary byte-budget
// enforcement, and p50/max latency budgets at 5,000 CloudSecurityFinding nodes.
func TestLiveNeo4jSecuritySummaryAndCVECorrelationProfile(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	runner := openSecurityProfileRunner(t)
	if err := graph.EnsureSchemaWithBackendStrict(ctx, runner, slog.New(slog.DiscardHandler), graph.SchemaBackendNeo4j); err != nil {
		t.Fatalf("graph.EnsureSchemaWithBackendStrict(neo4j): %v", err)
	}
	if err := runner.ExecuteCypher(ctx, graph.CypherStatement{Cypher: `CALL db.awaitIndexes(300)`}); err != nil {
		t.Fatalf("CALL db.awaitIndexes(300): %v", err)
	}
	assertRequiredIndexesOnline(ctx, t, runner)
	seedStart := time.Now()
	corpus := seedScaledSecurityCorpus(ctx, t, runner)
	if err := runner.ExecuteCypher(ctx, graph.CypherStatement{Cypher: `CALL db.resampleOutdatedIndexes()`}); err != nil {
		t.Fatalf("CALL db.resampleOutdatedIndexes(): %v", err)
	}
	t.Logf("seeded %d CloudSecurityFinding nodes (+ 3 CloudResource + 202 ToxicCombinationFinding) in %s",
		profileCorpusTotalFindings, time.Since(seedStart).Round(time.Millisecond))
	countRow, err := runner.RunSingle(ctx, `MATCH (f:CloudSecurityFinding) WHERE f.uid STARTS WITH $p RETURN count(f) AS n`, map[string]any{"p": corpus.prefix})
	if err != nil || intValue(countRow["n"]) != profileCorpusTotalFindings {
		t.Fatalf("seeded CloudSecurityFinding count = %v (err=%v), want %d", countRow["n"], err, profileCorpusTotalFindings)
	}

	unscoped := querycontract.RepositoryAccessFilter{AllScopes: true}
	scoped := querycontract.RepositoryAccessFilter{AllowedScopeIDs: []string{corpus.scopeAllowed}}
	sumSeeks := []string{"CloudSecurityFinding(record_state)", "CloudSecurityFinding(account_id)", "CloudSecurityFinding(scope_id)"}
	cveSeeks := []string{"CloudSecurityFinding(cve_id)", "CloudSecurityFinding(finding_type)"}
	toxSeeks := []string{"ToxicCombinationFinding(host_uid)", "ToxicCombinationFinding(scope_id)"}
	hostUIDs := []string{corpus.hostAllowed1, corpus.hostAllowed2, corpus.hostOther}
	activePQ := parsedFindingsSummaryQuery{GroupBy: summaryGroupByAccountID, Filters: SecurityFindingsFilters{Status: "ACTIVE"}}
	acctPQ := parsedFindingsSummaryQuery{GroupBy: summaryGroupBySeverity, Filters: SecurityFindingsFilters{Status: "ACTIVE", AccountID: corpus.accountAllowed}}

	profileQuery := func(name string, build func() (string, map[string]any), mustAll, mustAny []string, budget time.Duration) {
		cypher, params := build()
		plan, err := runner.profileRead(ctx, cypher, params)
		if err != nil {
			t.Fatalf("PROFILE %s: %v", name, err)
		}
		assertPlanIndexSeeks(t, name, plan, mustAll, mustAny)
		p50, maxDur := measureLatencies(t, func() error { _, runErr := runner.Run(ctx, cypher, params); return runErr })
		t.Logf("PROFILE %-30s dbHits=%-6d p50=%-8s max=%-8s seeks=%s",
			name, plan.totalDBHits, p50.Round(100*time.Microsecond), maxDur.Round(100*time.Microsecond), strings.Join(plan.seekDetails, " | "))
		if maxDur >= budget {
			t.Fatalf("%s max latency %s exceeded budget %s", name, maxDur, budget)
		}
	}

	profileQuery("summary_totals_unscoped", func() (string, map[string]any) {
		return buildCloudSecurityFindingsSummaryTotalsQuery(unscoped, activePQ)
	}, nil, sumSeeks, profileSummaryMaxBudget)
	profileQuery("summary_grouped_unscoped", func() (string, map[string]any) { return buildCloudSecurityFindingsSummaryQuery(unscoped, activePQ) }, nil, sumSeeks, profileSummaryMaxBudget)
	profileQuery("summary_grouped_account_filter", func() (string, map[string]any) { return buildCloudSecurityFindingsSummaryQuery(unscoped, acctPQ) }, []string{"CloudSecurityFinding(account_id)"}, nil, profileSummaryMaxBudget)
	profileQuery("summary_grouped_scoped", func() (string, map[string]any) { return buildCloudSecurityFindingsSummaryQuery(scoped, activePQ) }, nil, sumSeeks, profileSummaryMaxBudget)
	profileQuery("cve_cloud_findings_unscoped", func() (string, map[string]any) {
		return buildCVECorrelationCloudFindingsQuery(unscoped, profileTargetCVE)
	}, cveSeeks, nil, profileCorrelationMaxBudget)
	profileQuery("cve_cloud_findings_scoped", func() (string, map[string]any) {
		return buildCVECorrelationCloudFindingsQuery(scoped, profileTargetCVE)
	}, cveSeeks, nil, profileCorrelationMaxBudget)
	profileQuery("cve_toxic_hosts_unscoped", func() (string, map[string]any) { return buildCVECorrelationToxicHostsQuery(unscoped, hostUIDs) }, []string{"ToxicCombinationFinding(host_uid)"}, nil, profileCorrelationMaxBudget)
	profileQuery("cve_toxic_hosts_scoped", func() (string, map[string]any) { return buildCVECorrelationToxicHostsQuery(scoped, hostUIDs) }, nil, toxSeeks, profileCorrelationMaxBudget)

	verifySecurityHandlersEndToEnd(ctx, t, runner, corpus)
}

func verifySecurityHandlersEndToEnd(ctx context.Context, t *testing.T, runner *securityProfileRunner, corpus seededSecurityCorpus) {
	t.Helper()
	mux := http.NewServeMux()
	(&Handler{Neo4j: runner, Profile: querycontract.ProfileLocalAuthoritative}).Mount(mux)

	callRoute := func(path string, actx *auth.AuthContext) *httptest.ResponseRecorder {
		reqCtx := ctx
		if actx != nil {
			reqCtx = auth.ContextWithAuthContext(ctx, *actx)
		}
		req := httptest.NewRequest(http.MethodGet, path, nil).WithContext(reqCtx)
		req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status=%d body=%s", path, rec.Code, rec.Body.String())
		}
		return rec
	}

	decodeSummary := func(path string, actx *auth.AuthContext) (SecurityFindingsSummaryResponse, int) {
		rec := callRoute(path, actx)
		if rec.Body.Len() > maxSummaryResponseBytes {
			t.Fatalf("GET %s response %d bytes > %d ceiling", path, rec.Body.Len(), maxSummaryResponseBytes)
		}
		var env struct {
			Data SecurityFindingsSummaryResponse `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal %s: %v", path, err)
		}
		return env.Data, rec.Body.Len()
	}

	p50, maxDur := measureLatencies(t, func() error {
		data, _ := decodeSummary("/api/v0/security/findings/summary?group_by=account_id", nil)
		if data.TotalFindings != corpus.expectedActiveTotal {
			return fmt.Errorf("unscoped summary total_findings = %d, want %d", data.TotalFindings, corpus.expectedActiveTotal)
		}
		return nil
	})
	t.Logf("HANDLER findings/summary(account_id,unscoped) p50=%s max=%s", p50.Round(100*time.Microsecond), maxDur.Round(100*time.Microsecond))
	if maxDur >= profileSummaryMaxBudget {
		t.Fatalf("handler findings/summary unscoped max %s exceeded budget %s", maxDur, profileSummaryMaxBudget)
	}

	scopedAuth := &auth.AuthContext{Mode: auth.AuthModeScoped, AllowedScopeIDs: []string{corpus.scopeAllowed}}
	if data, _ := decodeSummary("/api/v0/security/findings/summary?group_by=account_id", scopedAuth); data.TotalFindings != corpus.expectedScopedActive || !data.Scoped {
		t.Fatalf("scoped summary total_findings=%d scoped=%v, want %d true", data.TotalFindings, data.Scoped, corpus.expectedScopedActive)
	}
	budgetData, budgetBytes := decodeSummary("/api/v0/security/findings/summary?group_by=finding_type", nil)
	if budgetData.TotalFindings != corpus.expectedActiveTotal || !budgetData.Truncated {
		t.Fatalf("high-cardinality summary total_findings=%d truncated=%v, want %d true", budgetData.TotalFindings, budgetData.Truncated, corpus.expectedActiveTotal)
	}
	t.Logf("HANDLER findings/summary(finding_type,unscoped) bytes=%d/4096 groups=%d total_findings=%d truncated=%v",
		budgetBytes, len(budgetData.Groups), budgetData.TotalFindings, budgetData.Truncated)

	corrPath := "/api/v0/security/cve/" + profileTargetCVE + "/correlation"
	assertCorrelation := func(label string, actx *auth.AuthContext, wantUIDs, wantToxic []string, wantScoped bool) {
		p50, maxDur := measureLatencies(t, func() error {
			var env struct {
				Data CVECorrelationResponse `json:"data"`
			}
			if err := json.Unmarshal(callRoute(corrPath, actx).Body.Bytes(), &env); err != nil {
				return err
			}
			gotUIDs, gotToxic := make([]string, 0, len(env.Data.CloudRuntime)), make([]string, 0, len(env.Data.BlastRadius))
			for _, item := range env.Data.CloudRuntime {
				gotUIDs = append(gotUIDs, item.UID)
			}
			for _, host := range env.Data.BlastRadius {
				gotToxic = append(gotToxic, host.FindingUID)
			}
			slices.Sort(gotUIDs)
			slices.Sort(gotToxic)
			if !slices.Equal(gotUIDs, wantUIDs) || !slices.Equal(gotToxic, wantToxic) || env.Data.Scoped != wantScoped ||
				env.Data.Summary.CloudFindingsCount != len(wantUIDs) || env.Data.Summary.ToxicHostsCount != len(wantToxic) {
				return fmt.Errorf("%s mismatch: uids=%v toxic=%v scoped=%v summary=%+v", label, gotUIDs, gotToxic, env.Data.Scoped, env.Data.Summary)
			}
			return nil
		})
		t.Logf("HANDLER cve/%s/correlation(%s) p50=%s max=%s", profileTargetCVE, label, p50.Round(100*time.Microsecond), maxDur.Round(100*time.Microsecond))
		if maxDur >= profileCorrelationMaxBudget {
			t.Fatalf("handler cve correlation %s max %s exceeded budget %s", label, maxDur, profileCorrelationMaxBudget)
		}
	}
	wantToxicAll := []string{corpus.toxicAllowedUID, corpus.toxicOtherUID}
	slices.Sort(wantToxicAll)
	assertCorrelation("unscoped", nil, corpus.expectedCVEUIDsAll, wantToxicAll, false)
	assertCorrelation("scoped", scopedAuth, corpus.expectedCVEUIDsScope, []string{corpus.toxicAllowedUID}, true)
}
