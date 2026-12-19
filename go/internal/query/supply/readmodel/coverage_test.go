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

// TestBuildIncompleteCoverageQuery pins the coverage read SQL and bound
// arguments across every grant shape and repository filter combination,
// ensuring repository filters never overwrite grant enforcement and unrelated
// allowed scopes never bypass a repository filter (#12785).
func TestBuildIncompleteCoverageQuery(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		filter   ScanningAlertFilter
		wantSQL  []string
		forbid   []string
		wantArgs int
	}{
		{
			name: "all scopes unscoped",
			filter: ScanningAlertFilter{
				Match: ScanningAlertMatch{AlertKind: AlertKindCodeScanning},
				Grant: Grant{AllScopes: true},
			},
			wantSQL:  []string{"alert_kind = $1", "(coverage_state = 'incomplete' OR truncated)", "LIMIT $2"},
			forbid:   []string{"EXISTS", "FALSE", "scope_id = ANY"},
			wantArgs: 2,
		},
		{
			name: "empty grant fails closed without repo filter",
			filter: ScanningAlertFilter{
				Match: ScanningAlertMatch{AlertKind: AlertKindCodeScanning},
				Grant: Grant{},
			},
			wantSQL:  []string{"AND FALSE", "LIMIT $2"},
			forbid:   []string{"EXISTS"},
			wantArgs: 2,
		},
		{
			name: "empty grant fails closed even with explicit repo filter",
			filter: ScanningAlertFilter{
				Match: ScanningAlertMatch{AlertKind: AlertKindCodeScanning, RepositoryID: "repository:r_1"},
				Grant: Grant{},
			},
			wantSQL:  []string{"AND FALSE", "LIMIT $2"},
			forbid:   []string{"EXISTS"},
			wantArgs: 2,
		},
		{
			name: "allowed scopes only with explicit repo filter conjoins both inside EXISTS",
			filter: ScanningAlertFilter{
				Match: ScanningAlertMatch{AlertKind: AlertKindCodeScanning, ScopeID: "scope-1", Provider: "github", RepositoryID: "repository:r_1"},
				Grant: Grant{AllowedScopeIDs: []string{"scope-1"}},
			},
			wantSQL: []string{
				"alert_kind = $1",
				"scope_id = $2",
				"provider = $3",
				"a.provider = security_scanning_alert_coverage_current.provider",
				"a.repository_id = $4 AND a.scope_id = ANY($5)",
				"LIMIT $6",
			},
			forbid:   []string{" OR EXISTS", " OR scope_id", " OR a.scope_id", " OR a.repository_id"},
			wantArgs: 6,
		},
		{
			name: "allowed repos only with explicit repo filter never overwrites grant",
			filter: ScanningAlertFilter{
				Match: ScanningAlertMatch{AlertKind: AlertKindCodeScanning, RepositoryID: "repository:r_other"},
				Grant: Grant{AllowedRepositoryIDs: []string{"repository:r_mine"}},
			},
			wantSQL: []string{
				"a.provider = security_scanning_alert_coverage_current.provider",
				"a.repository_id = $2 AND a.repository_id = ANY($3)",
				"LIMIT $4",
			},
			forbid:   []string{" OR EXISTS", " OR scope_id", " OR a.scope_id", " OR a.repository_id"},
			wantArgs: 4,
		},
		{
			name: "both scope and repo grants with explicit repo filter conjoins repo with OR grant",
			filter: ScanningAlertFilter{
				Match: ScanningAlertMatch{AlertKind: AlertKindSecretScanning, RepositoryID: "repository:r_1"},
				Grant: Grant{AllowedScopeIDs: []string{"scope-1"}, AllowedRepositoryIDs: []string{"repository:r_1"}},
			},
			wantSQL: []string{
				"a.repository_id = $2 AND (a.scope_id = ANY($3) OR a.repository_id = ANY($4))",
				"LIMIT $5",
			},
			wantArgs: 5,
		},
		{
			name: "both scope and repo grants without repo filter",
			filter: ScanningAlertFilter{
				Match: ScanningAlertMatch{AlertKind: AlertKindCodeScanning},
				Grant: Grant{AllowedScopeIDs: []string{"scope-1"}, AllowedRepositoryIDs: []string{"repository:r_1"}},
			},
			wantSQL: []string{
				"(scope_id = ANY($2) OR EXISTS (SELECT 1 FROM security_scanning_alerts_current AS a WHERE a.scope_id = security_scanning_alert_coverage_current.scope_id AND a.alert_kind = security_scanning_alert_coverage_current.alert_kind AND a.provider = security_scanning_alert_coverage_current.provider AND a.repository_id = ANY($3)))",
				"LIMIT $4",
			},
			wantArgs: 4,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			query, args := BuildListIncompleteScanningAlertCoverageQuery(tc.filter)
			for _, want := range tc.wantSQL {
				if !strings.Contains(query, want) {
					t.Fatalf("query missing %q:\n%s", want, query)
				}
			}
			for _, bad := range tc.forbid {
				if strings.Contains(query, bad) {
					t.Fatalf("query unexpectedly contains %q:\n%s", bad, query)
				}
			}
			if len(args) != tc.wantArgs {
				t.Fatalf("len(args) = %d (%v), want %d", len(args), args, tc.wantArgs)
			}
		})
	}
}

