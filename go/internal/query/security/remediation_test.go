// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/codequery"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
)

type stubRemediationImpactStore struct {
	mu        sync.Mutex
	rows      []impact.FindingRow
	err       error
	gotFilter impact.FindingFilter
}

func (s *stubRemediationImpactStore) ListSupplyChainImpactFindings(_ context.Context, f impact.FindingFilter) ([]impact.FindingRow, error) {
	s.mu.Lock()
	s.gotFilter = f
	s.mu.Unlock()
	return s.rows, s.err
}

func TestTopRemediationActionsCrossDomainRankingAndDeterminism(t *testing.T) {
	t.Parallel()
	graph := &stubPostureGraph{
		runFn: func(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
			switch {
			case strings.Contains(cypher, "MATCH (f:CloudSecurityFinding)"):
				return []map[string]any{
					{
						"uid":               "csf-1",
						"source_service":    "inspector2",
						"account_id":        "111122223333",
						"finding_type":      "PACKAGE_VULNERABILITY/CVE-2026-1001",
						"category":          "vulnerability",
						"title":             "CVE-2026-1001 in openssl",
						"severity_label":    "CRITICAL",
						"severity_rank":     int64(5),
						"cve_id":            "CVE-2026-1001",
						"exploit_available": true,
						"fix_available":     true,
					},
					{
						"uid":            "csf-2",
						"source_service": "securityhub",
						"account_id":     "111122223333",
						"finding_type":   "EC2.8",
						"category":       "posture",
						"title":          "EC2 instances should use IMDSv2",
						"severity_label": "HIGH",
						"severity_rank":  int64(4),
					},
					{
						"uid":            "csf-3",
						"source_service": "securityhub",
						"account_id":     "111122223333",
						"finding_type":   "EC2.8",
						"category":       "posture",
						"title":          "EC2 instances should use IMDSv2",
						"severity_label": "HIGH",
						"severity_rank":  int64(4),
					},
				}, nil
			case strings.Contains(cypher, "[:AFFECTS]->(r:CloudResource)"):
				return []map[string]any{
					{"finding_uid": "csf-1", "uid": "host-1", "resource_type": "ec2_instance"},
				}, nil
			case strings.Contains(cypher, "ToxicCombinationFinding"):
				return []map[string]any{
					{
						"uid":          "tox-1",
						"rule_id":      "public_ec2_imdsv1_wildcard_iam",
						"title":        "Public EC2 host with IMDSv1 and wildcard IAM",
						"severity":     "critical",
						"risk_score":   int64(90),
						"factor_count": int64(3),
						"host_uid":     "host-1",
						"account_id":   "111122223333",
						"environment":  "prod",
					},
				}, nil
			}
			return nil, nil
		},
	}

	h := &Handler{
		Neo4j: graph,
		ImpactFindings: &stubRemediationImpactStore{
			rows: []impact.FindingRow{
				{
					FindingID:      "if-1",
					CVEID:          "CVE-2026-1001",
					PackageID:      "pkg:deb/openssl",
					PackageName:    "openssl",
					RepositoryID:   "repo-api",
					Status:         "affected_exact",
					PriorityBucket: "critical",
					CVSSScore:      9.8,
					KnownExploited: true,
					FixedVersion:   "3.0.14",
				},
				{
					FindingID:      "if-2",
					CVEID:          "CVE-2026-1001",
					PackageID:      "pkg:deb/openssl",
					PackageName:    "openssl",
					RepositoryID:   "repo-worker",
					Status:         "affected_exact",
					PriorityBucket: "critical",
					CVSSScore:      9.8,
					KnownExploited: true,
					FixedVersion:   "3.0.14",
				},
				{
					FindingID:      "if-3",
					CVEID:          "CVE-2026-2002",
					PackageID:      "pkg:npm/lodash",
					PackageName:    "lodash",
					RepositoryID:   "repo-web",
					Status:         "affected_exact",
					PriorityBucket: "medium",
					CVSSScore:      5.3,
					FixedVersion:   "4.17.22",
				},
			},
		},
		Content: &stubSecretContentStore{
			rows: []codequery.HardcodedSecretFindingRow{
				{RepoID: "repo-api", RelativePath: "cfg.env", LineNumber: 4, FindingKind: "aws_access_key", Severity: "critical"},
			},
		},
		Profile: querycontract.ProfileLocalAuthoritative,
	}

	mux := http.NewServeMux()
	h.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/security/remediation/top-actions?limit=10", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var env struct {
		Data  TopRemediationActionsResponse `json:"data"`
		Truth *querycontract.TruthEnvelope  `json:"truth"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(env.Data.Actions) < 3 {
		t.Fatalf("actions len = %d, want >= 3; actions=%+v", len(env.Data.Actions), env.Data.Actions)
	}
	top := env.Data.Actions[0]
	if top.Rank != 1 || top.Category != "dependency_upgrade" || top.ActionID != "dep:CVE-2026-1001" {
		t.Fatalf("rank 1 action = %+v, want dep:CVE-2026-1001", top)
	}
	if top.AffectedCodeRepos != 2 || top.AffectedCloudFindings != 1 || top.AffectedToxicHosts != 1 {
		t.Fatalf("top action blast counts = repos:%d cloud:%d toxic:%d", top.AffectedCodeRepos, top.AffectedCloudFindings, top.AffectedToxicHosts)
	}
	if top.ScoreBreakdown.CrossDomainBonus <= 0 || top.ScoreBreakdown.ExploitBonus <= 0 || top.ScoreBreakdown.FixReadyBonus <= 0 {
		t.Fatalf("top action breakdown missing expected bonuses: %+v", top.ScoreBreakdown)
	}
	if len(top.EvidenceHandles) == 0 {
		t.Fatalf("top action missing evidence_handles")
	}
	for i := 1; i < len(env.Data.Actions); i++ {
		prev, cur := env.Data.Actions[i-1], env.Data.Actions[i]
		if cur.Rank != i+1 {
			t.Fatalf("rank[%d] = %d, want %d", i, cur.Rank, i+1)
		}
		if prev.Score < cur.Score || (prev.Score == cur.Score && prev.ActionID >= cur.ActionID) {
			t.Fatalf("non-deterministic sort order: prev=%+v cur=%+v", prev, cur)
		}
	}
}

func TestTopRemediationActionsEmptyGrantAndSupportsUnavailable(t *testing.T) {
	t.Parallel()
	graph := &stubPostureGraph{}
	h := &Handler{
		Neo4j: graph,
		ImpactFindings: &stubRemediationImpactStore{
			err: impact.ErrFindingSupportsUnavailable,
		},
		Profile: querycontract.ProfileLocalAuthoritative,
	}
	mux := http.NewServeMux()
	h.Mount(mux)

	emptyReq := httptest.NewRequest(http.MethodGet, "/api/v0/security/remediation/top-actions", nil)
	emptyReq = emptyReq.WithContext(auth.ContextWithAuthContext(emptyReq.Context(), auth.AuthContext{Mode: auth.AuthModeScoped}))
	emptyReq.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	emptyRec := httptest.NewRecorder()
	mux.ServeHTTP(emptyRec, emptyReq)
	if emptyRec.Code != http.StatusOK || graph.calls != 0 {
		t.Fatalf("empty grant status=%d calls=%d, want 200 and 0 calls", emptyRec.Code, graph.calls)
	}

	scopedReq := httptest.NewRequest(http.MethodGet, "/api/v0/security/remediation/top-actions", nil)
	scopedReq = scopedReq.WithContext(auth.ContextWithAuthContext(scopedReq.Context(), auth.AuthContext{Mode: auth.AuthModeScoped, AllowedRepositoryIDs: []string{"repo-1"}}))
	scopedRec := httptest.NewRecorder()
	mux.ServeHTTP(scopedRec, scopedReq)
	if scopedRec.Code != http.StatusServiceUnavailable || scopedRec.Header().Get("Retry-After") != "30" {
		t.Fatalf("supports unavailable status=%d retry=%q, want 503 + 30", scopedRec.Code, scopedRec.Header().Get("Retry-After"))
	}
}

func TestTopRemediationActionsLimitValidationAndOmissions(t *testing.T) {
	t.Parallel()
	h := &Handler{
		Neo4j:   &stubPostureGraph{},
		Profile: querycontract.ProfileLocalAuthoritative,
	}
	mux := http.NewServeMux()
	h.Mount(mux)

	for _, bad := range []string{"?limit=0", "?limit=51", "?limit=abc", "?account_id="} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v0/security/remediation/top-actions"+bad, nil))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("query %s status = %d, want 400", bad, rec.Code)
		}
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v0/security/remediation/top-actions?limit=5", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var env struct {
		Data  TopRemediationActionsResponse `json:"data"`
		Truth *querycontract.TruthEnvelope  `json:"truth"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if env.Truth == nil || len(env.Truth.Omissions) == 0 {
		t.Fatalf("expected omissions when optional stores nil")
	}
}

