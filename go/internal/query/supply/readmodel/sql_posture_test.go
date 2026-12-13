// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

func TestBuildListSBOMComponentsQueryPredicatesAndCursor(t *testing.T) {
	t.Parallel()

	sqlText, args := BuildListSBOMComponentsQuery(SBOMComponentFilter{
		Match: SBOMComponentMatch{
			PURL:          "pkg:npm/lodash@4.17.21",
			Ecosystem:     "npm",
			PackageName:   "lodash",
			Version:       "4.17.21",
			SubjectDigest: "sha256:abc",
			License:       "MIT",
			RepositoryID:  "repository:r_1",
			WorkloadID:    "workload:w_1",
			ScopeID:       "scope-1",
		},
		Grant: Grant{AllowedRepositoryIDs: []string{"repository:r_1"}, AllowedScopeIDs: []string{"scope-1"}},
		After: &SBOMComponentKeyset{ScopeID: "scope-1", DocumentID: "doc-1", ComponentKey: "c-1"},
		Limit: 26,
	})
	for _, want := range []string{
		"FROM sbom_components_current",
		"AND purl <> ''",
		"AND ecosystem <> ''",
		"AND package_name <> ''",
		"AND version <> ''",
		"AND subject_digest <> ''",
		"licenses @> ARRAY[$",
		"repository_ids @> ARRAY[$",
		"workload_ids @> ARRAY[$",
		"repository_ids && $",
		"(scope_id, document_id, component_key) > ($",
		"ORDER BY scope_id ASC, document_id ASC, component_key ASC",
		"LIMIT $",
	} {
		if !strings.Contains(sqlText, want) {
			t.Fatalf("SBOM SQL missing %q:\n%s", want, sqlText)
		}
	}
	if len(args) < 12 {
		t.Fatalf("args len = %d, want >= 12", len(args))
	}
}

func TestBuildListScanningAlertsQueryOrderingAndMetadataOnlyColumns(t *testing.T) {
	t.Parallel()

	updated := time.Date(2026, 12, 13, 3, 0, 0, 0, time.UTC)
	sqlText, args := BuildListScanningAlertsQuery(ScanningAlertFilter{
		Match: ScanningAlertMatch{
			AlertKind:    AlertKindSecretScanning,
			RepositoryID: "repository:r_1",
			State:        "open",
			SecretType:   "aws_access_key_id",
			Validity:     "active",
			Resolution:   "revoked",
			Provider:     "github",
			ScopeID:      "scope-1",
		},
		Grant: Grant{AllowedRepositoryIDs: []string{"repository:r_1"}},
		After: &ScanningAlertKeyset{
			ProviderUpdatedAt: &updated,
			AlertKey:          "99",
			ScopeID:           "scope-1",
			Provider:          "github",
			RepositoryID:      "repository:r_1",
		},
		Limit: 51,
	})
	for _, want := range []string{
		"FROM security_scanning_alerts_current",
		"alert_kind = $1",
		"AND secret_type <> ''",
		"validity = $",
		"resolution = $",
		"ORDER BY provider_updated_at DESC, alert_key ASC, scope_id ASC, provider ASC, repository_id ASC",
		"LIMIT $",
	} {
		if !strings.Contains(sqlText, want) {
			t.Fatalf("scanning alert SQL missing %q:\n%s", want, sqlText)
		}
	}
	if strings.Contains(sqlText, "NULLS LAST") {
		t.Fatalf("scanning alert SQL must NOT use NULLS LAST (breaks DESC index match):\n%s", sqlText)
	}
	for _, forbidden := range []string{"raw_secret", "snippet", "sarif_message", "dismissed_comment", "resolution_comment"} {
		if strings.Contains(sqlText, forbidden) {
			t.Fatalf("scanning alert SQL must never select %q:\n%s", forbidden, sqlText)
		}
	}
	if len(args) < 10 {
		t.Fatalf("args len = %d, want >= 10", len(args))
	}

	// Null provider_updated_at cursor branch.
	nullSQL, _ := BuildListScanningAlertsQuery(ScanningAlertFilter{
		Match: ScanningAlertMatch{AlertKind: AlertKindCodeScanning, Severity: "critical", RuleID: "go/sqli"},
		Grant: Grant{AllScopes: true},
		After: &ScanningAlertKeyset{ProviderUpdatedAt: nil, AlertKey: "k-1", ScopeID: "s-1", Provider: "github", RepositoryID: "r-1"},
		Limit: 10,
	})
	if !strings.Contains(nullSQL, "provider_updated_at IS NULL AND (alert_key, scope_id, provider, repository_id) >") {
		t.Fatalf("null provider_updated_at cursor missing expected branch:\n%s", nullSQL)
	}
}

