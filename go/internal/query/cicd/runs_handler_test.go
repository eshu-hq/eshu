// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cicd

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

type fakeReadModelStore struct {
	runs        []RunRow
	deployments []DeploymentRow
	err         error
	lastRun     RunsFilter
	lastDeploy  DeploymentsFilter
	runCalls    int
	deployCalls int

	coverage      DeploymentCoverage
	coverageErr   error
	lastCoverage  DeploymentCoverageFilter
	coverageCalls int
}

func (f *fakeReadModelStore) DeploymentCoverage(_ context.Context, filter DeploymentCoverageFilter) (DeploymentCoverage, error) {
	f.coverageCalls++
	f.lastCoverage = filter
	if f.coverageErr != nil {
		return DeploymentCoverage{}, f.coverageErr
	}
	return f.coverage, nil
}

func (f *fakeReadModelStore) ListRuns(_ context.Context, filter RunsFilter) ([]RunRow, error) {
	f.runCalls++
	f.lastRun = filter
	if f.err != nil {
		return nil, f.err
	}
	return f.runs, nil
}

func (f *fakeReadModelStore) ListDeployments(_ context.Context, filter DeploymentsFilter) ([]DeploymentRow, error) {
	f.deployCalls++
	f.lastDeploy = filter
	if f.err != nil {
		return nil, f.err
	}
	return f.deployments, nil
}

func scopedCICDReq(target string, repos, scopes []string) *http.Request {
	req := httptest.NewRequest(http.MethodGet, target, nil)
	ctx := auth.ContextWithAuthContext(req.Context(), auth.AuthContext{
		Mode:                 auth.AuthModeScoped,
		TenantID:             "tenant-a",
		WorkspaceID:          "ws-a",
		AllowedRepositoryIDs: repos,
		AllowedScopeIDs:      scopes,
	})
	return req.WithContext(ctx)
}