func TestTopRemediationActionsScopeOnlyTokenNoSecretLeakAndFailClosed(t *testing.T) {
	t.Parallel()
	secretStore := &stubSecretContentStore{
		rows: []codequery.HardcodedSecretFindingRow{
			{RepoID: "repo-tenant-b", RelativePath: "prod/secrets.env", LineNumber: 9, FindingKind: "aws_access_key", Severity: "critical"},
		},
	}
	h := &Handler{
		Neo4j:   &stubPostureGraph{},
		Content: secretStore,
		Profile: querycontract.ProfileLocalAuthoritative,
	}
	mux := http.NewServeMux()
	h.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/security/remediation/top-actions?account_id=111122223333&limit=10", nil)
	req = req.WithContext(auth.ContextWithAuthContext(req.Context(), auth.AuthContext{
		Mode:            auth.AuthModeScoped,
		AllowedScopeIDs: []string{"scope:aws:acct-a"},
	}))
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if secretStore.calls > 0 && len(secretStore.got.AllowedRepositoryIDs) == 0 {
		t.Fatalf("F1 leak: InvestigateHardcodedSecrets called with empty AllowedRepositoryIDs for scope-only token")
	}
	var env struct {
		Data  TopRemediationActionsResponse `json:"data"`
		Truth *querycontract.TruthEnvelope  `json:"truth"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(env.Data.Actions) != 0 {
		t.Fatalf("F1 leak: got %d actions (%+v), want 0 cross-tenant secret actions", len(env.Data.Actions), env.Data.Actions)
	}
	hasAccountScopeOmission := false
	for _, om := range env.Truth.Omissions {
		if om.Section == "account_id_scope" {
			hasAccountScopeOmission = true
		}
	}
	if !hasAccountScopeOmission {
		t.Fatalf("F8 missing account_id_scope omission; got %+v", env.Truth.Omissions)
	}
	assertOmissionsSorted(t, env.Truth.Omissions)

	// Fail closed when scoped filter resolves to zero repository search IDs.
	secretStore.calls = 0
	blankAccess := querycontract.RepositoryAccessFilter{
		AllScopes:       false,
		AllowedScopeIDs: []string{""},
	}
	respBlank, _, err := h.executeTopRemediationActions(context.Background(), blankAccess, parsedRemediationQuery{Limit: 10})
	if err != nil {
		t.Fatalf("executeTopRemediationActions(blank): %v", err)
	}
	if secretStore.calls != 0 || len(respBlank.Actions) != 0 {
		t.Fatalf("expected zero secret store calls and zero actions on empty resolved IDs; calls=%d actions=%d", secretStore.calls, len(respBlank.Actions))
	}
}

func TestTopRemediationActionsSortsCodeFindingsByPriorityAndEmitsCapOmission(t *testing.T) {
	t.Parallel()
	cappedRows := make([]impact.FindingRow, remediationMaxCodeFindings)
	for i := range cappedRows {
		cappedRows[i] = impact.FindingRow{
			FindingID:      fmt.Sprintf("if-%04d", i),
			CVEID:          fmt.Sprintf("CVE-2026-%05d", i),
			PackageID:      fmt.Sprintf("pkg:npm/lib-%d", i),
			PackageName:    fmt.Sprintf("lib-%d", i),
			RepositoryID:   "repo-api",
			Status:         "affected_exact",
			PriorityBucket: "high",
			CVSSScore:      7.5,
		}
	}
	impactStore := &stubRemediationImpactStore{rows: cappedRows}
	h := &Handler{
		Neo4j:          &stubPostureGraph{},
		ImpactFindings: impactStore,
		Profile:        querycontract.ProfileLocalAuthoritative,
	}
	mux := http.NewServeMux()
	h.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/security/remediation/top-actions?limit=5", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if impactStore.gotFilter.Sort != "priority_score_desc" {
		t.Fatalf("F6 bug: FindingFilter.Sort = %q, want priority_score_desc", impactStore.gotFilter.Sort)
	}
	var env struct {
		Data  TopRemediationActionsResponse `json:"data"`
		Truth *querycontract.TruthEnvelope  `json:"truth"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode: %v", err)
	}
	foundCap := false
	for _, om := range env.Truth.Omissions {
		if om.Section == "code_supply_chain" && strings.Contains(om.Detail, "capped") {
			foundCap = true
		}
	}
	if !foundCap {
		t.Fatalf("F6 missing code_supply_chain cap omission when rows == %d; got %+v", remediationMaxCodeFindings, env.Truth.Omissions)
	}
	assertOmissionsSorted(t, env.Truth.Omissions)
}

