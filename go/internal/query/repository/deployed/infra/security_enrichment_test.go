// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package infra

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

type securityEnrichmentGraph struct {
	mu             sync.Mutex
	cloudRows      []map[string]any
	findingRows    []map[string]any
	toxicRows      []map[string]any
	securityErr    error
	securityCalls  int
	seenUIDBatches [][]string
}

func (g *securityEnrichmentGraph) RunSingle(_ context.Context, cypher string, params map[string]any) (map[string]any, error) {
	if strings.Contains(cypher, "MATCH (r:Repository") {
		return map[string]any{"id": params["repo_id"], "name": "payments-api"}, nil
	}
	return nil, nil
}

func (g *securityEnrichmentGraph) Run(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	switch {
	case strings.Contains(cypher, "CloudSecurityFinding"):
		g.mu.Lock()
		g.securityCalls++
		if uids, ok := params["resource_uids"].([]string); ok {
			g.seenUIDBatches = append(g.seenUIDBatches, append([]string(nil), uids...))
		}
		g.mu.Unlock()
		if g.securityErr != nil {
			return nil, g.securityErr
		}
		return g.findingRows, nil
	case strings.Contains(cypher, "ToxicCombinationFinding"):
		g.mu.Lock()
		g.securityCalls++
		g.mu.Unlock()
		if g.securityErr != nil {
			return nil, g.securityErr
		}
		return g.toxicRows, nil
	case strings.Contains(cypher, "MATCH (c:CloudResource {owning_repo_id: $repo_id})"):
		return g.cloudRows, nil
	default:
		return nil, nil
	}
}

func sampleDirectCloudRows() []map[string]any {
	return []map[string]any{
		{"cloud_uid": "cr-1", "cloud_name": "alpha", "cloud_type": "ec2_instance", "cloud_provider": "aws", "cloud_account": "111122223333", "cloud_owner_repo": "repo-payments"},
		{"cloud_uid": "cr-2", "cloud_name": "beta", "cloud_type": "ec2_instance", "cloud_provider": "aws", "cloud_account": "111122223333", "cloud_owner_repo": "repo-payments"},
		{"cloud_uid": "cr-3", "cloud_name": "gamma", "cloud_type": "ec2_instance", "cloud_provider": "aws", "cloud_account": "111122223333", "cloud_owner_repo": "repo-payments"},
	}
}

func TestDeployedInfraDefaultHasZeroSecurityQueries(t *testing.T) {
	t.Parallel()
	graph := &securityEnrichmentGraph{cloudRows: sampleDirectCloudRows()}
	h := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	h.Mount(mux)

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v0/repositories/repo-payments/deployed-infrastructure?include_dns=false", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if graph.securityCalls != 0 {
		t.Fatalf("security queries = %d, want 0 when include_security_findings omitted", graph.securityCalls)
	}
}

