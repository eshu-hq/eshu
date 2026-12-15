// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/codequery"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	supplychain "github.com/eshu-hq/eshu/go/internal/query/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
)

func TestSecurityPostureScopeOnlyTokenNoSecretOrReadinessLeak(t *testing.T) {
	t.Parallel()
	secretStore := &stubSecretContentStore{
		rows: []codequery.HardcodedSecretFindingRow{
			{RepoID: "repo-tenant-b", RelativePath: "prod.env", LineNumber: 12, FindingKind: "aws_access_key", Severity: "critical"},
		},
	}
	readinessStore := &stubCollectorReadinessSummaryStore{
		summary: PostureCollectorReadiness{Total: 10, Live: 8, Degraded: 1, Disabled: 1, Available: true},
	}
	h := &Handler{
		Neo4j:              &stubPostureGraph{},
		Content:            secretStore,
		CollectorReadiness: readinessStore,
		Profile:            querycontract.ProfileLocalAuthoritative,
	}
	mux := http.NewServeMux()
	h.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/security/posture", nil)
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
	if readinessStore.calls != 0 {
		t.Fatalf("F2 leak: CollectorReadiness called %d times for scoped caller, want 0", readinessStore.calls)
	}

	var env struct {
		Data  SecurityPostureResponse      `json:"data"`
		Truth *querycontract.TruthEnvelope `json:"truth"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if env.Data.HardcodedSecrets.CandidateCount != 0 {
		t.Fatalf("F1 leak: CandidateCount = %d, want 0 for non-repo AWS scope token", env.Data.HardcodedSecrets.CandidateCount)
	}
	if env.Data.CollectorReadiness.Available || env.Data.CollectorReadiness.Total != 0 || env.Data.CollectorReadiness.Live != 0 {
		t.Fatalf("F2 leak: collector_readiness = %+v, want unavailable zero counts for scoped caller", env.Data.CollectorReadiness)
	}
	hasReadinessOmission := false
	for _, om := range env.Truth.Omissions {
		if om.Section == "collector_readiness" && strings.Contains(om.Detail, "NOT_OBSERVED: global collector fleet readiness is omitted for scoped callers") {
			hasReadinessOmission = true
		}
	}
	if !hasReadinessOmission {
		t.Fatalf("F2 missing scoped collector_readiness omission; got %+v", env.Truth.Omissions)
	}
	assertOmissionsSorted(t, env.Truth.Omissions)
}

func TestSecurityPostureScopedSecretFailClosedAndGitScopeCanonicalResolution(t *testing.T) {
	t.Parallel()
	secretStore := &stubSecretContentStore{
		rows: []codequery.HardcodedSecretFindingRow{
			{RepoID: "repo-a", RelativePath: "a.env", LineNumber: 1, FindingKind: "api_token", Severity: "high"},
			{RepoID: "repo-b", RelativePath: "b.env", LineNumber: 2, FindingKind: "aws_access_key", Severity: "critical"},
		},
	}
	h := &Handler{
		Neo4j:   &stubPostureGraph{},
		Content: secretStore,
		Profile: querycontract.ProfileLocalAuthoritative,
	}

	// Fail closed: scoped filter with zero resolved search IDs must skip calling InvestigateHardcodedSecrets.
	blankAccess := querycontract.RepositoryAccessFilter{
		AllScopes:       false,
		AllowedScopeIDs: []string{""},
	}
	respBlank, _, err := h.executeSecurityPosture(context.Background(), blankAccess, SecurityPostureFilters{}, DefaultPostureTimeout)
	if err != nil {
		t.Fatalf("executeSecurityPosture(blank): %v", err)
	}
	if secretStore.calls != 0 {
		t.Fatalf("InvestigateHardcodedSecrets called %d times on empty resolved IDs, want 0", secretStore.calls)
	}
	if respBlank.HardcodedSecrets.CandidateCount != 0 {
		t.Fatalf("CandidateCount = %d, want 0", respBlank.HardcodedSecrets.CandidateCount)
	}

	// Git-scope-only token resolves canonical repository ID via WithCanonicalScopeRepositories().
	gitAccess := querycontract.RepositoryAccessFilter{
		AllScopes:       false,
		AllowedScopeIDs: []string{fmt.Sprintf("%srepo-a", querycontract.GitRepositoryScopePrefix)},
	}
	respGit, _, err := h.executeSecurityPosture(context.Background(), gitAccess, SecurityPostureFilters{}, DefaultPostureTimeout)
	if err != nil {
		t.Fatalf("executeSecurityPosture(git): %v", err)
	}
	if !slices.Contains(secretStore.got.AllowedRepositoryIDs, "repo-a") {
		t.Fatalf("AllowedRepositoryIDs = %v, want canonical repo-a", secretStore.got.AllowedRepositoryIDs)
	}
	if respGit.HardcodedSecrets.CandidateCount != 1 {
		t.Fatalf("CandidateCount = %d, want 1 (repo-a only, excluding repo-b)", respGit.HardcodedSecrets.CandidateCount)
	}
}

func TestSecurityPostureUnscopedFilteredReadinessOmission(t *testing.T) {
	t.Parallel()
	readinessStore := &stubCollectorReadinessSummaryStore{
		summary: PostureCollectorReadiness{Total: 3, Live: 3, Available: true},
	}
	h := &Handler{
		Neo4j:              &stubPostureGraph{},
		CollectorReadiness: readinessStore,
		Profile:            querycontract.ProfileLocalAuthoritative,
	}
	mux := http.NewServeMux()
	h.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/security/posture?account_id=111122223333", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var env struct {
		Data  SecurityPostureResponse      `json:"data"`
		Truth *querycontract.TruthEnvelope `json:"truth"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !env.Data.CollectorReadiness.Available || env.Data.CollectorReadiness.Total != 3 {
		t.Fatalf("collector_readiness = %+v, want available total=3", env.Data.CollectorReadiness)
	}
	found := false
	for _, om := range env.Truth.Omissions {
		if om.Section == "collector_readiness" && strings.Contains(om.Detail, "deployment-wide") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected deployment-wide collector_readiness omission for filtered unscoped call; got %+v", env.Truth.Omissions)
	}
}

func TestSecurityPostureSBOMErrorDoesNotFabricateZeroAndNoContradictingOmissions(t *testing.T) {
	t.Parallel()
	h := &Handler{
		Neo4j: &stubPostureGraph{
			runSingleFn: func(_ context.Context, cypher string, _ map[string]any) (map[string]any, error) {
				if strings.Contains(cypher, "KubernetesWorkload") || strings.Contains(cypher, "CloudResource") {
					return nil, errors.New("coverage query timeout")
				}
				return map[string]any{}, nil
			},
		},
		ContainerImageAggregates: &stubContainerImageAggStore{
			count: supplychain.ContainerImageIdentityAggregateCount{
				TotalIdentities: 10,
				ByOutcome:       map[string]int{"exact_digest": 7},
			},
		},
		SBOMAttachmentAggregates: &stubSBOMAggStore{
			err: errors.New("sbom store timeout"),
		},
		SecurityAlertAggregates: &stubSecurityAlertAggStore{
			err: errors.New("alert store timeout"),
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
		t.Fatalf("decode: %v", err)
	}
	if env.Data.CorrelationCoverage.OCILabeledPct == nil || *env.Data.CorrelationCoverage.OCILabeledPct != 70.0 {
		t.Fatalf("oci_labeled_pct = %v, want 70.0", env.Data.CorrelationCoverage.OCILabeledPct)
	}
	if env.Data.CorrelationCoverage.SBOMCoveragePct != nil {
		t.Fatalf("F3 bug: sbom_coverage_pct = %v, want nil when SBOM store failed", *env.Data.CorrelationCoverage.SBOMCoveragePct)
	}
	for _, om := range env.Truth.Omissions {
		if strings.HasPrefix(om.Section, "correlation_coverage.") && strings.Contains(om.Detail, "NOT_OBSERVED: zero") {
			t.Fatalf("F3 bug: contradicting NOT_OBSERVED omission emitted after read failure: %+v", om)
		}
	}
	assertOmissionsSorted(t, env.Truth.Omissions)
}

func TestSecurityPostureSinglePassUncappedCountsAndCountFailureOmission(t *testing.T) {
	t.Parallel()

	t.Run("exact_uncapped_repo_and_package_counts_without_inventory_fanout", func(t *testing.T) {
		t.Parallel()
		inventoryCalls := 0
		h := &Handler{
			Neo4j: &stubPostureGraph{},
			ImpactAggregates: &stubImpactAggregateStore{
				countFn: func(context.Context, impact.AggregateFilter) (impact.AggregateCount, error) {
					return impact.AggregateCount{
						TotalFindings:        600,
						AffectedFindings:     550,
						AffectedRepositories: 501,
						AffectedPackages:     720,
					}, nil
				},
				inventoryFn: func(context.Context, impact.AggregateFilter, impact.InventoryDimension, int, int) (impact.AggregateInventoryPage, error) {
					inventoryCalls++
					return impact.AggregateInventoryPage{}, errors.New("unexpected inventory call")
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
		if inventoryCalls != 0 {
			t.Fatalf("inventoryCalls = %d, want 0", inventoryCalls)
		}
		var env struct {
			Data  SecurityPostureResponse      `json:"data"`
			Truth *querycontract.TruthEnvelope `json:"truth"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if env.Data.CodeSupplyChain.AffectedRepos != 501 || env.Data.CodeSupplyChain.AffectedPackages != 720 {
			t.Fatalf("code_supply_chain = %+v, want exact affected_repos=501 affected_packages=720", env.Data.CodeSupplyChain)
		}
		assertOmissionsSorted(t, env.Truth.Omissions)
	})

	t.Run("non_fatal_count_failure_emits_code_supply_chain_omission", func(t *testing.T) {
		t.Parallel()
		h := &Handler{
			Neo4j: &stubPostureGraph{},
			ImpactAggregates: &stubImpactAggregateStore{
				countFn: func(context.Context, impact.AggregateFilter) (impact.AggregateCount, error) {
					return impact.AggregateCount{}, errors.New("aggregate query failed")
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
			t.Fatalf("decode: %v", err)
		}
		gotOmission := false
		for _, om := range env.Truth.Omissions {
			if om.Section == "code_supply_chain" && strings.Contains(om.Detail, "failed") {
				gotOmission = true
			}
		}
		if !gotOmission {
			t.Fatalf("expected code_supply_chain failure omission; got %+v", env.Truth.Omissions)
		}
		assertOmissionsSorted(t, env.Truth.Omissions)
	})
}

func assertOmissionsSorted(t *testing.T, omissions []querycontract.TruthOmission) {
	t.Helper()
	for i := 1; i < len(omissions); i++ {
		prev, cur := omissions[i-1], omissions[i]
		if prev.Section > cur.Section || (prev.Section == cur.Section && prev.Detail > cur.Detail) {
			t.Fatalf("F8 omissions not sorted at index %d: prev=%+v cur=%+v", i, prev, cur)
		}
	}
}