// TestBuildPostureCoverageQuery pins service-story coverage SQL across every
// grant shape so repoID is always enforced and unrelated allowed scopes never
// leak coverage_incomplete into another repository's posture (#12785).
func TestBuildPostureCoverageQuery(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		grant    Grant
		wantSQL  []string
		forbid   []string
		wantArgs int
	}{
		{
			name:     "empty grant fails closed",
			grant:    Grant{},
			wantSQL:  []string{"AND FALSE", "LIMIT $1"},
			forbid:   []string{"EXISTS"},
			wantArgs: 1,
		},
		{
			name:     "all scopes still pins target repoID and provider",
			grant:    Grant{AllScopes: true},
			wantSQL:  []string{"a.provider = security_scanning_alert_coverage_current.provider", "a.repository_id = $1)", "LIMIT $2"},
			forbid:   []string{" OR EXISTS", " OR scope_id", " OR a.scope_id", " OR a.repository_id"},
			wantArgs: 2,
		},
		{
			name:     "allowed scopes only still requires target repoID",
			grant:    Grant{AllowedScopeIDs: []string{"scope-a"}},
			wantSQL:  []string{"a.provider = security_scanning_alert_coverage_current.provider", "a.repository_id = $1 AND a.scope_id = ANY($2)", "LIMIT $3"},
			forbid:   []string{" OR EXISTS", " OR scope_id", " OR a.scope_id", " OR a.repository_id"},
			wantArgs: 3,
		},
		{
			name:     "allowed repos only checks repoID against allowed repos inside EXISTS",
			grant:    Grant{AllowedRepositoryIDs: []string{"repository:r_other"}},
			wantSQL:  []string{"a.repository_id = $1 AND a.repository_id = ANY($2)", "LIMIT $3"},
			forbid:   []string{" OR EXISTS", " OR scope_id", " OR a.scope_id", " OR a.repository_id"},
			wantArgs: 3,
		},
		{
			name:     "both scope and repo grants conjoins repoID with OR grant",
			grant:    Grant{AllowedScopeIDs: []string{"scope-a"}, AllowedRepositoryIDs: []string{"repository:r_a"}},
			wantSQL:  []string{"a.repository_id = $1 AND (a.scope_id = ANY($2) OR a.repository_id = ANY($3))", "LIMIT $4"},
			wantArgs: 4,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			query, args := buildPostureCoverageQuery("repository:r_target", tc.grant)
			for _, want := range tc.wantSQL {
				if !strings.Contains(query, want) {
					t.Fatalf("query missing %q:\n%s", want, query)
				}
			}
			for _, bad := range tc.forbid {
				if strings.Contains(query, bad) {
					t.Fatalf("query unexpectedly contains %q:\n%s", bad, query)
				}
			}
			if len(args) != tc.wantArgs {
				t.Fatalf("len(args) = %d (%v), want %d", len(args), args, tc.wantArgs)
			}
		})
	}
}

// TestPostureHasAnySignalMatchesCoverageIncomplete pins that Status agrees
// with HasData when CoverageIncomplete is true even with zero alert counts.
func TestPostureHasAnySignalMatchesCoverageIncomplete(t *testing.T) {
	t.Parallel()
	sec := PostureSection{CodeScanning: CodeScanningPostureSummary{CoverageIncomplete: true}}
	if !sec.HasData() || !sec.hasAnySignal() {
		t.Fatalf("zero-alert incomplete posture must satisfy both HasData() and hasAnySignal(): %+v", sec)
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