func TestDeployedInfraIncludeSecurityFindingsPostPaginationOnly(t *testing.T) {
	t.Parallel()
	graph := &securityEnrichmentGraph{
		cloudRows: sampleDirectCloudRows(),
		findingRows: []map[string]any{
			{
				"resource_uid":   "cr-1",
				"total_count":    int64(2),
				"critical_count": int64(1),
				"high_count":     int64(1),
				"top_findings": []any{
					map[string]any{"uid": "csf-1", "source_service": "inspector2", "severity_label": "CRITICAL", "finding_type": "PACKAGE_VULNERABILITY/CVE-2026-1001", "title": "Critical CVE", "cve_id": "CVE-2026-1001"},
					map[string]any{"uid": "csf-2", "source_service": "guardduty", "severity_label": "HIGH", "finding_type": "Recon:EC2/PortProbe", "title": "Port probe"},
				},
			},
		},
		toxicRows: []map[string]any{
			{
				"resource_uid": "cr-1",
				"total_count":  int64(1),
				"toxic_combinations": []any{
					map[string]any{"uid": "tox-1", "rule_id": "public_imdsv1", "title": "Public host IMDSv1", "severity": "critical", "risk_score": int64(85), "factor_count": int64(3)},
				},
			},
		},
	}
	h := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	h.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/repositories/repo-payments/deployed-infrastructure?include_dns=false&limit=2&include_security_findings=true", nil)
	req = req.WithContext(auth.ContextWithAuthContext(req.Context(), auth.AuthContext{Mode: auth.AuthModeScoped, AllowedRepositoryIDs: []string{"repo-payments"}}))
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if graph.securityCalls != 2 {
		t.Fatalf("securityCalls = %d, want 2 (findings + toxic batch)", graph.securityCalls)
	}
	if len(graph.seenUIDBatches) != 1 || len(graph.seenUIDBatches[0]) != 2 {
		t.Fatalf("seenUIDBatches = %v, want single post-pagination batch of 2 items (not 3)", graph.seenUIDBatches)
	}

	var env struct {
		Data struct {
			Items []map[string]any `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(env.Data.Items) != 2 {
		t.Fatalf("items len = %d, want 2", len(env.Data.Items))
	}
	sf, ok := env.Data.Items[0]["security_findings"].(map[string]any)
	if !ok {
		t.Fatalf("item[0] missing security_findings: %+v", env.Data.Items[0])
	}
	if sf["total_count"] != float64(2) || sf["toxic_combinations_count"] != float64(1) {
		t.Fatalf("item[0].security_findings = %+v, want total_count=2 toxic_combinations_count=1", sf)
	}
}

func TestDeployedInfraIncludeSecurityFindingsInvalidAndNonFatalError(t *testing.T) {
	t.Parallel()
	graph := &securityEnrichmentGraph{
		cloudRows:   sampleDirectCloudRows(),
		securityErr: errors.New("neo4j timeout"),
	}
	h := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	h.Mount(mux)

	recBad := httptest.NewRecorder()
	mux.ServeHTTP(recBad, httptest.NewRequest(http.MethodGet, "/api/v0/repositories/repo-payments/deployed-infrastructure?include_security_findings=maybe", nil))
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("invalid bool status = %d, want 400", recBad.Code)
	}

	reqErr := httptest.NewRequest(http.MethodGet, "/api/v0/repositories/repo-payments/deployed-infrastructure?include_dns=false&include_security_findings=true", nil)
	reqErr.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	recErr := httptest.NewRecorder()
	mux.ServeHTTP(recErr, reqErr)
	if recErr.Code != http.StatusOK {
		t.Fatalf("non-fatal enrichment error status = %d, want 200", recErr.Code)
	}
	var env struct {
		Data struct {
			PartialReasons []string `json:"partial_reasons"`
		} `json:"data"`
		Truth *querycontract.TruthEnvelope `json:"truth"`
	}
	if err := json.Unmarshal(recErr.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(env.Data.PartialReasons) == 0 || env.Truth == nil || len(env.Truth.Omissions) == 0 {
		t.Fatalf("expected partial_reasons and truth.omissions on enrichment failure, got %+v / %+v", env.Data.PartialReasons, env.Truth)
	}
}

func TestDeployedInfraSecurityEnrichmentPerResourceExactCountsAndNoStarvation(t *testing.T) {
	t.Parallel()
	if strings.Contains(RepoPageCloudSecurityFindingsCypher, "LIMIT $max_rows") {
		t.Fatalf("F5 bug: RepoPageCloudSecurityFindingsCypher still uses global LIMIT $max_rows:\n%s", RepoPageCloudSecurityFindingsCypher)
	}
	if strings.Contains(RepoPageToxicCombinationsCypher, "LIMIT $max_rows") {
		t.Fatalf("F5 bug: RepoPageToxicCombinationsCypher still uses global LIMIT $max_rows:\n%s", RepoPageToxicCombinationsCypher)
	}
	graph := &securityEnrichmentGraph{
		cloudRows: sampleDirectCloudRows(),
		findingRows: []map[string]any{
			{
				"resource_uid":        "cr-1",
				"total_count":         int64(25),
				"critical_count":      int64(10),
				"high_count":          int64(15),
				"medium_count":        int64(0),
				"low_count":           int64(0),
				"informational_count": int64(0),
				"unknown_count":       int64(0),
				"top_findings": []any{
					map[string]any{"uid": "csf-01", "source_service": "inspector2", "severity_label": "CRITICAL", "finding_type": "PACKAGE_VULNERABILITY/CVE-2026-1001", "title": "Critical 1", "cve_id": "CVE-2026-1001"},
					map[string]any{"uid": "csf-02", "source_service": "inspector2", "severity_label": "CRITICAL", "finding_type": "PACKAGE_VULNERABILITY/CVE-2026-1002", "title": "Critical 2", "cve_id": "CVE-2026-1002"},
					map[string]any{"uid": "csf-03", "source_service": "guardduty", "severity_label": "CRITICAL", "finding_type": "Recon:EC2/1", "title": "Critical 3", "cve_id": ""},
					map[string]any{"uid": "csf-04", "source_service": "guardduty", "severity_label": "CRITICAL", "finding_type": "Recon:EC2/2", "title": "Critical 4", "cve_id": ""},
					map[string]any{"uid": "csf-05", "source_service": "securityhub", "severity_label": "CRITICAL", "finding_type": "EC2.8", "title": "Critical 5", "cve_id": ""},
				},
			},
			{
				"resource_uid":        "cr-2",
				"total_count":         int64(3),
				"critical_count":      int64(0),
				"high_count":          int64(2),
				"medium_count":        int64(1),
				"low_count":           int64(0),
				"informational_count": int64(0),
				"unknown_count":       int64(0),
				"top_findings": []any{
					map[string]any{"uid": "csf-21", "source_service": "guardduty", "severity_label": "HIGH", "finding_type": "PortProbe", "title": "Port probe", "cve_id": ""},
					map[string]any{"uid": "csf-22", "source_service": "securityhub", "severity_label": "HIGH", "finding_type": "S3.1", "title": "Public S3", "cve_id": ""},
					map[string]any{"uid": "csf-23", "source_service": "config", "severity_label": "MEDIUM", "finding_type": "CFG.1", "title": "Config drift", "cve_id": ""},
				},
			},
		},
		toxicRows: []map[string]any{
			{
				"resource_uid": "cr-1",
				"total_count":  int64(6),
				"toxic_combinations": []any{
					map[string]any{"uid": "tox-1", "rule_id": "r1", "title": "Toxic 1", "severity": "critical", "risk_score": int64(95), "factor_count": int64(4)},
					map[string]any{"uid": "tox-2", "rule_id": "r2", "title": "Toxic 2", "severity": "critical", "risk_score": int64(90), "factor_count": int64(3)},
					map[string]any{"uid": "tox-3", "rule_id": "r3", "title": "Toxic 3", "severity": "high", "risk_score": int64(85), "factor_count": int64(3)},
					map[string]any{"uid": "tox-4", "rule_id": "r4", "title": "Toxic 4", "severity": "high", "risk_score": int64(80), "factor_count": int64(2)},
					map[string]any{"uid": "tox-5", "rule_id": "r5", "title": "Toxic 5", "severity": "medium", "risk_score": int64(70), "factor_count": int64(2)},
				},
			},
			{
				"resource_uid": "cr-2",
				"total_count":  int64(1),
				"toxic_combinations": []any{
					map[string]any{"uid": "tox-9", "rule_id": "r9", "title": "Toxic 9", "severity": "high", "risk_score": int64(82), "factor_count": int64(3)},
				},
			},
		},
	}

	h := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	h.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/repositories/repo-payments/deployed-infrastructure?include_dns=false&limit=2&include_security_findings=true", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var env struct {
		Data struct {
			Items []map[string]any `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(env.Data.Items) != 2 {
		t.Fatalf("items len = %d, want 2", len(env.Data.Items))
	}
	sf1 := env.Data.Items[0]["security_findings"].(map[string]any)
	if sf1["total_count"] != float64(25) || sf1["toxic_combinations_count"] != float64(6) || sf1["truncated"] != true {
		t.Fatalf("cr-1 security_findings = %+v, want total_count=25 toxic_combinations_count=6 truncated=true", sf1)
	}
	top1 := sf1["top_findings"].([]any)
	if len(top1) != 5 {
		t.Fatalf("cr-1 top_findings len = %d, want 5", len(top1))
	}
	sf2 := env.Data.Items[1]["security_findings"].(map[string]any)
	if sf2["total_count"] != float64(3) || sf2["toxic_combinations_count"] != float64(1) {
		t.Fatalf("cr-2 starved! security_findings = %+v, want total_count=3 toxic_combinations_count=1", sf2)
	}
	if _, hasTrunc := sf2["truncated"]; hasTrunc {
		t.Fatalf("cr-2 should not be marked truncated: %+v", sf2)
	}
}

func TestDeployedInfraSecurityEnrichmentRecordsSpanError(t *testing.T) {
	t.Parallel()
	recorder := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	defer func() { _ = tp.Shutdown(context.Background()) }()

	ctx, span := tp.Tracer("test").Start(context.Background(), "enrichment-error-test")
	graph := &securityEnrichmentGraph{
		securityErr: errors.New("neo4j enrichment timeout"),
	}
	items := []map[string]any{{"kind": KindCloudResource, "uid": "cr-1"}}
	reason, om := enrichPageWithSecurityFindings(ctx, graph, items, querycontract.RepositoryAccessFilter{AllScopes: true})
	span.End()

	if reason != securityFindingsReadFailedReason || om == nil {
		t.Fatalf("got reason=%q om=%+v, want read_failed reason and omission", reason, om)
	}
	ended := recorder.Ended()
	if len(ended) != 1 {
		t.Fatalf("ended spans = %d, want 1", len(ended))
	}
	foundErrEvent := false
	for _, ev := range ended[0].Events() {
		if ev.Name == "exception" {
			foundErrEvent = true
		}
	}
	if !foundErrEvent {
		t.Fatalf("F8 bug: expected span.RecordError exception event on enrichment failure, got events=%+v", ended[0].Events())
	}
}
