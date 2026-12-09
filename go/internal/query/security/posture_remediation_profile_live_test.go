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
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/graph"
	"github.com/eshu-hq/eshu/go/internal/query/auth"
	_ "github.com/eshu-hq/eshu/go/internal/query/contract"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	deployedinfra "github.com/eshu-hq/eshu/go/internal/query/repository/deployed/infra"
)

const (
	prProfileCorpusFindings = 5000
	prProfileMaxBudget      = 500 * time.Millisecond
)

type seededPostureRemediationCorpus struct {
	prefix         string
	scopeAllowed   string
	accountAllowed string
	repoID         string
	hostUIDs       []string
}

func seedPostureRemediationCorpus(
	ctx context.Context,
	t *testing.T,
	runner *securityProfileRunner,
) seededPostureRemediationCorpus {
	t.Helper()
	if err := graph.EnsureSchema(ctx, runner, slog.Default()); err != nil {
		t.Fatalf("EnsureSchema: %v", err)
	}
	if _, err := runner.Run(ctx, "CALL db.awaitIndexes(300)", nil); err != nil {
		t.Fatalf("CALL db.awaitIndexes: %v", err)
	}

	prefix := fmt.Sprintf("pr12418-%d", time.Now().UnixNano())
	c := seededPostureRemediationCorpus{
		prefix:         prefix,
		scopeAllowed:   fmt.Sprintf("scope:aws:%s:allowed", prefix),
		accountAllowed: fmt.Sprintf("acct-%s-a", prefix),
		repoID:         fmt.Sprintf("repo:%s:payments", prefix),
		hostUIDs: []string{
			fmt.Sprintf("cloud:%s:host-1", prefix),
			fmt.Sprintf("cloud:%s:host-2", prefix),
		},
	}

	t.Cleanup(func() {
		cleanCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		for _, stmt := range []string{
			"MATCH (f:CloudSecurityFinding) WHERE f.uid STARTS WITH $prefix DETACH DELETE f",
			"MATCH (t:ToxicCombinationFinding) WHERE t.uid STARTS WITH $prefix DETACH DELETE t",
			"MATCH (r:CloudResource) WHERE r.uid STARTS WITH $prefix DETACH DELETE r",
			"MATCH (w:KubernetesWorkload) WHERE w.uid STARTS WITH $prefix DETACH DELETE w",
			"MATCH (r:Repository {id: $repo_id}) DETACH DELETE r",
		} {
			_ = runner.ExecuteCypher(cleanCtx, graph.CypherStatement{
				Cypher:     stmt,
				Parameters: map[string]any{"prefix": prefix, "repo_id": c.repoID},
			})
		}
	})

	if err := runner.ExecuteCypher(ctx, graph.CypherStatement{
		Cypher: `MERGE (repo:Repository {id: $repo_id})
SET repo.name = 'payments-api', repo.path = $repo_path
WITH repo
UNWIND $hosts AS h
MERGE (c:CloudResource {uid: h.uid})
SET c.name = h.name, c.resource_type = 'ec2_instance', c.provider = 'aws',
    c.account_id = $account_id, c.owning_repo_id = $repo_id`,
		Parameters: map[string]any{
			"repo_id":    c.repoID,
			"repo_path":  fmt.Sprintf("/repos/%s", prefix),
			"account_id": c.accountAllowed,
			"hosts": []map[string]any{
				{"uid": c.hostUIDs[0], "name": "payments-host-1"},
				{"uid": c.hostUIDs[1], "name": "payments-host-2"},
			},
		},
	}); err != nil {
		t.Fatalf("seed repo and cloud resources: %v", err)
	}

	if err := runner.ExecuteCypher(ctx, graph.CypherStatement{
		Cypher: `MERGE (w1:KubernetesWorkload {uid: $w1}) SET w1.cluster_id = $prefix, w1.namespace = 'prod'
MERGE (w2:KubernetesWorkload {uid: $w2}) SET w2.cluster_id = $prefix, w2.namespace = 'prod'
MERGE (img:OciImageManifest {uid: $img})
MERGE (w1)-[:RUNS_IMAGE]->(img)`,
		Parameters: map[string]any{
			"prefix": prefix,
			"w1":     fmt.Sprintf("%s:wl-1", prefix),
			"w2":     fmt.Sprintf("%s:wl-2", prefix),
			"img":    fmt.Sprintf("%s:img-1", prefix),
		},
	}); err != nil {
		t.Fatalf("seed k8s workloads: %v", err)
	}

	const batchSize = 500
	sevs := []string{"CRITICAL", "HIGH", "MEDIUM", "LOW", "INFORMATIONAL"}
	ranks := []int{5, 4, 3, 2, 1}
	svcs := []string{"inspector2", "guardduty", "securityhub", "config"}
	for base := 0; base < prProfileCorpusFindings; base += batchSize {
		rows := make([]map[string]any, 0, batchSize)
		for i := base; i < base+batchSize && i < prProfileCorpusFindings; i++ {
			sevIdx := i % len(sevs)
			svc := svcs[i%len(svcs)]
			acct := fmt.Sprintf("acct-%s-other-%d", prefix, i%5)
			scopeID := fmt.Sprintf("scope:aws:%s:other-%d", prefix, i%5)
			if i%5 == 0 {
				acct = c.accountAllowed
				scopeID = c.scopeAllowed
			}
			cveID := ""
			ft := fmt.Sprintf("Posture.Control.%d", i%12)
			if svc == "inspector2" && i%20 == 0 {
				cveID = fmt.Sprintf("CVE-2026-%05d", 10000+(i%5))
				ft = fmt.Sprintf("PACKAGE_VULNERABILITY/%s", cveID)
			}
			rows = append(rows, map[string]any{
				"uid":             fmt.Sprintf("%s:csf:%05d", prefix, i),
				"scope_id":        scopeID,
				"scope_ids":       []string{scopeID},
				"account_id":      acct,
				"source_service":  svc,
				"source_services": []string{svc},
				"severity_label":  sevs[sevIdx],
				"severity_rank":   ranks[sevIdx],
				"record_state":    "ACTIVE",
				"finding_type":    ft,
				"title":           fmt.Sprintf("Finding %s", ft),
				"cve_id":          cveID,
				"exploit":         i%10 == 0,
				"fix":             i%4 == 0,
			})
		}
		if err := runner.ExecuteCypher(ctx, graph.CypherStatement{
			Cypher: `UNWIND $rows AS row
MERGE (f:CloudSecurityFinding {uid: row.uid})
SET f.scope_id = row.scope_id, f.scope_ids = row.scope_ids,
    f.account_id = row.account_id, f.source_service = row.source_service,
    f.source_services = row.source_services, f.severity_label = row.severity_label,
    f.severity_rank = row.severity_rank, f.record_state = row.record_state,
    f.finding_type = row.finding_type, f.title = row.title,
    f.cve_id = row.cve_id, f.exploit_available = row.exploit,
    f.fix_available = row.fix`,
			Parameters: map[string]any{"rows": rows},
		}); err != nil {
			t.Fatalf("seed findings batch %d: %v", base, err)
		}
	}

	if err := runner.ExecuteCypher(ctx, graph.CypherStatement{
		Cypher: `MATCH (c:CloudResource {uid: $host0})
MATCH (f:CloudSecurityFinding) WHERE f.uid IN $fuids
MERGE (f)-[:AFFECTS]->(c)`,
		Parameters: map[string]any{
			"host0": c.hostUIDs[0],
			"fuids": []string{
				fmt.Sprintf("%s:csf:00000", prefix),
				fmt.Sprintf("%s:csf:00020", prefix),
				fmt.Sprintf("%s:csf:00040", prefix),
			},
		},
	}); err != nil {
		t.Fatalf("seed AFFECTS edges: %v", err)
	}

	toxicRows := make([]map[string]any, 0, 200)
	for i := 0; i < 200; i++ {
		hostUID := fmt.Sprintf("cloud:%s:other-host-%d", prefix, i)
		scopeID := fmt.Sprintf("scope:aws:%s:other-%d", prefix, i%5)
		acct := fmt.Sprintf("acct-%s-other-%d", prefix, i%5)
		if i < 2 {
			hostUID = c.hostUIDs[i]
			scopeID = c.scopeAllowed
			acct = c.accountAllowed
		}
		toxicRows = append(toxicRows, map[string]any{
			"uid":          fmt.Sprintf("%s:tox:%04d", prefix, i),
			"scope_id":     scopeID,
			"account_id":   acct,
			"host_uid":     hostUID,
			"rule_id":      fmt.Sprintf("rule_%d", i%4),
			"title":        fmt.Sprintf("Toxic host rule %d", i%4),
			"severity":     "critical",
			"risk_score":   90 - (i % 20),
			"factor_count": 3,
			"environment":  "prod",
		})
	}
	if err := runner.ExecuteCypher(ctx, graph.CypherStatement{
		Cypher: `UNWIND $rows AS row
MERGE (t:ToxicCombinationFinding {uid: row.uid})
SET t.scope_id = row.scope_id, t.account_id = row.account_id,
    t.host_uid = row.host_uid, t.rule_id = row.rule_id,
    t.title = row.title, t.severity = row.severity,
    t.risk_score = row.risk_score, t.factor_count = row.factor_count,
    t.environment = row.environment`,
		Parameters: map[string]any{"rows": toxicRows},
	}); err != nil {
		t.Fatalf("seed toxic findings: %v", err)
	}

	if _, err := runner.Run(ctx, "CALL db.resampleOutdatedIndexes()", nil); err != nil {
		t.Fatalf("CALL db.resampleOutdatedIndexes: %v", err)
	}
	return c
}

