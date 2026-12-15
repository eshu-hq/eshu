// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/codequery"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	supplychain "github.com/eshu-hq/eshu/go/internal/query/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
)

type stubPostureGraph struct {
	mu          sync.Mutex
	runFn       func(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error)
	runSingleFn func(ctx context.Context, cypher string, params map[string]any) (map[string]any, error)
	calls       int
}

func (s *stubPostureGraph) Run(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	s.mu.Lock()
	s.calls++
	s.mu.Unlock()
	if s.runFn != nil {
		return s.runFn(ctx, cypher, params)
	}
	return nil, nil
}

func (s *stubPostureGraph) RunSingle(ctx context.Context, cypher string, params map[string]any) (map[string]any, error) {
	s.mu.Lock()
	s.calls++
	s.mu.Unlock()
	if s.runSingleFn != nil {
		return s.runSingleFn(ctx, cypher, params)
	}
	return nil, nil
}

type stubImpactAggregateStore struct {
	countFn     func(context.Context, impact.AggregateFilter) (impact.AggregateCount, error)
	inventoryFn func(context.Context, impact.AggregateFilter, impact.InventoryDimension, int, int) (impact.AggregateInventoryPage, error)
}

func (s *stubImpactAggregateStore) CountSupplyChainImpactFindings(ctx context.Context, f impact.AggregateFilter) (impact.AggregateCount, error) {
	if s.countFn != nil {
		return s.countFn(ctx, f)
	}
	return impact.AggregateCount{}, nil
}

func (s *stubImpactAggregateStore) SupplyChainImpactInventory(ctx context.Context, f impact.AggregateFilter, d impact.InventoryDimension, limit, offset int) (impact.AggregateInventoryPage, error) {
	if s.inventoryFn != nil {
		return s.inventoryFn(ctx, f, d, limit, offset)
	}
	return impact.AggregateInventoryPage{}, nil
}

type stubContainerImageAggStore struct {
	count supplychain.ContainerImageIdentityAggregateCount
	err   error
}

func (s *stubContainerImageAggStore) CountContainerImageIdentities(context.Context, supplychain.ContainerImageIdentityAggregateFilter) (supplychain.ContainerImageIdentityAggregateCount, error) {
	return s.count, s.err
}

func (s *stubContainerImageAggStore) ContainerImageIdentityInventory(context.Context, supplychain.ContainerImageIdentityAggregateFilter, supplychain.ContainerImageIdentityInventoryDimension, int, int) ([]supplychain.ContainerImageIdentityInventoryRow, error) {
	return nil, nil
}

type stubSBOMAggStore struct {
	count supplychain.SBOMAttestationAttachmentAggregateCount
	err   error
}

func (s *stubSBOMAggStore) CountSBOMAttestationAttachments(context.Context, supplychain.SBOMAttestationAttachmentAggregateFilter) (supplychain.SBOMAttestationAttachmentAggregateCount, error) {
	return s.count, s.err
}

func (s *stubSBOMAggStore) SBOMAttestationAttachmentInventory(context.Context, supplychain.SBOMAttestationAttachmentAggregateFilter, supplychain.SBOMAttestationAttachmentInventoryDimension, int, int) ([]supplychain.SBOMAttestationAttachmentInventoryRow, error) {
	return nil, nil
}

type stubSecurityAlertAggStore struct {
	count supplychain.SecurityAlertReconciliationAggregateCount
	err   error
}

func (s *stubSecurityAlertAggStore) CountSecurityAlertReconciliations(context.Context, supplychain.SecurityAlertReconciliationAggregateFilter) (supplychain.SecurityAlertReconciliationAggregateCount, error) {
	return s.count, s.err
}

func (s *stubSecurityAlertAggStore) SecurityAlertReconciliationInventory(context.Context, supplychain.SecurityAlertReconciliationAggregateFilter, supplychain.SecurityAlertReconciliationInventoryDimension, int, int) ([]supplychain.SecurityAlertReconciliationInventoryRow, error) {
	return nil, nil
}

type stubCollectorReadinessSummaryStore struct {
	mu      sync.Mutex
	summary PostureCollectorReadiness
	err     error
	calls   int
}

func (s *stubCollectorReadinessSummaryStore) SummarizeCollectorReadiness(_ context.Context) (PostureCollectorReadiness, error) {
	s.mu.Lock()
	s.calls++
	s.mu.Unlock()
	return s.summary, s.err
}

type stubSecretContentStore struct {
	querycontract.ContentStore
	mu    sync.Mutex
	rows  []codequery.HardcodedSecretFindingRow
	err   error
	got   codequery.HardcodedSecretInvestigationRequest
	calls int
}

