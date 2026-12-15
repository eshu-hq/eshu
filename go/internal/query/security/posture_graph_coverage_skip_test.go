// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// graphCoverageSections maps the k8s/iac legs to the omission section each
// one explains.
var graphCoverageSections = map[string]string{
	postureLegK8sCoverage: coverageSectionK8s,
	postureLegIaCCoverage: coverageSectionIaC,
}

func omissionDetail(omissions []querycontract.TruthOmission, section string) (string, bool) {
	for _, om := range omissions {
		if om.Section == section {
			return om.Detail, true
		}
	}
	return "", false
}

// TestSecurityPostureGraphCoverageLegsNotConfiguredWithoutGraph pins #12852:
// an unscoped caller with no graph backend records not_configured for
// k8s_coverage and iac_coverage, the same as cloud_findings and toxic_hosts,
// so the leg-outcome counter accounts for every leg the caller was eligible
// for, and each null ratio carries an omission.
func TestSecurityPostureGraphCoverageLegsNotConfiguredWithoutGraph(t *testing.T) {
	harness := newPostureTelemetryHarness(t)
	h := &Handler{
		CollectorReadiness: &stubCollectorReadinessSummaryStore{},
		Profile:            querycontract.ProfileLocalAuthoritative,
	}
	_, omissions := servePostureCoverage(t, h)

	counts := harness.legOutcomeCounts(t)
	for leg, section := range graphCoverageSections {
		if got := counts[leg+"/"+postureLegOutcomeNotConfigured]; got != 1 {
			t.Errorf("counter %s/not_configured = %d, want 1 (all=%v)", leg, got, counts)
		}
		detail, ok := omissionDetail(omissions, section)
		if !ok || detail != "graph backend is not configured" {
			t.Errorf("%s omission = %q (present=%v), want %q; all=%+v", section, detail, ok, "graph backend is not configured", omissions)
		}
	}
}

// TestSecurityPostureGraphCoverageLegsScopedWithoutGraphAreNotObserved pins
// the scoped side: k8s/iac coverage is global, so a scoped caller never runs
// those legs and never increments their counter, with or without a graph
// backend. The null ratios still carry a NOT_OBSERVED omission.
func TestSecurityPostureGraphCoverageLegsScopedWithoutGraphAreNotObserved(t *testing.T) {
	harness := newPostureTelemetryHarness(t)
	h := &Handler{
		CollectorReadiness: &stubCollectorReadinessSummaryStore{},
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
	var env struct {
		Truth *querycontract.TruthEnvelope `json:"truth"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if env.Truth == nil {
		t.Fatal("missing truth envelope")
	}

	counts := harness.legOutcomeCounts(t)
	for leg, section := range graphCoverageSections {
		for key, n := range counts {
			if strings.HasPrefix(key, leg+"/") && n != 0 {
				t.Errorf("scoped caller must not count %s; got %s=%d", leg, key, n)
			}
		}
		detail, ok := omissionDetail(env.Truth.Omissions, section)
		if !ok || !strings.HasPrefix(detail, "NOT_OBSERVED:") {
			t.Errorf("%s omission = %q (present=%v), want NOT_OBSERVED; all=%+v", section, detail, ok, env.Truth.Omissions)
		}
	}
}

// TestSecurityPostureGraphCoverageLegsFilteredWithoutGraphAreNotObserved pins
// the eligibility-first order: an unscoped caller filtered by account is not
// eligible for the global k8s/iac legs, so it gets NOT_OBSERVED and no outcome
// counter even when the graph backend is also missing.
func TestSecurityPostureGraphCoverageLegsFilteredWithoutGraphAreNotObserved(t *testing.T) {
	harness := newPostureTelemetryHarness(t)
	h := &Handler{
		CollectorReadiness: &stubCollectorReadinessSummaryStore{},
		Profile:            querycontract.ProfileLocalAuthoritative,
	}
	mux := http.NewServeMux()
	h.Mount(mux)
	req := httptest.NewRequest(http.MethodGet, "/api/v0/security/posture?account_id=123456789012", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var env struct {
		Truth *querycontract.TruthEnvelope `json:"truth"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if env.Truth == nil {
		t.Fatal("missing truth envelope")
	}

	counts := harness.legOutcomeCounts(t)
	for leg, section := range graphCoverageSections {
		for key, n := range counts {
			if strings.HasPrefix(key, leg+"/") && n != 0 {
				t.Errorf("filtered caller must not count %s; got %s=%d", leg, key, n)
			}
		}
		detail, ok := omissionDetail(env.Truth.Omissions, section)
		if !ok || !strings.HasPrefix(detail, "NOT_OBSERVED:") {
			t.Errorf("%s omission = %q (present=%v), want NOT_OBSERVED; all=%+v", section, detail, ok, env.Truth.Omissions)
		}
	}
}
