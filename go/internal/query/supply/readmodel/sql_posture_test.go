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

func TestPostureSQLBuildersCanonicalShapesAndORGrants(t *testing.T) {
	t.Parallel()

	scoped := Grant{
		AllowedRepositoryIDs: []string{"repository:r_1"},
		AllowedScopeIDs:      []string{"scope:other"},
	}

	// P0-3 + P2-1 + P2-2: Dependabot posture uses top-level keys, active-gen join,
	// ROW_NUMBER dedup, OR grant semantics, exact COUNT(*), and deterministic ORDER BY.
	depSQL, _ := buildDependabotPostureQuery("repository:r_1", scoped)
	if strings.Contains(depSQL, "->'provider_alert'") {
		t.Fatalf("dependabot posture SQL must read top-level payload keys, not nested provider_alert:\n%s", depSQL)
	}
	for _, want := range []string{
		"fact.payload->>'repository_id' = $1",
		"COALESCE(payload->>'severity', '')",
		"COALESCE(payload->>'provider_state', '') = 'open'",
		"JOIN ingestion_scopes AS scope",
		"JOIN scope_generations AS generation",
		"generation.status = 'active'",
		"ROW_NUMBER() OVER",
		" OR ",
		"COUNT(*) AS total_count",
		"ORDER BY severity ASC",
	} {
		if !strings.Contains(depSQL, want) {
			t.Fatalf("dependabot posture SQL missing %q:\n%s", want, depSQL)
		}
	}
	if strings.Contains(depSQL, "LIMIT 200") {
		t.Fatalf("dependabot posture SQL must not silently cap counts at 200:\n%s", depSQL)
	}

	// P0-2 + P2-1 + P2-2: CVE impact posture uses severity_bucket, active-gen join,
	// DISTINCT ON canonical_key dedup, operator override, OR grant semantics, exact COUNT(*).
	cveSQL, _ := buildCVEImpactPostureQuery("repository:r_1", scoped)
	for _, want := range []string{
		"fact.severity_bucket",
		"JOIN ingestion_scopes AS scope",
		"JOIN scope_generations AS generation",
		"generation.status = 'active'",
		"DISTINCT ON (canonical_key)",
		"operator:vulnerability_suppressions",
		"pg_input_is_valid",
		"fact.owner_scope_id",
		" OR ",
		"COUNT(*) AS total_findings",
		"ORDER BY severity_bucket ASC",
	} {
		if !strings.Contains(cveSQL, want) {
			t.Fatalf("CVE impact posture SQL missing %q:\n%s", want, cveSQL)
		}
	}
	if strings.Contains(cveSQL, "LIMIT 500") || strings.Contains(cveSQL, "SELECT impact_status, severity,") {
		t.Fatalf("CVE impact posture SQL has legacy broken column or silent cap:\n%s", cveSQL)
	}

	// Fail-closed empty grant on Dependabot and CVE impact queries.
	emptyDepSQL, _ := buildDependabotPostureQuery("repository:r_1", Grant{})
	if !strings.Contains(emptyDepSQL, "FALSE") {
		t.Fatalf("empty grant Dependabot SQL must fail closed with FALSE:\n%s", emptyDepSQL)
	}
	emptyCVESQL, _ := buildCVEImpactPostureQuery("repository:r_1", Grant{})
	if !strings.Contains(emptyCVESQL, "FALSE") {
		t.Fatalf("empty grant CVE SQL must fail closed with FALSE:\n%s", emptyCVESQL)
	}

	// P2-1: Code/Secret/Package posture queries use exact COUNT(*) and deterministic ORDER BY.
	codeCountSQL, _ := buildCodeScanningPostureCountQuery("repository:r_1", scoped)
	if !strings.Contains(codeCountSQL, "COUNT(*) AS total_count") || !strings.Contains(codeCountSQL, "ORDER BY severity ASC") {
		t.Fatalf("code scanning posture count SQL malformed:\n%s", codeCountSQL)
	}
	secretSQL, _ := buildSecretScanningPostureQuery("repository:r_1", scoped)
	if !strings.Contains(secretSQL, "COUNT(*) AS total_count") || !strings.Contains(secretSQL, "ORDER BY validity ASC, secret_type ASC") {
		t.Fatalf("secret scanning posture SQL malformed:\n%s", secretSQL)
	}
	for _, forbidden := range []string{"raw_secret", "snippet", "sarif_message", "dismissed_comment"} {
		if strings.Contains(secretSQL, forbidden) {
			t.Fatalf("secret scanning posture SQL leaked forbidden column %q:\n%s", forbidden, secretSQL)
		}
	}
	pkgCountSQL, _ := buildPackagePostureCountQuery("repository:r_1", "workload:w_1", scoped)
	if !strings.Contains(pkgCountSQL, "COUNT(*) AS cnt") || !strings.Contains(pkgCountSQL, "ORDER BY ecosystem ASC") {
		t.Fatalf("package posture count SQL malformed:\n%s", pkgCountSQL)
	}
}

