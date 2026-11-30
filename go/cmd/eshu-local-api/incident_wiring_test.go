// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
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
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

// serveLocalIncidentContext builds the incident handler through the
// production constructor the local API router calls (newIncidentHandler
// over one read store) and serves one unscoped incident-context request.
func serveLocalIncidentContext(
	t *testing.T,
	answers []testutil.RoutedQueryAnswer,
) (*httptest.ResponseRecorder, *testutil.ScopeQueryerRecorder) {
	t.Helper()
	database, recorder := testutil.OpenRoutedQueryTestDB(t, answers)
	handler := newIncidentHandler(pgstatus.NewSQLReadStore(database), query.ProfileProduction)
	mux := http.NewServeMux()
	handler.Mount(mux)
	req := httptest.NewRequest(
		http.MethodGet,
		"/api/v0/incidents/"+testutil.IncidentRuntimeProviderIncidentID+"/context?limit=10",
		nil,
	)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec, recorder
}

// TestLocalIncidentHandlerServesOneCatalogLinkRuntimeEvidence is the #11848
// regression for the local API wiring: one operational link must reach the
// catalog, image and CI/CD sub-stores and answer 200 with runtime evidence.
func TestLocalIncidentHandlerServesOneCatalogLinkRuntimeEvidence(t *testing.T) {
	t.Parallel()

	rec, recorder := serveLocalIncidentContext(t, testutil.IncidentRuntimeAnswers(1, testutil.IncidentRuntimeFailures{}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	var envelope struct {
		Data model.IncidentContextResponse `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode envelope: %v; body = %s", err, rec.Body.String())
	}
	testutil.AssertIncidentEdge(t, envelope.Data.EvidencePath, model.IncidentSlotDeployable, model.IncidentTruthExact)
	testutil.AssertIncidentEdge(t, envelope.Data.EvidencePath, model.IncidentSlotImage, model.IncidentTruthExact)

	var catalog, cicd, images int
	for i, args := range recorder.Args() {
		if len(args) > 0 {
			switch args[0] {
			case testutil.IncidentCatalogCorrelationFactKind:
				catalog++
			case testutil.IncidentCICDRunCorrelationFactKind:
				cicd++
			}
		}
		if strings.Contains(recorder.Queries()[i], testutil.IncidentContainerImageQueryFragment) {
			images++
		}
	}
	if catalog != 1 || images != 1 || cicd != 1 {
		t.Fatalf("sub-store reads catalog=%d images=%d cicd=%d, want 1 each", catalog, images, cicd)
	}
}

// TestLocalIncidentHandlerSubStoreFailureIsServerFailure proves a failing
// sub-store read is a 500 through the local wiring, not a thinned 200.
func TestLocalIncidentHandlerSubStoreFailureIsServerFailure(t *testing.T) {
	t.Parallel()

	down := errors.New("sub-store down")
	for name, failures := range map[string]testutil.IncidentRuntimeFailures{
		"catalog": {Catalog: down},
		"images":  {Images: down},
		"cicd":    {CICD: down},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rec, _ := serveLocalIncidentContext(t, testutil.IncidentRuntimeAnswers(1, failures))
			if rec.Code != http.StatusInternalServerError {
				t.Fatalf("status = %d, want 500; body = %s", rec.Code, rec.Body.String())
			}
		})
	}
}
