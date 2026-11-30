// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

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
	return serveLocalIncidentContextAs(t, answers, context.Background(), "")
}

// serveLocalIncidentContextAs serves one incident-context request as the
// caller in ctx, with rawQuery appended to the request query.
func serveLocalIncidentContextAs(
	t *testing.T,
	answers []testutil.RoutedQueryAnswer,
	ctx context.Context,
	rawQuery string,
) (*httptest.ResponseRecorder, *testutil.ScopeQueryerRecorder) {
	t.Helper()
	database, recorder := testutil.OpenRoutedQueryTestDB(t, answers)
	handler := newIncidentHandler(pgstatus.NewSQLReadStore(database), query.ProfileProduction)
	mux := http.NewServeMux()
	handler.Mount(mux)
	target := "/api/v0/incidents/" + testutil.IncidentRuntimeProviderIncidentID + "/context?limit=10"
	if rawQuery != "" {
		target += "&" + rawQuery
	}
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, target, nil)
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

	rec, recorder := serveLocalIncidentContext(t, testutil.IncidentRuntimeAnswers(1, testutil.IncidentRuntimeOptions{}))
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
	for name, failures := range map[string]testutil.IncidentRuntimeOptions{
		"catalog": {CatalogErr: down},
		"images":  {ImagesErr: down},
		"cicd":    {CICDErr: down},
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

// TestLocalIncidentHandlerScopedRuntimeDoesNotLeakOtherRepository is the
// #11848 review F1 regression through the local wiring: a caller granted only
// the owning repository does not see the catalog-linked repository's chain.
func TestLocalIncidentHandlerScopedRuntimeDoesNotLeakOtherRepository(t *testing.T) {
	t.Parallel()

	answers := append([]testutil.RoutedQueryAnswer{{
		QueryContains: "SELECT DISTINCT correlation.payload->>'repository_id'",
		Columns:       []string{"repository_id"},
		Rows:          [][]driver.Value{{"repo-a"}},
	}}, testutil.IncidentRuntimeAnswers(1, testutil.IncidentRuntimeOptions{})...)
	ctx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
		Mode:                 auth.AuthModeScoped,
		TenantID:             "tenant-a",
		WorkspaceID:          "workspace-a",
		AllowedRepositoryIDs: []string{"repo-a"},
	})
	rec, _ := serveLocalIncidentContextAs(t, answers, ctx, "provider=pagerduty&scope_id=pagerduty:account:prod")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	for _, leaked := range []string{
		testutil.IncidentRuntimeRepositoryID, testutil.IncidentRuntimeDigest, testutil.IncidentRuntimeCommitSHA,
	} {
		if strings.Contains(rec.Body.String(), leaked) {
			t.Fatalf("body leaks %q: %s", leaked, rec.Body.String())
		}
	}
}