func assertNoFullScans(t *testing.T, name string, plan profiledPlanSummary, requireSeek bool) {
	t.Helper()
	if len(plan.scanOps) > 0 {
		t.Fatalf("%s planned forbidden scan operators %v; ops=%v", name, plan.scanOps, plan.ops)
	}
	if requireSeek && len(plan.seekDetails) == 0 {
		t.Fatalf("%s expected NodeIndexSeek/NodeUniqueIndexSeek, got ops=%v", name, plan.ops)
	}
	t.Logf("PROFILE %-38s dbHits=%-6d seeks=%v", name, plan.totalDBHits, plan.seekDetails)
}

func TestLiveNeo4jPostureAndRemediationProfile(t *testing.T) {
	runner := openSecurityProfileRunner(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	corpus := seedPostureRemediationCorpus(ctx, t, runner)
	unscoped := querycontract.RepositoryAccessFilter{AllScopes: true}
	scoped := querycontract.RepositoryAccessFilter{
		AllowedScopeIDs: []string{corpus.scopeAllowed},
	}

	type queryCase struct {
		name        string
		cypher      string
		params      map[string]any
		requireSeek bool
	}

	q1, p1 := buildPostureCloudFindingsQuery(unscoped, corpus.accountAllowed)
	q2, p2 := buildPostureCloudFindingsQuery(scoped, "")
	q3, p3 := buildPostureToxicHostsQuery(unscoped, corpus.accountAllowed, "")
	q4, p4 := buildPostureToxicHostsQuery(scoped, "", "")
	q5, p5 := buildRemediationCloudFindingsQuery(unscoped, corpus.accountAllowed)
	q6, p6 := buildRemediationToxicFindingsQuery(unscoped, corpus.accountAllowed, "prod")

	enrichParams := map[string]any{
		"resource_uids":     corpus.hostUIDs,
		"scoped":            true,
		"allowed_scope_ids": []string{corpus.scopeAllowed},
		"max_rows":          40,
	}

	cases := []queryCase{
		{"posture_cloud_account", q1, p1, true},
		{"posture_cloud_scoped", q2, p2, true},
		{"posture_toxic_account", q3, p3, true},
		{"posture_toxic_scoped", q4, p4, true},
		{"posture_k8s_coverage", postureK8sCoverageCypher, nil, false},
		{"posture_iac_coverage", postureIaCCoverageCypher, nil, true},
		{"remediation_cloud_account", q5, p5, true},
		{"remediation_toxic_account", q6, p6, true},
		{"deployed_infra_page_findings", deployedinfra.RepoPageCloudSecurityFindingsCypher, enrichParams, true},
		{"deployed_infra_page_toxic", deployedinfra.RepoPageToxicCombinationsCypher, enrichParams, true},
	}

	for _, tc := range cases {
		plan, err := runner.profileRead(ctx, tc.cypher, tc.params)
		if err != nil {
			t.Fatalf("PROFILE %s failed: %v", tc.name, err)
		}
		assertNoFullScans(t, tc.name, plan, tc.requireSeek)
	}

	verifyPostureRemediationAndEnrichmentLatency(ctx, t, runner, corpus)
}

func verifyPostureRemediationAndEnrichmentLatency(
	ctx context.Context,
	t *testing.T,
	runner *securityProfileRunner,
	corpus seededPostureRemediationCorpus,
) {
	t.Helper()
	secHandler := &Handler{Neo4j: runner, Profile: querycontract.ProfileLocalFullStack}
	infraHandler := &deployedinfra.Handler{Neo4j: runner, Profile: querycontract.ProfileLocalFullStack}
	mux := http.NewServeMux()
	secHandler.Mount(mux)
	infraHandler.Mount(mux)

	checkRoute := func(name, target string, scoped bool) {
		p50, maxDur := measureLatencies(t, func() error {
			req := httptest.NewRequest(http.MethodGet, target, nil).WithContext(ctx)
			req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
			if scoped {
				req = req.WithContext(auth.ContextWithAuthContext(req.Context(), auth.AuthContext{
					Mode:                 auth.AuthModeScoped,
					AllowedRepositoryIDs: []string{corpus.repoID},
					AllowedScopeIDs:      []string{corpus.scopeAllowed},
				}))
			}
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				return fmt.Errorf("status=%d body=%s", rec.Code, rec.Body.String())
			}
			var env map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
				return err
			}
			if _, ok := env["data"]; !ok {
				return fmt.Errorf("missing data field in envelope")
			}
			return nil
		})
		t.Logf("LATENCY %-38s p50=%s max=%s budget=%s", name, p50, maxDur, prProfileMaxBudget)
		if maxDur > prProfileMaxBudget {
			t.Fatalf("%s max latency %s exceeded budget %s", name, maxDur, prProfileMaxBudget)
		}
	}

	checkRoute("GET /security/posture (unscoped)", "/api/v0/security/posture", false)
	checkRoute("GET /security/posture (scoped)", "/api/v0/security/posture", true)
	checkRoute("GET /security/remediation/top-actions", fmt.Sprintf("/api/v0/security/remediation/top-actions?account_id=%s&limit=10", corpus.accountAllowed), false)
	checkRoute("GET /deployed-infra (include_security)", fmt.Sprintf("/api/v0/repositories/%s/deployed-infrastructure?include_dns=false&include_security_findings=true", corpus.repoID), true)

	// Verify deployed-infrastructure enriched item actually attaches findings.
	req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v0/repositories/%s/deployed-infrastructure?include_dns=false&include_security_findings=true", corpus.repoID), nil).WithContext(ctx)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	req = req.WithContext(auth.ContextWithAuthContext(req.Context(), auth.AuthContext{
		Mode:                 auth.AuthModeScoped,
		AllowedRepositoryIDs: []string{corpus.repoID},
		AllowedScopeIDs:      []string{corpus.scopeAllowed},
	}))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"security_findings"`) {
		t.Fatalf("expected security_findings attached on deployed-infrastructure response, code=%d body=%s", rec.Code, rec.Body.String())
	}
	_ = slices.Contains(corpus.hostUIDs, corpus.hostUIDs[0])
}
