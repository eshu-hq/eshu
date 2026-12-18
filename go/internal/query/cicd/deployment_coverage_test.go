// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cicd

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

type deploymentPageEnvelope struct {
	Data  map[string]any              `json:"data"`
	Truth querycontract.TruthEnvelope `json:"truth"`
}

func serveDeploymentsEnvelope(t *testing.T, h *Handler, req *http.Request) deploymentPageEnvelope {
	t.Helper()
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	mux := http.NewServeMux()
	h.Mount(mux)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var env deploymentPageEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode envelope: %v; body=%s", err, rec.Body.String())
	}
	return env
}

// TestListDeploymentsEmptyRepositoryPageExplainsCoverage pins #12974: a
// repository-anchored empty deployments page must not read as an exact "no
// deploys happened". It carries collector readiness, the active
// deployment-permission warning, a list_ci_cd_runs next call because the
// repository has workflow runs, and a truth reason scoped to provider
// Deployments API objects.
func TestListDeploymentsEmptyRepositoryPageExplainsCoverage(t *testing.T) {
	t.Parallel()

	observed := time.Date(2026, 12, 17, 23, 0, 0, 0, time.UTC)
	store := &fakeReadModelStore{coverage: DeploymentCoverage{
		WorkflowRunsObserved: true,
		Warnings: []DeploymentCoverageWarning{{
			ScopeID: "scope-1", Reason: "deployment_permission_denied",
			Message: "deployments read returned 403 Forbidden", ObservedAt: observed,
		}},
	}}
	readiness := &probeOKStore{configured: true}
	env := serveDeploymentsEnvelope(t, &Handler{ReadModel: store, CollectorReadiness: readiness},
		scopedCICDReq("/api/v0/ci-cd/deployments?repository_id=repository:r_1&limit=25", []string{"repository:r_1"}, nil))

	if got := env.Data["count"]; got != float64(0) {
		t.Fatalf("count = %#v, want 0", got)
	}
	if store.coverageCalls != 1 {
		t.Fatalf("coverage probe calls = %d, want 1", store.coverageCalls)
	}
	if got := store.lastCoverage; got.RepositoryID != "repository:r_1" || got.Grant.AllScopes ||
		len(got.Grant.AllowedRepositoryIDs) != 1 || got.Grant.AllowedRepositoryIDs[0] != "repository:r_1" {
		t.Fatalf("coverage filter = %+v, want resolved repository and the caller grant", got)
	}
	readinessBlock, ok := env.Data["collector_readiness"].(map[string]any)
	if !ok || readinessBlock["readiness_state"] != string(querycontract.CollectorListReadinessStateReadyZeroResults) {
		t.Fatalf("collector_readiness = %#v, want ready_zero_results", env.Data["collector_readiness"])
	}
	coverage, ok := env.Data["deployment_coverage"].(map[string]any)
	if !ok {
		t.Fatalf("deployment_coverage = %#v, want object", env.Data["deployment_coverage"])
	}
	if coverage["status"] != "checked" || coverage["source"] != "provider_deployments_api" || coverage["workflow_runs_observed"] != true {
		t.Fatalf("deployment_coverage = %#v, want checked provider_deployments_api with workflow runs", coverage)
	}
	warnings, _ := coverage["warnings"].([]any)
	if len(warnings) != 1 {
		t.Fatalf("deployment_coverage.warnings = %#v, want the permission warning", coverage["warnings"])
	}
	if warning, _ := warnings[0].(map[string]any); warning["reason"] != "deployment_permission_denied" || warning["scope_id"] != "scope-1" {
		t.Fatalf("warning = %#v, want deployment_permission_denied on scope-1", warnings[0])
	}
	calls, _ := env.Data["recommended_next_calls"].([]any)
	if len(calls) != 1 {
		t.Fatalf("recommended_next_calls = %#v, want one list_ci_cd_runs call", env.Data["recommended_next_calls"])
	}
	call, _ := calls[0].(map[string]any)
	args, _ := call["arguments"].(map[string]any)
	if call["tool"] != "list_ci_cd_runs" || args["repository_id"] != "repository:r_1" || args["limit"] != float64(25) {
		t.Fatalf("next call = %#v, want list_ci_cd_runs for repository:r_1 limit 25", call)
	}
	if _, present := args["scope_id"]; present {
		t.Fatalf("next call arguments = %#v, want no scope_id when the request had none", args)
	}
	if !strings.Contains(env.Truth.Reason, "Deployments API") || !strings.Contains(env.Truth.Reason, "list_ci_cd_runs") {
		t.Fatalf("truth.reason = %q, want provider Deployments API scope and the list_ci_cd_runs pointer", env.Truth.Reason)
	}
}

