// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package chain

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/graph"
)

func osPackageFindingRowForRuntimeContext() impact.FindingRow {
	return impact.FindingRow{
		FindingID:     "finding-os-1",
		CVEID:         "CVE-2026-0001",
		PackageID:     "os://debian/openssl",
		Ecosystem:     "os",
		RepositoryID:  "repository:r_217415d9",
		SubjectDigest: "sha256:abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789ab",
		Status:        "affected_exact",
		MatchReason:   "dpkg_exact_affected_version",
		EvidencePath:  []string{chain.VulnerabilityOSPackageFactKind, facts.ScannerWorkerAnalysisFactKind},
	}
}

func TestApplySupplyChainRuntimeContextThreadsScopedGrants(t *testing.T) {
	t.Parallel()

	store := &graph.FakeRuntimeContextFindingStore{ByRepo: map[string]impact.RuntimeContext{}}
	handler := &Handler{ImpactFindings: store}
	access := querycontract.RepositoryAccessFilter{
		AllowedRepositoryIDs: []string{"repository:r_217415d9"},
		AllowedScopeIDs:      []string{"scope:5747:tenant-a"},
	}

	rows := []impact.FindingRow{osPackageFindingRowForRuntimeContext()}
	if err := handler.applySupplyChainRuntimeContext(context.Background(), rows, access); err != nil {
		t.Fatalf("applySupplyChainRuntimeContext() error = %v, want nil", err)
	}
	if got, want := store.AllowedRepoIDs, access.AllowedRepositoryIDs; !slices.Equal(got, want) {
		t.Fatalf("allowed repository ids = %#v, want %#v", got, want)
	}
	if got, want := store.AllowedScopeIDs, access.AllowedScopeIDs; !slices.Equal(got, want) {
		t.Fatalf("allowed scope ids = %#v, want %#v", got, want)
	}
}

func TestSupplyChainImpactRuntimeContextHandlerThreadsScopeOnlyGrant(t *testing.T) {
	t.Parallel()

	store := &graph.FakeRuntimeContextFindingStore{
		Rows: []impact.FindingRow{osPackageFindingRowForRuntimeContext()},
		ByRepo: map[string]impact.RuntimeContext{
			"repository:r_217415d9": {ServiceIDs: []string{"service:5747:allowed"}},
		},
	}
	handler := &Handler{ImpactFindings: store}
	mux := http.NewServeMux()
	handler.Mount(mux)
	req := httptest.NewRequest(
		http.MethodGet,
		"/api/v0/supply-chain/impact/findings?cve_id=CVE-2026-0001&limit=10&profile=comprehensive",
		nil,
	)
	req = req.WithContext(auth.ContextWithAuthContext(req.Context(), auth.AuthContext{
		Mode:            auth.AuthModeScoped,
		TenantID:        "tenant-5747-a",
		WorkspaceID:     "workspace-5747-a",
		AllowedScopeIDs: []string{"scope:5747:tenant-a"},
	}))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body = %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	if got, want := store.AllowedScopeIDs, []string{"scope:5747:tenant-a"}; !slices.Equal(got, want) {
		t.Fatalf("runtime-context allowed scope ids = %#v, want %#v", got, want)
	}
	if len(store.AllowedRepoIDs) != 0 {
		t.Fatalf("runtime-context allowed repository ids = %#v, want empty", store.AllowedRepoIDs)
	}
}

