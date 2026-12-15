// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query"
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

// requireIncidentEdgePresent fails unless slot is on the evidence path with
// a non-missing truth label.
func requireIncidentEdgePresent(t *testing.T, response model.IncidentContextResponse, slot model.IncidentEvidenceSlot) {
	t.Helper()
	for _, edge := range response.EvidencePath {
		if edge.Slot == slot {
			if edge.TruthLabel == model.IncidentTruthMissing {
				t.Fatalf("edge %s is missing: %#v", slot, edge)
			}
			return
		}
	}
	t.Fatalf("no edge for slot %s in %#v", slot, response.EvidencePath)
}

// requireIncidentEdgeMissing fails unless slot is reported missing.
func requireIncidentEdgeMissing(t *testing.T, response model.IncidentContextResponse, slot model.IncidentEvidenceSlot) {
	t.Helper()
	testutil.AssertIncidentEdge(t, response.EvidencePath, slot, model.IncidentTruthMissing)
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

	rec, recorder := coreIncidentRoute(t, testutil.IncidentRuntimeAnswers(1, testutil.IncidentRuntimeOptions{}), nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	response := decodeIncidentEnvelope(t, rec)
	deployable := testutil.AssertIncidentEdge(t, response.EvidencePath, model.IncidentSlotDeployable, model.IncidentTruthExact)
	if got := deployable.Value["repository_id"]; got != testutil.IncidentRuntimeRepositoryID {
		t.Fatalf("deployable repository_id = %q, want %q", got, testutil.IncidentRuntimeRepositoryID)
	}
	testutil.AssertIncidentEdge(t, response.EvidencePath, model.IncidentSlotImage, model.IncidentTruthExact)
	requireIncidentEdgePresent(t, response, model.IncidentSlotBuildDeploy)
	requireIncidentEdgePresent(t, response, model.IncidentSlotRuntimeArtifact)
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
			rec, recorder := coreIncidentRoute(t, testutil.IncidentRuntimeAnswers(tc.links, testutil.IncidentRuntimeOptions{}), nil, "")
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
	for name, failures := range map[string]testutil.IncidentRuntimeOptions{
		"catalog": {CatalogErr: down},
		"images":  {ImagesErr: down},
		"cicd":    {CICDErr: down},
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

// TestCoreRouterWiresIncidentSecurityFindingsEnricher proves BuildCoreRouter
// wires the #12857 TRIGGERED_BY_FINDING enricher onto router.Incident.
func TestCoreRouterWiresIncidentSecurityFindingsEnricher(t *testing.T) {
	t.Parallel()
	database, _ := testutil.OpenRoutedQueryTestDB(t, nil)
	router, err := query.BuildCoreRouter(query.CoreServeDeps{
		DB:      database,
		Profile: query.ProfileProduction,
	})
	if err != nil {
		t.Fatalf("BuildCoreRouter() error = %v", err)
	}
	if router.Incident == nil || router.Incident.SecurityFindings == nil {
		t.Fatalf("router.Incident.SecurityFindings = %#v, want wired enricher", router.Incident)
	}
}
