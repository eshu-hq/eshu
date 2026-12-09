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
			{"resource_uid": "cr-1", "uid": "csf-1", "source_service": "inspector2", "severity_label": "CRITICAL", "severity_rank": int64(5), "finding_type": "PACKAGE_VULNERABILITY/CVE-2026-1001", "title": "Critical CVE", "cve_id": "CVE-2026-1001"},
			{"resource_uid": "cr-1", "uid": "csf-2", "source_service": "guardduty", "severity_label": "HIGH", "severity_rank": int64(4), "finding_type": "Recon:EC2/PortProbe", "title": "Port probe"},
		},
		toxicRows: []map[string]any{
			{"resource_uid": "cr-1", "uid": "tox-1", "rule_id": "public_imdsv1", "title": "Public host IMDSv1", "severity": "critical", "risk_score": int64(85), "factor_count": int64(3)},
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