func TestApplySupplyChainRuntimeContextResolvesWorkloadsServicesEnvironments(t *testing.T) {
	t.Parallel()

	store := &graph.FakeRuntimeContextFindingStore{ByRepo: map[string]impact.RuntimeContext{
		"repository:r_217415d9": {
			WorkloadIDs:       []string{"workload:supply-chain-demo-db"},
			ServiceIDs:        []string{"service:demo-db"},
			DeploymentIDs:     []string{"deployment:demo-db-prod"},
			Environments:      []string{"production"},
			CatalogEntityRefs: []string{"component:demo-db"},
			CatalogOwnerRefs:  []string{"group:owners"},
		},
	}}
	handler := &Handler{ImpactFindings: store}

	rows := []impact.FindingRow{osPackageFindingRowForRuntimeContext()}
	if err := handler.applySupplyChainRuntimeContext(context.Background(), rows, querycontract.RepositoryAccessFilter{AllScopes: true}); err != nil {
		t.Fatalf("applySupplyChainRuntimeContext() error = %v, want nil", err)
	}
	ctx := rows[0].RuntimeContext
	if ctx == nil {
		t.Fatal("RuntimeContext = nil, want populated read-time context")
	}
	if ctx.TruthBasis != "read_time_resolved" {
		t.Errorf("TruthBasis = %q, want read_time_resolved", ctx.TruthBasis)
	}
	if len(ctx.WorkloadIDs) != 1 || ctx.WorkloadIDs[0] != "workload:supply-chain-demo-db" {
		t.Errorf("WorkloadIDs = %v, want [workload:supply-chain-demo-db]", ctx.WorkloadIDs)
	}
	if len(ctx.ServiceIDs) != 1 || ctx.ServiceIDs[0] != "service:demo-db" {
		t.Errorf("ServiceIDs = %v, want [service:demo-db]", ctx.ServiceIDs)
	}
	if len(ctx.DeploymentIDs) != 1 || ctx.DeploymentIDs[0] != "deployment:demo-db-prod" {
		t.Errorf("DeploymentIDs = %v, want [deployment:demo-db-prod]", ctx.DeploymentIDs)
	}
	if len(ctx.Environments) != 1 || ctx.Environments[0] != "production" {
		t.Errorf("Environments = %v, want [production]", ctx.Environments)
	}
	if len(store.Called) != 1 || store.Called[0] != "repository:r_217415d9" {
		t.Errorf("reader repositories = %v, want [repository:r_217415d9]", store.Called)
	}
	// The baked filter fields MUST NOT be backfilled from read-time context —
	// #5747 filters current runtime facts independently, so response enrichment
	// must leave the reducer-owned payload untouched.
	if len(rows[0].WorkloadIDs) != 0 {
		t.Errorf("baked WorkloadIDs = %v, want untouched empty (no backfill)", rows[0].WorkloadIDs)
	}
}

func TestApplySupplyChainRuntimeContextKeepsRepeatedDigestEvidenceWithinRowPlan(t *testing.T) {
	t.Parallel()

	first := osPackageFindingRowForRuntimeContext()
	first.RepositoryID = "repository:r_first"
	first.Environments = []string{"production"}
	second := first
	second.FindingID = "finding-os-2"
	second.RepositoryID = "repository:r_second"
	second.Environments = []string{"staging"}
	store := &graph.FakeRuntimeContextFindingStore{
		ByRepo: map[string]impact.RuntimeContext{
			first.RepositoryID:  {},
			second.RepositoryID: {},
		},
		ByDigest: map[string]map[string]string{
			first.SubjectDigest: {
				"production": impact.RuntimeEnvironmentEvidenceDeployEvent,
				"staging":    impact.RuntimeEnvironmentEvidenceDeclared,
			},
		},
	}
	rows := []impact.FindingRow{first, second}
	if err := (&Handler{ImpactFindings: store}).applySupplyChainRuntimeContext(
		context.Background(),
		rows,
		querycontract.RepositoryAccessFilter{AllScopes: true},
	); err != nil {
		t.Fatalf("applySupplyChainRuntimeContext() error = %v, want nil", err)
	}

	for index, want := range []struct {
		environment string
		evidence    string
	}{
		{environment: "production", evidence: impact.RuntimeEnvironmentEvidenceDeployEvent},
		{environment: "staging", evidence: impact.RuntimeEnvironmentEvidenceDeclared},
	} {
		contextValue := rows[index].RuntimeContext
		if contextValue == nil {
			t.Fatalf("row %d runtime context = nil", index)
		}
		if len(contextValue.Environments) != 1 || contextValue.Environments[0] != want.environment {
			t.Fatalf("row %d environments = %#v, want [%s]", index, contextValue.Environments, want.environment)
		}
		if len(contextValue.EnvironmentEvidence) != 1 || contextValue.EnvironmentEvidence[want.environment] != want.evidence {
			t.Fatalf("row %d evidence = %#v, want %s=%s", index, contextValue.EnvironmentEvidence, want.environment, want.evidence)
		}
	}
}