func TestGrantFromAccessAndCursorRoundTrip(t *testing.T) {
	t.Parallel()

	unscoped := GrantFromAccess(querycontract.RepositoryAccessFilter{AllScopes: true})
	if !unscoped.AllScopes || unscoped.Empty() {
		t.Fatalf("unscoped grant = %+v", unscoped)
	}
	empty := GrantFromAccess(querycontract.RepositoryAccessFilter{AllScopes: false})
	if !empty.Empty() {
		t.Fatalf("empty grant should report Empty()=true: %+v", empty)
	}
	scoped := GrantFromAccess(querycontract.RepositoryAccessFilter{AllowedRepositoryIDs: []string{"repository:r_1"}})
	if scoped.Empty() || scoped.AllScopes {
		t.Fatalf("scoped grant = %+v", scoped)
	}

	match := SBOMComponentMatch{Ecosystem: "npm"}
	cur, err := encodeSBOMCursor(match, SBOMComponentKeyset{ScopeID: "s1", DocumentID: "d1", ComponentKey: "k1"})
	if err != nil {
		t.Fatalf("encodeSBOMCursor: %v", err)
	}
	got, err := decodeSBOMCursor(cur, match)
	if err != nil || got.ComponentKey != "k1" {
		t.Fatalf("decodeSBOMCursor = (%+v, %v)", got, err)
	}
	if _, err := decodeSBOMCursor(cur, SBOMComponentMatch{Ecosystem: "pypi"}); err == nil {
		t.Fatal("expected error for mismatched SBOM cursor filter")
	}
	if _, err := decodeSBOMCursor(strings.Repeat("a", cursorMaxLength+1), match); err == nil {
		t.Fatal("expected error for oversized SBOM cursor")
	}

	tNow := time.Date(2026, 12, 13, 4, 0, 0, 0, time.UTC)
	alertMatch := ScanningAlertMatch{AlertKind: AlertKindCodeScanning, Severity: "high"}
	aCur, err := encodeAlertCursor(alertMatch, ScanningAlertKeyset{
		ProviderUpdatedAt: &tNow, AlertKey: "a1", ScopeID: "s1", Provider: "github", RepositoryID: "r1",
	})
	if err != nil {
		t.Fatalf("encodeAlertCursor: %v", err)
	}
	aGot, err := decodeAlertCursor(aCur, alertMatch)
	if err != nil || aGot.AlertKey != "a1" || aGot.ProviderUpdatedAt == nil || !aGot.ProviderUpdatedAt.Equal(tNow) {
		t.Fatalf("decodeAlertCursor = (%+v, %v)", aGot, err)
	}
	if _, err := decodeAlertCursor(aCur, ScanningAlertMatch{AlertKind: AlertKindSecretScanning}); err == nil {
		t.Fatal("expected error for mismatched alert cursor filter")
	}
}

func TestPostureEnricherShortCircuitsAndMetadataOnlyJSON(t *testing.T) {
	t.Parallel()

	// Nil reader -> empty status, metadata_only still true.
	nilEnricher := NewPostureEnricher(nil)
	if nilEnricher.Enabled() {
		t.Fatal("nil reader enricher must report Enabled()=false")
	}
	got, err := nilEnricher.ForService(context.Background(), "repository:r_1", "", Grant{AllScopes: true})
	if err != nil || got.HasData() || !got.SecretScanning.MetadataOnly {
		t.Fatalf("nil reader ForService = (%+v, %v)", got, err)
	}

	// Empty grant or empty anchor -> empty status, nil error.
	got, err = nilEnricher.ForService(context.Background(), "", "", Grant{})
	if err != nil || got.HasData() {
		t.Fatalf("empty anchor ForService = (%+v, %v)", got, err)
	}

	// Verify PostureSection.Map() JSON never contains raw secret fields.
	posture := PostureSection{
		Status: "attached",
		Dependabot: DependabotPostureSummary{
			Total: 3, Open: 2, BySeverity: map[string]int{"high": 2, "low": 1},
		},
		CodeScanning: CodeScanningPostureSummary{
			Total: 2, Open: 1, BySeverity: map[string]int{"high": 1}, TopRules: []string{"go/sqli"},
		},
		SecretScanning: SecretScanningPostureSummary{
			MetadataOnly: true, Total: 1, Open: 1,
			ByValidity: map[string]int{"active": 1}, BySecretType: map[string]int{"aws_access_key_id": 1},
		},
		CVEImpact: CVEImpactPostureSummary{
			TotalFindings: 4, AffectedFindings: 3, KEVFindings: 1, ReachableFindings: 2,
			BySeverity: map[string]int{"critical": 1, "high": 3},
		},
		PackageSummary: PackagePostureSummary{
			TotalComponents: 12, ByEcosystem: map[string]int{"golang": 12},
		},
	}
	if !posture.HasData() {
		t.Fatal("populated PostureSection must report HasData()=true")
	}
	raw, err := json.Marshal(posture.Map())
	if err != nil {
		t.Fatalf("marshal posture: %v", err)
	}
	text := string(raw)
	if !strings.Contains(text, `"metadata_only":true`) || !strings.Contains(text, `"kev_findings":1`) || !strings.Contains(text, `"reachable_findings":2`) {
		t.Fatalf("posture JSON missing expected posture fields: %s", text)
	}
	for _, forbidden := range []string{"raw_secret", "snippet", "sarif_message", "dismissed_comment"} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("posture JSON leaked forbidden key %q: %s", forbidden, text)
		}
	}

	// Helper sanity checks.
	if nullIntPtr(sql.NullInt64{Valid: false}) != nil {
		t.Fatal("invalid NullInt64 must return nil")
	}
	if ptr := nullIntPtr(sql.NullInt64{Int64: 7, Valid: true}); ptr == nil || *ptr != 7 {
		t.Fatalf("valid NullInt64 = %v, want 7", ptr)
	}
	if nullTimePtr(sql.NullTime{Valid: false}) != nil {
		t.Fatal("invalid NullTime must return nil")
	}
}