func TestTopRemediationActionsEmitsCVEHydrationAndSecretSampleCapOmissions(t *testing.T) {
	t.Parallel()
	cloudRows := make([]map[string]any, 105)
	for i := range cloudRows {
		cloudRows[i] = map[string]any{
			"uid":            fmt.Sprintf("csf-cap-%03d", i),
			"cve_id":         fmt.Sprintf("CVE-2026-%05d", i),
			"finding_type":   fmt.Sprintf("PACKAGE_VULNERABILITY/CVE-2026-%05d", i),
			"severity":       "HIGH",
			"source_service": "inspector2",
			"account_id":     "111122223333",
		}
	}
	secretRows := make([]codequery.HardcodedSecretFindingRow, remediationMaxSecretSample+1)
	for i := range secretRows {
		secretRows[i] = codequery.HardcodedSecretFindingRow{
			RepoID:       "repo-api",
			RelativePath: fmt.Sprintf("cfg/s%03d.env", i),
			LineNumber:   i + 1,
			FindingKind:  "aws_access_key",
			Severity:     "high",
		}
	}
	secretStore := &stubSecretContentStore{rows: secretRows}
	graph := &stubPostureGraph{
		runFn: func(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
			if strings.Contains(cypher, "MATCH (f:CloudSecurityFinding)") {
				return cloudRows, nil
			}
			return nil, nil
		},
	}
	h := &Handler{
		Neo4j:   graph,
		Content: secretStore,
		Profile: querycontract.ProfileLocalAuthoritative,
	}
	mux := http.NewServeMux()
	h.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/security/remediation/top-actions?limit=5", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if secretStore.got.Limit != remediationMaxSecretSample+1 {
		t.Fatalf("secret Limit = %d, want %d", secretStore.got.Limit, remediationMaxSecretSample+1)
	}
	var env struct {
		Data  TopRemediationActionsResponse `json:"data"`
		Truth *querycontract.TruthEnvelope  `json:"truth"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode: %v", err)
	}
	var foundCVECap, foundSecretCap bool
	for _, om := range env.Truth.Omissions {
		if om.Section == "cloud_finding_resources" && strings.Contains(om.Detail, "capped at top 100") {
			foundCVECap = true
		}
		if om.Section == "hardcoded_secrets" && strings.Contains(om.Detail, "capped at top") {
			foundSecretCap = true
		}
	}
	if !foundCVECap {
		t.Fatalf("missing cloud_finding_resources 100-CVE hydration cap omission; got %+v", env.Truth.Omissions)
	}
	if !foundSecretCap {
		t.Fatalf("missing hardcoded_secrets sample cap omission; got %+v", env.Truth.Omissions)
	}
	assertOmissionsSorted(t, env.Truth.Omissions)
}