func TestApplySupplyChainRuntimeContextCapsRepeatedDigestPageEvidenceAtCandidateBudget(t *testing.T) {
	t.Parallel()

	const rowCount = ImpactFindingMaxLimit
	const repositoryID = "repository:r_repeated_digest_budget"
	rows := make([]impact.FindingRow, rowCount)
	confirmed := make(map[string]string, rowCount)
	for index := range rows {
		environment := fmt.Sprintf("environment-%03d", index)
		rows[index] = osPackageFindingRowForRuntimeContext()
		rows[index].FindingID = fmt.Sprintf("finding-os-%03d", index)
		rows[index].RepositoryID = repositoryID
		rows[index].Environments = []string{environment}
		confirmed[environment] = impact.RuntimeEnvironmentEvidenceDeployEvent
	}
	store := &graph.FakeRuntimeContextFindingStore{
		ByRepo: map[string]impact.RuntimeContext{repositoryID: {}},
		ByDigest: map[string]map[string]string{
			rows[0].SubjectDigest: confirmed,
		},
	}
	if err := (&Handler{ImpactFindings: store}).applySupplyChainRuntimeContext(
		context.Background(),
		rows,
		querycontract.RepositoryAccessFilter{AllScopes: true},
	); err != nil {
		t.Fatalf("applySupplyChainRuntimeContext() error = %v, want nil", err)
	}

	totalEvidence := 0
	for index, row := range rows {
		wantEnvironment := fmt.Sprintf("environment-%03d", index)
		if row.RuntimeContext == nil {
			t.Fatalf("row %d runtime context = nil", index)
		}
		if got := row.RuntimeContext.EnvironmentEvidence; len(got) != 1 || got[wantEnvironment] != impact.RuntimeEnvironmentEvidenceDeployEvent {
			t.Fatalf("row %d evidence = %#v, want only %s=deploy_event", index, got, wantEnvironment)
		}
		probe := row.RuntimeContext.EnvironmentEvidenceProbe
		if probe == nil || probe.CandidateLimit != 1 || probe.CandidatesTruncated {
			t.Fatalf("row %d probe = %#v, want limit=1 truncated=false", index, probe)
		}
		totalEvidence += len(row.RuntimeContext.EnvironmentEvidence)
	}
	if totalEvidence > MaxRuntimeEnvironmentCandidates {
		t.Fatalf("serialized exact-digest evidence entries = %d, want <= %d", totalEvidence, MaxRuntimeEnvironmentCandidates)
	}
}

func TestApplySupplyChainRuntimeContextHonestEmptyForRepoWithNoWorkloads(t *testing.T) {
	t.Parallel()

	// Repo exists but has no workload/service/env facts yet (fresh ingest):
	// the context is present and labeled, with empty lists — not an error,
	// not a silently-missing field a caller could misread as "never scanned".
	store := &graph.FakeRuntimeContextFindingStore{ByRepo: map[string]impact.RuntimeContext{}}
	handler := &Handler{ImpactFindings: store}

	rows := []impact.FindingRow{osPackageFindingRowForRuntimeContext()}
	if err := handler.applySupplyChainRuntimeContext(context.Background(), rows, querycontract.RepositoryAccessFilter{AllScopes: true}); err != nil {
		t.Fatalf("applySupplyChainRuntimeContext() error = %v, want nil", err)
	}
	ctx := rows[0].RuntimeContext
	if ctx == nil {
		t.Fatal("RuntimeContext = nil, want honest empty context for repo with no runtime facts")
	}
	if ctx.TruthBasis != "read_time_resolved" {
		t.Errorf("TruthBasis = %q, want read_time_resolved", ctx.TruthBasis)
	}
	if len(ctx.WorkloadIDs) != 0 || len(ctx.ServiceIDs) != 0 || len(ctx.Environments) != 0 {
		t.Errorf("context = %+v, want empty lists", ctx)
	}
}

func TestApplySupplyChainRuntimeContextSkipsFindingWithNoRepositoryAnchor(t *testing.T) {
	t.Parallel()

	store := &graph.FakeRuntimeContextFindingStore{ByRepo: map[string]impact.RuntimeContext{
		"repository:r_217415d9": {WorkloadIDs: []string{"workload:x"}},
	}}
	handler := &Handler{ImpactFindings: store}

	row := osPackageFindingRowForRuntimeContext()
	row.RepositoryID = ""
	rows := []impact.FindingRow{row}
	if err := handler.applySupplyChainRuntimeContext(context.Background(), rows, querycontract.RepositoryAccessFilter{AllScopes: true}); err != nil {
		t.Fatalf("applySupplyChainRuntimeContext() error = %v, want nil", err)
	}
	if rows[0].RuntimeContext != nil {
		t.Errorf("RuntimeContext = %+v, want nil for finding with no repository anchor", rows[0].RuntimeContext)
	}
	if len(store.Called) != 0 {
		t.Errorf("reader called with %v, want no call when nothing to resolve", store.Called)
	}
}

func TestApplySupplyChainRuntimeContextPropagatesReaderError(t *testing.T) {
	t.Parallel()

	wantErr := errors.New("postgres: connection reset")
	store := &graph.FakeRuntimeContextFindingStore{Err: wantErr}
	handler := &Handler{ImpactFindings: store}

	rows := []impact.FindingRow{osPackageFindingRowForRuntimeContext()}
	err := handler.applySupplyChainRuntimeContext(context.Background(), rows, querycontract.RepositoryAccessFilter{AllScopes: true})
	if !errors.Is(err, wantErr) {
		t.Fatalf("applySupplyChainRuntimeContext() error = %v, want %v", err, wantErr)
	}
}