func TestListRunsAndDeploymentsFiltersPaginationAndScope(t *testing.T) {
	t.Parallel()
	started := time.Date(2026, 12, 13, 3, 0, 0, 0, time.UTC)
	obs := time.Date(2026, 12, 13, 3, 5, 0, 0, time.UTC)
	store := &fakeReadModelStore{
		runs: []RunRow{
			{ScopeID: "scope-1", Provider: "github_actions", RunID: "101", RunAttempt: "1", RepositoryID: "repository:r_1", WorkflowName: "ci", CommitSHA: "abc", Branch: "main", Environment: "prod", Status: "completed", StartedAt: &started, ObservedAt: obs},
			{ScopeID: "scope-1", Provider: "github_actions", RunID: "102", RunAttempt: "1", RepositoryID: "repository:r_1", WorkflowName: "ci", CommitSHA: "abc", Branch: "main", Environment: "prod", Status: "completed", StartedAt: &started, ObservedAt: obs},
		},
		deployments: []DeploymentRow{
			{ScopeID: "scope-1", Provider: "github", DeploymentID: "d-1", RepositoryID: "repository:r_1", Environment: "prod", CommitSHA: "abc", Branch: "main", Status: "success", ProviderCreatedAt: &started, ObservedAt: obs},
			{ScopeID: "scope-1", Provider: "github", DeploymentID: "d-2", RepositoryID: "repository:r_1", Environment: "prod", CommitSHA: "abc", Branch: "main", Status: "success", ProviderCreatedAt: &started, ObservedAt: obs},
		},
	}
	mux := http.NewServeMux()
	(&Handler{ReadModel: store}).Mount(mux)

	runTarget := "/api/v0/ci-cd/runs?repository_id=repository:r_1&workflow_name=ci&commit_sha=abc&branch=main&environment=prod&status=completed&provider=github_actions&scope_id=scope-1&limit=1"
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, scopedCICDReq(runTarget, []string{"repository:r_1"}, []string{"scope-1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("runs status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if store.lastRun.Match.WorkflowName != "ci" || store.lastRun.Match.CommitSHA != "abc" ||
		store.lastRun.Match.Branch != "main" || store.lastRun.Match.Environment != "prod" ||
		store.lastRun.Match.Status != "completed" || store.lastRun.Match.Provider != "github_actions" {
		t.Fatalf("captured run filter = %+v", store.lastRun)
	}
	var runBody map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &runBody); err != nil {
		t.Fatalf("decode runs: %v", err)
	}
	runCursor, _ := runBody["next_cursor"].(string)
	if runCursor == "" || runBody["truncated"] != true {
		t.Fatalf("expected truncated runs cursor: %+v", runBody)
	}
	if runPg, ok := runBody["pagination"].(map[string]any); !ok || runPg["mode"] != "cursor" || runPg["has_more"] != true {
		t.Fatalf("expected cursor pagination metadata on runs: %+v", runBody["pagination"])
	}
	recRunP2 := httptest.NewRecorder()
	mux.ServeHTTP(recRunP2, scopedCICDReq(runTarget+"&cursor="+url.QueryEscape(runCursor), []string{"repository:r_1"}, []string{"scope-1"}))
	if recRunP2.Code != http.StatusOK || store.lastRun.After == nil || store.lastRun.After.RunID != "101" {
		t.Fatalf("runs page 2 status=%d after=%+v", recRunP2.Code, store.lastRun.After)
	}
	recRunMismatch := httptest.NewRecorder()
	mux.ServeHTTP(recRunMismatch, httptest.NewRequest(http.MethodGet, "/api/v0/ci-cd/runs?status=queued&cursor="+url.QueryEscape(runCursor), nil))
	if recRunMismatch.Code != http.StatusBadRequest {
		t.Fatalf("runs cursor mismatch status = %d, want 400", recRunMismatch.Code)
	}

	depTarget := "/api/v0/ci-cd/deployments?repository_id=repository:r_1&environment=prod&commit_sha=abc&branch=main&status=success&provider=github&scope_id=scope-1&limit=1"
	recDep := httptest.NewRecorder()
	mux.ServeHTTP(recDep, scopedCICDReq(depTarget, []string{"repository:r_1"}, []string{"scope-1"}))
	if recDep.Code != http.StatusOK {
		t.Fatalf("deployments status = %d, want 200; body=%s", recDep.Code, recDep.Body.String())
	}
	var depBody map[string]any
	if err := json.Unmarshal(recDep.Body.Bytes(), &depBody); err != nil {
		t.Fatalf("decode deployments: %v", err)
	}
	depCursor, _ := depBody["next_cursor"].(string)
	if depCursor == "" || depBody["truncated"] != true {
		t.Fatalf("expected truncated deployments cursor: %+v", depBody)
	}
	recDepP2 := httptest.NewRecorder()
	mux.ServeHTTP(recDepP2, scopedCICDReq(depTarget+"&cursor="+url.QueryEscape(depCursor), []string{"repository:r_1"}, []string{"scope-1"}))
	if recDepP2.Code != http.StatusOK || store.lastDeploy.After == nil || store.lastDeploy.After.DeploymentID != "d-1" {
		t.Fatalf("deployments page 2 status=%d after=%+v", recDepP2.Code, store.lastDeploy.After)
	}

	// Empty scoped grant returns empty 200 without store reads.
	runsBefore, depsBefore := store.runCalls, store.deployCalls
	for _, path := range []string{"/api/v0/ci-cd/runs", "/api/v0/ci-cd/deployments"} {
		recEmpty := httptest.NewRecorder()
		mux.ServeHTTP(recEmpty, scopedCICDReq(path, nil, nil))
		if recEmpty.Code != http.StatusOK {
			t.Fatalf("%s empty grant status = %d, want 200", path, recEmpty.Code)
		}
	}
	if store.runCalls != runsBefore || store.deployCalls != depsBefore {
		t.Fatalf("empty grant touched store: runs %d->%d deps %d->%d", runsBefore, store.runCalls, depsBefore, store.deployCalls)
	}
}

func TestReadModelCICDErrorEnvelopesAndSQLBuilders(t *testing.T) {
	t.Parallel()
	paths := []string{"/api/v0/ci-cd/runs", "/api/v0/ci-cd/deployments"}

	lwMux := http.NewServeMux()
	(&Handler{ReadModel: &fakeReadModelStore{}, Profile: querycontract.ProfileLocalLightweight}).Mount(lwMux)
	for _, p := range paths {
		rec := httptest.NewRecorder()
		lwMux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		if rec.Code != http.StatusNotImplemented {
			t.Fatalf("%s lightweight status = %d, want 501", p, rec.Code)
		}
	}

	nilMux := http.NewServeMux()
	(&Handler{}).Mount(nilMux)
	for _, p := range paths {
		rec := httptest.NewRecorder()
		nilMux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("%s nil store status = %d, want 503", p, rec.Code)
		}
	}

	errMux := http.NewServeMux()
	(&Handler{ReadModel: &fakeReadModelStore{err: errors.New("pg-secret-dsn failure")}}).Mount(errMux)
	for _, p := range paths {
		rec := httptest.NewRecorder()
		errMux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		if rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), "pg-secret-dsn") {
			t.Fatalf("%s err status=%d body=%s", p, rec.Code, rec.Body.String())
		}
	}

	okMux := http.NewServeMux()
	(&Handler{ReadModel: &fakeReadModelStore{}}).Mount(okMux)
	for _, p := range paths {
		recLim := httptest.NewRecorder()
		okMux.ServeHTTP(recLim, httptest.NewRequest(http.MethodGet, p+"?limit=201", nil))
		if recLim.Code != http.StatusBadRequest {
			t.Fatalf("%s limit=201 status = %d, want 400", p, recLim.Code)
		}
		recCur := httptest.NewRecorder()
		okMux.ServeHTTP(recCur, httptest.NewRequest(http.MethodGet, p+"?cursor=invalid!!!", nil))
		if recCur.Code != http.StatusBadRequest {
			t.Fatalf("%s bad cursor status = %d, want 400", p, recCur.Code)
		}
	}

	// Verify SQL ordering and partial-index predicates.
	ts := time.Date(2026, 12, 13, 5, 0, 0, 0, time.UTC)
	runSQL, _ := BuildListRunsQuery(RunsFilter{
		Match: RunMatch{RepositoryID: "repository:r_1", WorkflowName: "ci", CommitSHA: "abc", Branch: "main", Environment: "prod", Status: "completed", Provider: "github_actions", ScopeID: "s1"},
		Grant: ReadModelGrant{AllowedRepositoryIDs: []string{"repository:r_1"}},
		After: &RunKeyset{StartedAt: &ts, ScopeID: "s1", Provider: "github_actions", RunID: "1", RunAttempt: "1"},
		Limit: 25,
	})
	for _, want := range []string{
		"FROM cicd_runs_current",
		"ORDER BY started_at DESC, scope_id ASC, provider ASC, run_id ASC, run_attempt ASC",
		"AND workflow_name <> ''",
		"AND commit_sha <> ''",
		"AND branch <> ''",
		"AND environment <> ''",
	} {
		if !strings.Contains(runSQL, want) {
			t.Fatalf("runs SQL missing %q:\n%s", want, runSQL)
		}
	}

	depSQL, _ := BuildListDeploymentsQuery(DeploymentsFilter{
		Match: DeploymentMatch{RepositoryID: "repository:r_1", Environment: "prod", CommitSHA: "abc", Branch: "main", Status: "success", Provider: "github", ScopeID: "s1"},
		Grant: ReadModelGrant{AllScopes: true},
		After: &DeploymentKeyset{ProviderCreatedAt: &ts, ScopeID: "s1", Provider: "github", DeploymentID: "d-1"},
		Limit: 25,
	})
	for _, want := range []string{
		"FROM cicd_deployments_current",
		"ORDER BY provider_created_at DESC, scope_id ASC, provider ASC, deployment_id ASC",
		"AND environment = $",
		"AND commit_sha <> ''",
		"AND branch <> ''",
	} {
		if !strings.Contains(depSQL, want) {
			t.Fatalf("deployments SQL missing %q:\n%s", want, depSQL)
		}
	}
}