// TestListDeploymentsEmptyPageWithoutRunsSkipsRunsHint pairs the positive case:
// when the repository has no projected workflow runs either, the page still
// reports coverage but recommends no list_ci_cd_runs call.
func TestListDeploymentsEmptyPageWithoutRunsSkipsRunsHint(t *testing.T) {
	t.Parallel()

	store := &fakeReadModelStore{}
	env := serveDeploymentsEnvelope(t, &Handler{ReadModel: store},
		httptest.NewRequest(http.MethodGet, "/api/v0/ci-cd/deployments?repository_id=repository:r_1&scope_id=scope-9", nil))

	coverage, ok := env.Data["deployment_coverage"].(map[string]any)
	if !ok || coverage["status"] != "checked" || coverage["workflow_runs_observed"] != false {
		t.Fatalf("deployment_coverage = %#v, want checked with workflow_runs_observed=false", env.Data["deployment_coverage"])
	}
	if warnings, ok := coverage["warnings"].([]any); !ok || len(warnings) != 0 {
		t.Fatalf("deployment_coverage.warnings = %#v, want an explicit empty list", coverage["warnings"])
	}
	if got := store.lastCoverage; got.ScopeID != "scope-9" || !got.Grant.AllScopes {
		t.Fatalf("coverage filter = %+v, want scope-9 under the unscoped grant", got)
	}
	if _, present := env.Data["recommended_next_calls"]; present {
		t.Fatalf("recommended_next_calls = %#v, want none without workflow runs", env.Data["recommended_next_calls"])
	}
	if _, present := env.Data["collector_readiness"]; present {
		t.Fatalf("collector_readiness = %#v, want absent without a readiness store", env.Data["collector_readiness"])
	}
}

// TestListDeploymentsCoverageProbeOnlyRunsOnAnchoredEmptyFirstPage proves the
// coverage probe costs nothing on pages that already answer the question: a
// non-empty page, an unanchored page, and a past-the-end cursor page.
func TestListDeploymentsCoverageProbeOnlyRunsOnAnchoredEmptyFirstPage(t *testing.T) {
	t.Parallel()

	started := time.Date(2026, 12, 13, 3, 0, 0, 0, time.UTC)
	withRows := &fakeReadModelStore{deployments: []DeploymentRow{{
		ScopeID: "scope-1", Provider: "github_actions", DeploymentID: "d-1", RepositoryID: "repository:r_1", ProviderCreatedAt: &started, ObservedAt: started,
	}}}
	readiness := &probeErrStore{}
	env := serveDeploymentsEnvelope(t, &Handler{ReadModel: withRows, CollectorReadiness: readiness},
		httptest.NewRequest(http.MethodGet, "/api/v0/ci-cd/deployments?repository_id=repository:r_1", nil))
	if withRows.coverageCalls != 0 {
		t.Fatalf("coverage probe calls on a non-empty page = %d, want 0", withRows.coverageCalls)
	}
	if _, present := env.Data["deployment_coverage"]; present {
		t.Fatalf("deployment_coverage on a non-empty page = %#v, want absent", env.Data["deployment_coverage"])
	}
	readinessBlock, _ := env.Data["collector_readiness"].(map[string]any)
	if readinessBlock["readiness_state"] != string(querycontract.CollectorListReadinessStateReadyWithResults) || readiness.calls != 0 {
		t.Fatalf("collector_readiness = %#v (probe calls %d), want ready_with_results without probing", readinessBlock, readiness.calls)
	}

	unanchored := &fakeReadModelStore{}
	env = serveDeploymentsEnvelope(t, &Handler{ReadModel: unanchored},
		httptest.NewRequest(http.MethodGet, "/api/v0/ci-cd/deployments?environment=prod", nil))
	if unanchored.coverageCalls != 0 {
		t.Fatalf("coverage probe calls without repository_id or scope_id = %d, want 0", unanchored.coverageCalls)
	}
	if _, present := env.Data["deployment_coverage"]; present {
		t.Fatalf("deployment_coverage without an anchor = %#v, want absent", env.Data["deployment_coverage"])
	}

	cursor, err := encodeDeploymentCursor(DeploymentMatch{RepositoryID: "repository:r_1"}, DeploymentKeyset{ScopeID: "scope-1", Provider: "github_actions", DeploymentID: "d-1"})
	if err != nil {
		t.Fatalf("encode cursor: %v", err)
	}
	pastEnd := &fakeReadModelStore{}
	serveDeploymentsEnvelope(t, &Handler{ReadModel: pastEnd},
		httptest.NewRequest(http.MethodGet, "/api/v0/ci-cd/deployments?repository_id=repository:r_1&cursor="+cursor, nil))
	if pastEnd.coverageCalls != 0 {
		t.Fatalf("coverage probe calls on a cursor page = %d, want 0", pastEnd.coverageCalls)
	}
}