func TestApplySupplyChainRuntimeContextDeterministicOrdering(t *testing.T) {
	t.Parallel()

	store := &graph.FakeRuntimeContextFindingStore{ByRepo: map[string]impact.RuntimeContext{
		"repository:r_217415d9": {
			WorkloadIDs:   []string{"workload:b", "workload:a"},
			ServiceIDs:    []string{"service:b", "service:a"},
			DeploymentIDs: []string{"deployment:b", "deployment:a"},
			Environments:  []string{"staging", "production"},
		},
	}}
	handler := &Handler{ImpactFindings: store}

	rows := []impact.FindingRow{osPackageFindingRowForRuntimeContext()}
	if err := handler.applySupplyChainRuntimeContext(context.Background(), rows, querycontract.RepositoryAccessFilter{AllScopes: true}); err != nil {
		t.Fatalf("applySupplyChainRuntimeContext() error = %v, want nil", err)
	}
	ctx := rows[0].RuntimeContext
	if ctx.WorkloadIDs[0] != "workload:a" || ctx.WorkloadIDs[1] != "workload:b" {
		t.Errorf("WorkloadIDs = %v, want sorted [workload:a workload:b]", ctx.WorkloadIDs)
	}
	if ctx.Environments[0] != "production" || ctx.Environments[1] != "staging" {
		t.Errorf("Environments = %v, want sorted [production staging]", ctx.Environments)
	}
}

// findingsOnlyStore implements just the findings list port, standing in for
// a legacy store that predates the runtime-context reader. It is local to
// this test (not a twin of root's recordingSupplyChainImpactFindingStore,
// which also records filters for route-level assertions this package does
// not need).
type findingsOnlyStore struct{}

func (findingsOnlyStore) ListSupplyChainImpactFindings(
	context.Context,
	impact.FindingFilter,
) ([]impact.FindingRow, error) {
	return nil, nil
}

func TestApplySupplyChainRuntimeContextStoreWithoutReaderIsNoOp(t *testing.T) {
	t.Parallel()

	// A handler whose store does not implement the runtime-context reader
	// (legacy store or a test double) leaves rows untouched rather than
	// erroring — the feature degrades to the pre-#5746 response shape.
	handler := &Handler{ImpactFindings: findingsOnlyStore{}}
	rows := []impact.FindingRow{osPackageFindingRowForRuntimeContext()}
	if err := handler.applySupplyChainRuntimeContext(context.Background(), rows, querycontract.RepositoryAccessFilter{AllScopes: true}); err != nil {
		t.Fatalf("applySupplyChainRuntimeContext() error = %v, want nil", err)
	}
	if rows[0].RuntimeContext != nil {
		t.Errorf("RuntimeContext = %+v, want nil without a reader", rows[0].RuntimeContext)
	}
}

type fakeK8sNamespaceEnvFindingStore struct {
	*graph.FakeRuntimeContextFindingStore
	byDigestK8sEnvs map[string][]string
	k8sDigests      []string
	k8sRepos        []string
	k8sScopes       []string
	k8sErr          error
}

func (f *fakeK8sNamespaceEnvFindingStore) ListSupplyChainImpactKubernetesNamespaceEnvironments(
	_ context.Context,
	subjectDigests []string,
	allowedRepositoryIDs []string,
	allowedScopeIDs []string,
) (map[string][]string, error) {
	f.k8sDigests = append([]string(nil), subjectDigests...)
	f.k8sRepos = append([]string(nil), allowedRepositoryIDs...)
	f.k8sScopes = append([]string(nil), allowedScopeIDs...)
	if f.k8sErr != nil {
		return nil, f.k8sErr
	}
	return f.byDigestK8sEnvs, nil
}

