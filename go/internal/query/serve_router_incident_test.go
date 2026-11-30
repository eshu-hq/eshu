// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query_test

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/incident/model"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/testutil"
)

// coreIncidentRoute builds the core router exactly as eshu-core-api does
// (BuildCoreRouter over one *sql.DB), mounts its incident handler, and
// serves one incident-context request. ctx carries the caller's auth
// context; nil means an unscoped caller.
func coreIncidentRoute(
	t *testing.T,
	answers []testutil.RoutedQueryAnswer,
	ctx context.Context,
	rawQuery string,
) (*httptest.ResponseRecorder, *testutil.ScopeQueryerRecorder) {
	t.Helper()
	database, recorder := testutil.OpenRoutedQueryTestDB(t, answers)
	router, err := query.BuildCoreRouter(query.CoreServeDeps{
		DB:      database,
		Profile: query.ProfileProduction,
	})
	if err != nil {
		t.Fatalf("BuildCoreRouter() error = %v", err)
	}
	if router.Incident == nil {
		t.Fatal("BuildCoreRouter() mounted no incident handler")
	}
	mux := http.NewServeMux()
	router.Incident.Mount(mux)
	target := "/api/v0/incidents/" + testutil.IncidentRuntimeProviderIncidentID + "/context?limit=10"
	if rawQuery != "" {
		target += "&" + rawQuery
	}
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	if ctx != nil {
		req = req.WithContext(ctx)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec, recorder
}

// decodeIncidentEnvelope returns the evidence path of a 200 envelope.
func decodeIncidentEnvelope(t *testing.T, rec *httptest.ResponseRecorder) model.IncidentContextResponse {
	t.Helper()
	var envelope struct {
		Data model.IncidentContextResponse `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode envelope: %v; body = %s", err, rec.Body.String())
	}
	return envelope.Data
}

// incidentQueriesContaining counts dispatched queries containing fragment.
func incidentQueriesContaining(recorder *testutil.ScopeQueryerRecorder, fragment string) int {
	count := 0
	for _, q := range recorder.Queries() {
		if strings.Contains(q, fragment) {
			count++
		}
	}
	return count
}

// incidentQueriesWithFirstArg counts dispatched queries whose $1 is arg.
func incidentQueriesWithFirstArg(recorder *testutil.ScopeQueryerRecorder, arg string) int {
	count := 0
	for _, args := range recorder.Args() {
		if len(args) > 0 {
			if first, ok := args[0].(string); ok && first == arg {
				count++
			}
		}
	}
	return count
}

// TestCoreRouterIncidentContextServesOneCatalogLinkRuntimeEvidence is the
// #11848 regression: with exactly one decodable operational link, the core
// wiring must reach the catalog, image, CI/CD and review reads and answer
// 200 with runtime evidence, not 500 for a missing catalog store.
func TestCoreRouterIncidentContextServesOneCatalogLinkRuntimeEvidence(t *testing.T) {
	t.Parallel()

	rec, recorder := coreIncidentRoute(t, testutil.IncidentRuntimeAnswers(1, testutil.IncidentRuntimeFailures{}), nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	response := decodeIncidentEnvelope(t, rec)
	deployable := testutil.AssertIncidentEdge(t, response.EvidencePath, model.IncidentSlotDeployable, model.IncidentTruthExact)
	if got := deployable.Value["repository_id"]; got != testutil.IncidentRuntimeRepositoryID {
		t.Fatalf("deployable repository_id = %q, want %q", got, testutil.IncidentRuntimeRepositoryID)
	}
	testutil.AssertIncidentEdge(t, response.EvidencePath, model.IncidentSlotImage, model.IncidentTruthExact)
	for _, edge := range response.EvidencePath {
		if edge.Slot == model.IncidentSlotBuildDeploy && edge.TruthLabel == model.IncidentTruthMissing {
			t.Fatalf("build_deploy edge missing; CI/CD run correlation was not read: %#v", edge)
		}
	}
	for name, got := range map[string]int{
		"catalog":      incidentQueriesWithFirstArg(recorder, testutil.IncidentCatalogCorrelationFactKind),
		"image":        incidentQueriesContaining(recorder, testutil.IncidentContainerImageQueryFragment),
		"cicd":         incidentQueriesWithFirstArg(recorder, testutil.IncidentCICDRunCorrelationFactKind),
		"pull request": incidentQueriesContaining(recorder, testutil.IncidentPullRequestQueryFragment),
	} {
		if got != 1 {
			t.Errorf("%s read count = %d, want 1", name, got)
		}
	}
}

// TestCoreRouterIncidentContextLinkCardinality pins the 0-link and 2-link
// branches through the same wiring: no catalog read and a 200 either way.
func TestCoreRouterIncidentContextLinkCardinality(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		links int
		label model.IncidentTruthLabel
	}{
		{name: "no links", links: 0, label: model.IncidentTruthMissing},
		{name: "two links", links: 2, label: model.IncidentTruthAmbiguous},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rec, recorder := coreIncidentRoute(t, testutil.IncidentRuntimeAnswers(tc.links, testutil.IncidentRuntimeFailures{}), nil, "")
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
			}
			response := decodeIncidentEnvelope(t, rec)
			testutil.AssertIncidentEdge(t, response.EvidencePath, model.IncidentSlotDeployable, tc.label)
			if got := incidentQueriesWithFirstArg(recorder, testutil.IncidentCatalogCorrelationFactKind); got != 0 {
				t.Fatalf("catalog read count = %d, want 0", got)
			}
		})
	}
}

// TestCoreRouterIncidentContextSubStoreFailureIsServerFailure proves a
// failing catalog, image or CI/CD read surfaces as a 500, not a silently
// thinned 200.
func TestCoreRouterIncidentContextSubStoreFailureIsServerFailure(t *testing.T) {
	t.Parallel()

	down := errors.New("sub-store down")
	for name, failures := range map[string]testutil.IncidentRuntimeFailures{
		"catalog": {Catalog: down},
		"images":  {Images: down},
		"cicd":    {CICD: down},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rec, _ := coreIncidentRoute(t, testutil.IncidentRuntimeAnswers(1, failures), nil, "")
			if rec.Code != http.StatusInternalServerError {
				t.Fatalf("status = %d, want 500; body = %s", rec.Code, rec.Body.String())
			}
		})
	}
}

// TestCoreRouterIncidentContextScopedGrantStillGates proves the sub-store
// wiring leaves the repository authorizer in front of every read: an
// in-grant scoped caller gets the runtime evidence, an out-of-grant caller
// gets 404 with no catalog read.
func TestCoreRouterIncidentContextScopedGrantStillGates(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name        string
		grant       string
		wantStatus  int
		wantCatalog int
	}{
		{name: "in grant", grant: testutil.IncidentRuntimeRepositoryID, wantStatus: http.StatusOK, wantCatalog: 1},
		{name: "out of grant", grant: "repo-other", wantStatus: http.StatusNotFound, wantCatalog: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			answers := append([]testutil.RoutedQueryAnswer{{
				QueryContains: "SELECT DISTINCT correlation.payload->>'repository_id'",
				Columns:       []string{"repository_id"},
				Rows:          [][]driver.Value{{testutil.IncidentRuntimeRepositoryID}},
			}}, testutil.IncidentRuntimeAnswers(1, testutil.IncidentRuntimeFailures{})...)
			ctx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
				Mode:                 auth.AuthModeScoped,
				TenantID:             "tenant-a",
				WorkspaceID:          "workspace-a",
				AllowedRepositoryIDs: []string{tc.grant},
			})
			rec, recorder := coreIncidentRoute(t, answers, ctx, "provider=pagerduty&scope_id=pagerduty:account:prod")
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d; body = %s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if got := incidentQueriesWithFirstArg(recorder, testutil.IncidentCatalogCorrelationFactKind); got != tc.wantCatalog {
				t.Fatalf("catalog read count = %d, want %d", got, tc.wantCatalog)
			}
		})
	}
}