// TestListDeploymentsCoverageProbeFailureIsExplicit proves a failed coverage
// probe never drops the page and never masquerades as "no runs, no warnings":
// the page reports status unavailable and recommends nothing.
func TestListDeploymentsCoverageProbeFailureIsExplicit(t *testing.T) {
	t.Parallel()

	store := &fakeReadModelStore{coverageErr: errors.New("pg-secret-dsn timeout")}
	env := serveDeploymentsEnvelope(t, &Handler{ReadModel: store},
		httptest.NewRequest(http.MethodGet, "/api/v0/ci-cd/deployments?repository_id=repository:r_1", nil))
	coverage, ok := env.Data["deployment_coverage"].(map[string]any)
	if !ok || coverage["status"] != "unavailable" {
		t.Fatalf("deployment_coverage = %#v, want status unavailable", env.Data["deployment_coverage"])
	}
	if _, present := coverage["workflow_runs_observed"]; present {
		t.Fatalf("deployment_coverage = %#v, want no workflow_runs_observed claim when the probe failed", coverage)
	}
	if strings.Contains(coverage["reason"].(string), "pg-secret-dsn") {
		t.Fatalf("deployment_coverage.reason leaked the backend error: %q", coverage["reason"])
	}
	if _, present := env.Data["recommended_next_calls"]; present {
		t.Fatalf("recommended_next_calls = %#v, want none when the probe failed", env.Data["recommended_next_calls"])
	}
}

// TestListRunsAttachesCollectorReadiness pins the listRuns half of #12974: an
// empty runs page distinguishes not_configured from ready_zero_results.
func TestListRunsAttachesCollectorReadiness(t *testing.T) {
	t.Parallel()

	store := &fakeReadModelStore{}
	env := serveDeploymentsEnvelope(t, &Handler{ReadModel: store, CollectorReadiness: &probeOKStore{configured: false}},
		httptest.NewRequest(http.MethodGet, "/api/v0/ci-cd/runs?repository_id=repository:r_1", nil))
	readinessBlock, ok := env.Data["collector_readiness"].(map[string]any)
	if !ok || readinessBlock["readiness_state"] != string(querycontract.CollectorListReadinessStateNotConfigured) {
		t.Fatalf("collector_readiness = %#v, want not_configured", env.Data["collector_readiness"])
	}
}

func TestBuildDeploymentCoverageQueryAnchorsWarningsOnActiveRunScopes(t *testing.T) {
	t.Parallel()

	query, args := BuildDeploymentCoverageQuery(DeploymentCoverageFilter{
		RepositoryID: "repository:r_1",
		ScopeID:      "scope-1",
		Grant:        ReadModelGrant{AllowedRepositoryIDs: []string{"repository:r_1"}},
	})
	for _, want := range []string{
		"FROM cicd_runs_current",
		"repository_id = $1 AND repository_id <> ''",
		"scope_id = $2",
		"repository_id = ANY($3)",
		"ORDER BY started_at DESC",
		"FROM ingestion_scopes AS scope",
		"fact.generation_id = scope.active_generation_id",
		"fact.fact_kind = 'ci.warning'",
		"fact.domain_family = 'kubernetes_runtime'",
		"fact.is_tombstone = FALSE",
		"fact.payload->>'reason' = ANY($5)",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("coverage SQL missing %q:\n%s", want, query)
		}
	}
	// The grant must bound the run scopes before LIMIT so an out-of-grant
	// scope can never contribute a warning.
	if grant, limit := strings.Index(query, "repository_id = ANY($3)"), strings.Index(query, "LIMIT $4"); grant < 0 || limit < 0 || grant > limit {
		t.Fatalf("grant predicate must precede the run-scope LIMIT:\n%s", query)
	}
	if len(args) != 7 {
		t.Fatalf("args = %#v, want repository, scope, grant, run cap, reasons, warning cap, row cap", args)
	}
}