func TestApplySupplyChainRuntimeContextMergesDigestScopedK8sEnvironmentsAfterPlan(t *testing.T) {
	t.Parallel()

	running := osPackageFindingRowForRuntimeContext()
	running.FindingID = "finding-running"
	running.RepositoryID = "repository:r_shared"
	running.SubjectDigest = "sha256:running-digest"

	idleSameRepo := osPackageFindingRowForRuntimeContext()
	idleSameRepo.FindingID = "finding-idle"
	idleSameRepo.RepositoryID = "repository:r_shared"
	idleSameRepo.SubjectDigest = "sha256:idle-digest"

	emptyDigestSameRepo := osPackageFindingRowForRuntimeContext()
	emptyDigestSameRepo.FindingID = "finding-empty-digest"
	emptyDigestSameRepo.RepositoryID = "repository:r_shared"
	emptyDigestSameRepo.SubjectDigest = ""

	standaloneDigest := osPackageFindingRowForRuntimeContext()
	standaloneDigest.FindingID = "finding-standalone"
	standaloneDigest.RepositoryID = ""
	standaloneDigest.SubjectDigest = "sha256:standalone-digest"

	base := &graph.FakeRuntimeContextFindingStore{
		ByRepo: map[string]impact.RuntimeContext{
			"repository:r_shared": {Environments: []string{"qa"}},
		},
		ByDigest: map[string]map[string]string{
			"sha256:running-digest": {"qa": impact.RuntimeEnvironmentEvidenceDeployEvent},
		},
	}
	store := &fakeK8sNamespaceEnvFindingStore{
		FakeRuntimeContextFindingStore: base,
		byDigestK8sEnvs: map[string][]string{
			"sha256:running-digest":    {"prod"},
			"sha256:standalone-digest": {"stage"},
		},
	}

	rows := []impact.FindingRow{running, idleSameRepo, emptyDigestSameRepo, standaloneDigest}
	access := querycontract.RepositoryAccessFilter{
		AllowedRepositoryIDs: []string{"repository:r_shared"},
		AllowedScopeIDs:      []string{"scope:cluster:prod"},
	}
	if err := (&Handler{ImpactFindings: store}).applySupplyChainRuntimeContext(context.Background(), rows, access); err != nil {
		t.Fatalf("applySupplyChainRuntimeContext() error = %v", err)
	}

	// 1. Running digest gets both repo CI/CD "qa" and digest-scoped K8s "prod",
	//    while EnvironmentEvidence contains ONLY CI/CD "qa" (never fabricates
	//    #5426 evidence for K8s "prod") and PlanRuntimeEnvironmentCandidates
	//    never sees "prod" (does not consume CI/CD probe budget).
	if got, want := rows[0].RuntimeContext.Environments, []string{"prod", "qa"}; !slices.Equal(got, want) {
		t.Fatalf("running environments = %v, want %v", got, want)
	}
	if _, leaked := rows[0].RuntimeContext.EnvironmentEvidence["prod"]; leaked {
		t.Fatalf("running EnvironmentEvidence polluted by K8s env: %#v", rows[0].RuntimeContext.EnvironmentEvidence)
	}
	for _, cand := range base.EnvCandidates {
		if cand.Environment == "prod" || cand.Environment == "stage" {
			t.Fatalf("PlanRuntimeEnvironmentCandidates consumed CI/CD probe budget for K8s env %+v", cand)
		}
	}

	// 2. Idle digest and empty-digest findings on the SAME repository MUST NOT
	//    inherit "prod" from running digest (zero repository-coincident leakage).
	if got, want := rows[1].RuntimeContext.Environments, []string{"qa"}; !slices.Equal(got, want) {
		t.Fatalf("idleSameRepo environments = %v, want %v (leaked cross-digest)", got, want)
	}
	if got, want := rows[2].RuntimeContext.Environments, []string{"qa"}; !slices.Equal(got, want) {
		t.Fatalf("emptyDigestSameRepo environments = %v, want %v (leaked to empty digest)", got, want)
	}

	// 3. Standalone digest finding (RepositoryID == "") populates digest-scoped
	//    K8s environments cleanly.
	if rows[3].RuntimeContext == nil {
		t.Fatal("standaloneDigest RuntimeContext = nil, want populated digest-scoped context")
	}
	if got, want := rows[3].RuntimeContext.Environments, []string{"stage"}; !slices.Equal(got, want) {
		t.Fatalf("standaloneDigest environments = %v, want %v", got, want)
	}
	if len(rows[3].RuntimeContext.EnvironmentEvidence) != 0 {
		t.Fatalf("standaloneDigest EnvironmentEvidence = %#v, want empty", rows[3].RuntimeContext.EnvironmentEvidence)
	}

	// 4. Scoped grants forwarded cleanly to the K8s digest reader.
	if !slices.Equal(store.k8sRepos, access.AllowedRepositoryIDs) || !slices.Equal(store.k8sScopes, access.AllowedScopeIDs) {
		t.Fatalf("k8s reader grants = repos:%v scopes:%v, want repos:%v scopes:%v",
			store.k8sRepos, store.k8sScopes, access.AllowedRepositoryIDs, access.AllowedScopeIDs)
	}
}
