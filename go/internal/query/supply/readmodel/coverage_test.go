// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// coverageStore extends fakeStore with incomplete coverage verdicts.
type coverageStore struct {
	fakeStore
	coverage    []ScanningAlertCoverageRow
	coverageErr error
	lastFilter  ScanningAlertFilter
}

func (s *coverageStore) ListIncompleteScanningAlertCoverage(_ context.Context, filter ScanningAlertFilter) ([]ScanningAlertCoverageRow, error) {
	s.lastFilter = filter
	if s.coverageErr != nil {
		return nil, s.coverageErr
	}
	return s.coverage, nil
}

// TestListScanningAlertsSurfacesBoundedCoverageOmission proves #12785: when
// a scope's latest generation was page-capped, both scanning alert list
// handlers disclose a bounded-coverage omission in the truth envelope
// instead of presenting the in-window rows as the full alert set.
func TestListScanningAlertsSurfacesBoundedCoverageOmission(t *testing.T) {
	t.Parallel()
	obs := time.Date(2026, 12, 19, 2, 0, 0, 0, time.UTC)
	store := &coverageStore{
		fakeStore: fakeStore{
			codeRows:   []CodeScanningAlertRow{{ScopeID: "scope-1", Provider: "github", RepositoryID: "repository:r_1", AlertKey: "1", ObservedAt: obs}},
			secretRows: []SecretScanningAlertRow{{ScopeID: "scope-1", Provider: "github", RepositoryID: "repository:r_1", AlertKey: "2", ObservedAt: obs}},
		},
		coverage: []ScanningAlertCoverageRow{{
			ScopeID: "scope-1", Provider: "github", GenerationID: "gen-9",
			CoverageState: "incomplete", Truncated: true, IncompleteReasons: []string{"page_cap"}, ObservedAt: obs,
		}},
	}
	mux := newTestMux(&Handler{Store: store})

	for _, tc := range []struct {
		name string
		path string
		kind string
	}{
		{"code scanning list", "/api/v0/supply-chain/code-scanning/alerts?scope_id=scope-1", AlertKindCodeScanning},
		{"secret scanning list", "/api/v0/supply-chain/secret-scanning/alerts?scope_id=scope-1", AlertKindSecretScanning},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			req.Header.Set("Accept", "application/eshu.envelope+json")
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
			}
			if store.lastFilter.Match.AlertKind != tc.kind || store.lastFilter.Match.ScopeID != "scope-1" {
				t.Fatalf("coverage filter = %+v, want kind %q scope-1", store.lastFilter.Match, tc.kind)
			}
			if !strings.Contains(rec.Body.String(), `"section":"alerts"`) ||
				!strings.Contains(rec.Body.String(), `"detail":"bounded_coverage"`) {
				t.Fatalf("body missing bounded_coverage omission: %s", rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), "bounded collection coverage") {
				t.Fatalf("truth reason missing bounded coverage disclosure: %s", rec.Body.String())
			}
		})
	}
}

// TestListScanningAlertsNoCoverageStoreKeepsPlainEnvelope proves a Store
// without coverage support serves the unchanged envelope (back-compat), and
// a complete coverage verdict (not returned as incomplete) adds no omission.
func TestListScanningAlertsNoCoverageStoreKeepsPlainEnvelope(t *testing.T) {
	t.Parallel()
	mux := newTestMux(&Handler{Store: &fakeStore{}})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v0/supply-chain/code-scanning/alerts", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "bounded_coverage") {
		t.Fatalf("body carries an omission without incomplete coverage: %s", rec.Body.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if payload["count"].(float64) != 0 {
		t.Fatalf("count = %v, want 0", payload["count"])
	}
}

// TestBuildIncompleteCoverageQuery pins the coverage read shape: incomplete
// verdicts only, keyed by kind/scope/provider, bounded, and grant-scoped.
func TestBuildIncompleteCoverageQuery(t *testing.T) {
	t.Parallel()
	query, args := BuildListIncompleteScanningAlertCoverageQuery(ScanningAlertFilter{
		Match: ScanningAlertMatch{AlertKind: AlertKindCodeScanning, ScopeID: "scope-1", Provider: "github", RepositoryID: "repository:r_1"},
		Grant: Grant{AllowedScopeIDs: []string{"scope-1"}},
	})
	for _, want := range []string{
		"FROM security_scanning_alert_coverage_current",
		"(coverage_state = 'incomplete' OR truncated)",
		"alert_kind = $1",
		"LIMIT",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("query missing %q:\n%s", want, query)
		}
	}
	if len(args) == 0 || args[0] != AlertKindCodeScanning {
		t.Fatalf("args = %v, want the alert kind first", args)
	}
}

// TestPostureMapSurfacesCoverageIncomplete proves the service-story posture
// section discloses incomplete scanning coverage for both alert kinds.
func TestPostureMapSurfacesCoverageIncomplete(t *testing.T) {
	t.Parallel()
	section := PostureSection{
		Status:         postureStatusPresent,
		CodeScanning:   CodeScanningPostureSummary{Total: 3, CoverageIncomplete: true},
		SecretScanning: SecretScanningPostureSummary{MetadataOnly: true, Total: 1, CoverageIncomplete: true},
	}
	m := section.Map()
	code, _ := m["code_scanning_alerts"].(map[string]any)
	secret, _ := m["secret_scanning_alerts"].(map[string]any)
	if code["coverage_incomplete"] != true {
		t.Fatalf("code scanning posture = %+v, want coverage_incomplete true", code)
	}
	if secret["coverage_incomplete"] != true {
		t.Fatalf("secret scanning posture = %+v, want coverage_incomplete true", secret)
	}
	complete := PostureSection{Status: postureStatusEmpty}.Map()
	if _, present := complete["code_scanning_alerts"].(map[string]any)["coverage_incomplete"]; present {
		t.Fatal("complete coverage must not claim coverage_incomplete")
	}
}