func (s *stubSecretContentStore) InvestigateHardcodedSecrets(_ context.Context, req codequery.HardcodedSecretInvestigationRequest) ([]codequery.HardcodedSecretFindingRow, error) {
	s.mu.Lock()
	s.calls++
	s.got = req
	s.mu.Unlock()
	if s.err != nil {
		return nil, s.err
	}
	if len(req.AllowedRepositoryIDs) == 0 {
		return s.rows, nil
	}
	filtered := make([]codequery.HardcodedSecretFindingRow, 0, len(s.rows))
	for _, row := range s.rows {
		if slices.Contains(req.AllowedRepositoryIDs, row.RepoID) {
			filtered = append(filtered, row)
		}
	}
	return filtered, nil
}

func TestSecurityPostureFullExecutiveSummary(t *testing.T) {
	t.Parallel()
	graph := &stubPostureGraph{
		runFn: func(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
			if strings.Contains(cypher, "CloudSecurityFinding") {
				return []map[string]any{
					{"source_service": "inspector2", "severity": "CRITICAL", "count": int64(4), "exploit_available_count": int64(2), "fix_available_count": int64(3), "cross_tool_deduped_count": int64(1)},
					{"source_service": "guardduty", "severity": "HIGH", "count": int64(6), "exploit_available_count": int64(1), "fix_available_count": int64(0), "cross_tool_deduped_count": int64(1)},
				}, nil
			}
			return nil, nil
		},
		runSingleFn: func(_ context.Context, cypher string, _ map[string]any) (map[string]any, error) {
			switch {
			case strings.Contains(cypher, "ToxicCombinationFinding"):
				return map[string]any{
					"total_findings": int64(5),
					"unique_hosts":   int64(3),
					"critical_count": int64(2),
					"high_count":     int64(3),
				}, nil
			case strings.Contains(cypher, "KubernetesWorkload"):
				return map[string]any{
					"total_workloads":  int64(10),
					"linked_workloads": int64(7),
				}, nil
			case strings.Contains(cypher, "CloudResource"):
				return map[string]any{
					"total_cloud": int64(20),
					"owned_cloud": int64(15),
				}, nil
			}
			return nil, nil
		},
	}
	h := &Handler{
		Neo4j: graph,
		Content: &stubSecretContentStore{
			rows: []codequery.HardcodedSecretFindingRow{
				{RepoID: "repo-1", FindingKind: "aws_access_key", Severity: "critical"},
				{RepoID: "repo-2", FindingKind: "api_token", Severity: "high"},
			},
		},
		ImpactAggregates: &stubImpactAggregateStore{
			countFn: func(_ context.Context, _ impact.AggregateFilter) (impact.AggregateCount, error) {
				return impact.AggregateCount{
					TotalFindings:        40,
					AffectedFindings:     12,
					AffectedRepositories: 2,
					AffectedPackages:     1,
					BySeverity:           map[string]int{"critical": 3, "high": 9},
				}, nil
			},
			inventoryFn: func(_ context.Context, _ impact.AggregateFilter, _ impact.InventoryDimension, _, _ int) (impact.AggregateInventoryPage, error) {
				return impact.AggregateInventoryPage{}, errors.New("unexpected inventory call from posture code leg")
			},
		},
		ContainerImageAggregates: &stubContainerImageAggStore{
			count: supplychain.ContainerImageIdentityAggregateCount{
				TotalIdentities: 10,
				ByOutcome:       map[string]int{"exact_digest": 6, "tag_resolved": 4},
			},
		},
		SBOMAttachmentAggregates: &stubSBOMAggStore{
			count: supplychain.SBOMAttestationAttachmentAggregateCount{
				TotalAttachments:                   8,
				ByAttachmentStatus:                 map[string]int{"attached_verified": 5, "attached_unverified": 3},
				AttachedSBOMDistinctSubjectDigests: 3,
			},
		},
		SecurityAlertAggregates: &stubSecurityAlertAggStore{
			count: supplychain.SecurityAlertReconciliationAggregateCount{
				TotalReconciliations:   20,
				ByReconciliationStatus: map[string]int{"matched": 15, "provider_only": 5},
			},
		},
		CollectorReadiness: &stubCollectorReadinessSummaryStore{
			summary: PostureCollectorReadiness{
				Total:            4,
				Live:             1,
				ZeroObservations: 1,
				Degraded:         1,
				Disabled:         1,
				Available:        true,
			},
		},
		Profile: querycontract.ProfileLocalAuthoritative,
	}

	mux := http.NewServeMux()
	h.Mount(mux)
	req := httptest.NewRequest(http.MethodGet, "/api/v0/security/posture", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var env struct {
		Data  SecurityPostureResponse      `json:"data"`
		Truth *querycontract.TruthEnvelope `json:"truth"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if env.Data.CodeSupplyChain.AffectedFindings != 12 || env.Data.CodeSupplyChain.AffectedRepos != 2 || env.Data.CodeSupplyChain.AffectedPackages != 1 {
		t.Fatalf("code_supply_chain = %+v", env.Data.CodeSupplyChain)
	}
	if env.Data.CloudFindings.TotalFindings != 10 || env.Data.CloudFindings.BySourceService["inspector2"] != 4 || env.Data.CloudFindings.BySeverity["CRITICAL"] != 4 {
		t.Fatalf("cloud_findings = %+v", env.Data.CloudFindings)
	}
	if env.Data.ToxicHosts.TotalFindings != 5 || env.Data.ToxicHosts.UniqueHosts != 3 {
		t.Fatalf("toxic_hosts = %+v", env.Data.ToxicHosts)
	}
	if env.Data.HardcodedSecrets.CandidateCount != 2 {
		t.Fatalf("hardcoded_secrets = %+v", env.Data.HardcodedSecrets)
	}
	if env.Data.CollectorReadiness.Live != 1 || env.Data.CollectorReadiness.ZeroObservations != 1 || env.Data.CollectorReadiness.Degraded != 1 || env.Data.CollectorReadiness.Disabled != 1 {
		t.Fatalf("collector_readiness = %+v", env.Data.CollectorReadiness)
	}
	cov := env.Data.CorrelationCoverage
	if cov.OCILabeledPct == nil || *cov.OCILabeledPct != 60.0 {
		t.Fatalf("oci_labeled_pct = %v, want 60.0", cov.OCILabeledPct)
	}
	// #12852: 3 distinct attached SBOM digests over 6 exact-digest images,
	// not 8 attachment rows over 10 identities of any outcome.
	if cov.SBOMCoveragePct == nil || *cov.SBOMCoveragePct != 50.0 {
		t.Fatalf("sbom_coverage_pct = %v, want 50.0", cov.SBOMCoveragePct)
	}
	if cov.K8sWorkloadLinkedPct == nil || *cov.K8sWorkloadLinkedPct != 70.0 {
		t.Fatalf("k8s_workload_linked_pct = %v, want 70.0", cov.K8sWorkloadLinkedPct)
	}
	if cov.IaCOwnedPct == nil || *cov.IaCOwnedPct != 75.0 {
		t.Fatalf("iac_owned_pct = %v, want 75.0", cov.IaCOwnedPct)
	}
	if cov.DependabotMatchedPct == nil || *cov.DependabotMatchedPct != 75.0 {
		t.Fatalf("dependabot_matched_pct = %v, want 75.0", cov.DependabotMatchedPct)
	}
}

func TestSecurityPostureEmptyGrantShortCircuits(t *testing.T) {
	t.Parallel()
	graph := &stubPostureGraph{}
	h := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	h.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/security/posture", nil)
	ctx := auth.ContextWithAuthContext(req.Context(), auth.AuthContext{Mode: auth.AuthModeScoped})
	req = req.WithContext(ctx)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if graph.calls != 0 {
		t.Fatalf("graph calls = %d, want 0 on empty grant", graph.calls)
	}
	var env struct {
		Data  SecurityPostureResponse      `json:"data"`
		Truth *querycontract.TruthEnvelope `json:"truth"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !env.Data.Scoped || env.Truth == nil || env.Truth.Basis != querycontract.TruthBasisNoBackendRead {
		t.Fatalf("unexpected empty-grant envelope: data=%+v truth=%+v", env.Data, env.Truth)
	}
}

func TestSecurityPostureFailClosedOnSupportsUnavailable(t *testing.T) {
	t.Parallel()
	h := &Handler{
		Neo4j: &stubPostureGraph{},
		ImpactAggregates: &stubImpactAggregateStore{
			countFn: func(context.Context, impact.AggregateFilter) (impact.AggregateCount, error) {
				return impact.AggregateCount{}, impact.ErrFindingSupportsUnavailable
			},
		},
		Profile: querycontract.ProfileLocalAuthoritative,
	}
	mux := http.NewServeMux()
	h.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/security/posture", nil)
	ctx := auth.ContextWithAuthContext(req.Context(), auth.AuthContext{Mode: auth.AuthModeScoped, AllowedRepositoryIDs: []string{"repo-1"}})
	req = req.WithContext(ctx)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
	if got := rec.Header().Get("Retry-After"); got != "30" {
		t.Fatalf("Retry-After = %q, want 30", got)
	}
}

func TestSecurityPostureGracefulOmissionsAndZeroDenominators(t *testing.T) {
	t.Parallel()
	h := &Handler{
		Neo4j: &stubPostureGraph{
			runSingleFn: func(_ context.Context, _ string, _ map[string]any) (map[string]any, error) {
				return map[string]any{}, nil
			},
		},
		Profile: querycontract.ProfileLocalAuthoritative,
	}
	mux := http.NewServeMux()
	h.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/security/posture?account_id=111122223333&environment=prod", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var env struct {
		Data  SecurityPostureResponse      `json:"data"`
		Truth *querycontract.TruthEnvelope `json:"truth"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode: %v", err)
	}
	cov := env.Data.CorrelationCoverage
	if cov.OCILabeledPct != nil || cov.SBOMCoveragePct != nil || cov.K8sWorkloadLinkedPct != nil || cov.IaCOwnedPct != nil || cov.DependabotMatchedPct != nil {
		t.Fatalf("expected all nil coverage pcts when stores/denominators absent, got %+v", cov)
	}
	if env.Truth == nil || len(env.Truth.Omissions) == 0 {
		t.Fatalf("expected explicit truth.omissions when optional stores absent")
	}
}

func TestSecurityPostureValidationAndProfileErrors(t *testing.T) {
	t.Parallel()
	h := &Handler{Neo4j: &stubPostureGraph{}, Profile: querycontract.ProfileLocalLightweight}
	mux := http.NewServeMux()
	h.Mount(mux)

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v0/security/posture", nil))
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("lightweight profile status = %d, want 501", rec.Code)
	}

	h.Profile = querycontract.ProfileLocalAuthoritative
	recBad := httptest.NewRecorder()
	mux.ServeHTTP(recBad, httptest.NewRequest(http.MethodGet, "/api/v0/security/posture?account_id=", nil))
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("empty account_id status = %d, want 400", recBad.Code)
	}

	h.CollectorReadiness = &stubCollectorReadinessSummaryStore{err: errors.New("status timeout")}
	recDeg := httptest.NewRecorder()
	mux.ServeHTTP(recDeg, httptest.NewRequest(http.MethodGet, "/api/v0/security/posture", nil))
	if recDeg.Code != http.StatusOK {
		t.Fatalf("non-fatal status reader failure returned %d, want 200 with omission", recDeg.Code)
	}
}

func TestSecurityPostureCodeLegSinglePassZeroInventoryCalls(t *testing.T) {
	t.Parallel()
	var (
		mu             sync.Mutex
		countCalls     int
		inventoryCalls int
	)
	h := &Handler{
		Neo4j: &stubPostureGraph{},
		ImpactAggregates: &stubImpactAggregateStore{
			countFn: func(_ context.Context, _ impact.AggregateFilter) (impact.AggregateCount, error) {
				mu.Lock()
				countCalls++
				mu.Unlock()
				return impact.AggregateCount{
					TotalFindings:        90000,
					AffectedFindings:     12000,
					AffectedRepositories: 640,
					AffectedPackages:     1250,
					BySeverity:           map[string]int{"critical": 50},
				}, nil
			},
			inventoryFn: func(_ context.Context, _ impact.AggregateFilter, _ impact.InventoryDimension, _, _ int) (impact.AggregateInventoryPage, error) {
				mu.Lock()
				inventoryCalls++
				mu.Unlock()
				return impact.AggregateInventoryPage{}, errors.New("inventory fan-out should not be called")
			},
		},
		Profile: querycontract.ProfileLocalAuthoritative,
	}
	mux := http.NewServeMux()
	h.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/security/posture", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if countCalls != 1 {
		t.Fatalf("CountSupplyChainImpactFindings calls = %d, want 1", countCalls)
	}
	if inventoryCalls != 0 {
		t.Fatalf("SupplyChainImpactInventory calls = %d, want 0 (single-pass count)", inventoryCalls)
	}
	var env struct {
		Data SecurityPostureResponse `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if env.Data.CodeSupplyChain.AffectedRepos != 640 || env.Data.CodeSupplyChain.AffectedPackages != 1250 {
		t.Fatalf("code_supply_chain = %+v, want affected_repos=640 affected_packages=1250", env.Data.CodeSupplyChain)
	}
}

func TestPostureCloudFindingsExcludesSamplesByDefault(t *testing.T) {
	t.Parallel()

	cypher, _ := buildPostureCloudFindingsQuery(querycontract.RepositoryAccessFilter{}, "123456789012")
	if !strings.Contains(cypher, "(f.is_sample IS NULL OR f.is_sample = false)") {
		t.Fatalf("posture cloud findings query must exclude sample findings by default:\n%s", cypher)
	}
}