func TestFilterSBOMTenantIDsStripsCrossTenantReposAndWorkloads(t *testing.T) {
	t.Parallel()

	repos := []string{"repository:r_a", "repository:r_b"}
	workloads := []string{"workload:w_a", "workload:w_b"}

	// Shared row read by tenant A -> tenant B's repo and unverified workloads stripped.
	gotRepos, gotWorkloads := filterSBOMTenantIDs(repos, workloads, Grant{
		AllowedRepositoryIDs: []string{"repository:r_a"},
	})
	if len(gotRepos) != 1 || gotRepos[0] != "repository:r_a" {
		t.Fatalf("shared row repos = %v, want [repository:r_a]", gotRepos)
	}
	if len(gotWorkloads) != 0 {
		t.Fatalf("shared row workloads = %v, want empty (cross-tenant workloads must be stripped)", gotWorkloads)
	}

	// Single-tenant row owned only by tenant A -> keeps repo and workloads.
	gotRepos, gotWorkloads = filterSBOMTenantIDs([]string{"repository:r_a"}, []string{"workload:w_a"}, Grant{
		AllowedRepositoryIDs: []string{"repository:r_a"},
	})
	if len(gotRepos) != 1 || gotRepos[0] != "repository:r_a" || len(gotWorkloads) != 1 || gotWorkloads[0] != "workload:w_a" {
		t.Fatalf("single-tenant row = (%v, %v), want ([repository:r_a], [workload:w_a])", gotRepos, gotWorkloads)
	}

	// Unscoped caller -> keeps full arrays.
	gotRepos, gotWorkloads = filterSBOMTenantIDs(repos, workloads, Grant{AllScopes: true})
	if len(gotRepos) != 2 || len(gotWorkloads) != 2 {
		t.Fatalf("unscoped row = (%v, %v), want full arrays", gotRepos, gotWorkloads)
	}

	// Scope-grant + non-matching repo-grant MUST NOT fall through and leak
	// ungranted repositories or workloads from a shared scope.
	gotRepos, gotWorkloads = filterSBOMTenantIDs(
		[]string{"repository:r_b"},
		[]string{"workload:w_b"},
		Grant{
			AllowedScopeIDs:      []string{"scope-shared"},
			AllowedRepositoryIDs: []string{"repository:r_a"},
		},
	)
	if len(gotRepos) != 0 {
		t.Fatalf("scope-grant + non-matching repo-grant leaked repos = %v, want empty", gotRepos)
	}
	if len(gotWorkloads) != 0 {
		t.Fatalf("scope-grant + non-matching repo-grant leaked workloads = %v, want empty", gotWorkloads)
	}

	// Scope-only grant (no repo grants) must fail closed on repository_ids and
	// workload_ids and remain strictly monotone as repo grants are added.
	scopeOnlyRepos, scopeOnlyWorkloads := filterSBOMTenantIDs(
		repos,
		workloads,
		Grant{AllowedScopeIDs: []string{"scope-shared"}},
	)
	if len(scopeOnlyRepos) != 0 {
		t.Fatalf("scope-only grant leaked repos = %v, want empty", scopeOnlyRepos)
	}
	if len(scopeOnlyWorkloads) != 0 {
		t.Fatalf("scope-only grant leaked workloads = %v, want empty", scopeOnlyWorkloads)
	}

	// Monotonicity: adding a repo grant to a scope-only grant must never show
	// fewer repos or workloads than the scope-only grant.
	withOneRepo, withOneWorkloads := filterSBOMTenantIDs(
		repos,
		workloads,
		Grant{
			AllowedScopeIDs:      []string{"scope-shared"},
			AllowedRepositoryIDs: []string{"repository:r_a"},
		},
	)
	if len(withOneRepo) < len(scopeOnlyRepos) || len(withOneRepo) != 1 || withOneRepo[0] != "repository:r_a" {
		t.Fatalf("monotonicity violated for repos: scope-only=%v, +r_a=%v", scopeOnlyRepos, withOneRepo)
	}
	if len(withOneWorkloads) < len(scopeOnlyWorkloads) || len(withOneWorkloads) != 0 {
		t.Fatalf("monotonicity violated for workloads on partial repo grant: scope-only=%v, +r_a=%v", scopeOnlyWorkloads, withOneWorkloads)
	}

	withAllRepos, withAllWorkloads := filterSBOMTenantIDs(
		repos,
		workloads,
		Grant{
			AllowedScopeIDs:      []string{"scope-shared"},
			AllowedRepositoryIDs: []string{"repository:r_a", "repository:r_b"},
		},
	)
	if len(withAllRepos) != 2 || len(withAllWorkloads) != 2 {
		t.Fatalf("full repo grant = (%v, %v), want all repos and workloads", withAllRepos, withAllWorkloads)
	}

	// Empty original repository_ids must never leak workload_ids for scoped callers.
	emptyRepoRes, emptyRepoWorkloads := filterSBOMTenantIDs(
		nil,
		workloads,
		Grant{
			AllowedScopeIDs:      []string{"scope-shared"},
			AllowedRepositoryIDs: []string{"repository:r_a"},
		},
	)
	if len(emptyRepoRes) != 0 || len(emptyRepoWorkloads) != 0 {
		t.Fatalf("empty repository_ids row leaked (%v, %v), want empty", emptyRepoRes, emptyRepoWorkloads)
	}
}

// TestPostureSourcePickIsKEVFirstOperatorFrozen pins posture pick site 8
// (#12366): the source DISTINCT ON ranks known_exploited DESC between
// priority_score and has_payload_finding_id, the operator lateral stays
// frozen, and the flag derives from the payload, never the typed column.
func TestPostureSourcePickIsKEVFirstOperatorFrozen(t *testing.T) {
	t.Parallel()

	cveSQL, _ := buildCVEImpactPostureQuery("repository:r_1", Grant{})
	folded := strings.Join(strings.Fields(cveSQL), " ")
	if got := strings.Count(folded, "priority_score DESC, known_exploited DESC, has_payload_finding_id DESC, fact_id ASC"); got != 1 {
		t.Fatalf("posture source picks with the KEV-first order = %d, want 1", got)
	}
	if got := strings.Count(folded, "op.priority_score DESC, op.has_payload_finding_id DESC, op.fact_id ASC"); got != 1 {
		t.Fatalf("posture operator laterals with the frozen order = %d, want 1", got)
	}
	if !strings.Contains(cveSQL, "(COALESCE(fact.payload->>'known_exploited', 'false') = 'true') AS known_exploited") {
		t.Fatal("posture source candidates do not derive known_exploited from the payload")
	}
	if strings.Contains(cveSQL, "fact.known_exploited") || strings.Contains(cveSQL, "op.known_exploited") {
		t.Fatal("posture reads the typed known_exploited column: wide paths derive it from the payload")
	}
}
