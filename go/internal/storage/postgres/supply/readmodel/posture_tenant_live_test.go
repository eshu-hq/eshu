// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel_test

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	supplyreadmodel "github.com/eshu-hq/eshu/go/internal/query/supply/readmodel"
	"github.com/eshu-hq/eshu/go/internal/reducer/securityalert"
	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	storagereadmodel "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/readmodel"
)

// TestServicePostureLivePostgres proves P0-2, P0-3, P2-1, and P2-2 against live
// Postgres 18 using canonical writer shapes: exact Dependabot counts from
// PostgresSecurityAlertReconciliationWriter, active-generation deduplicated
// CVE/KEV/reachability counts using severity_bucket and backfill readiness,
// metadata-only secret scanning posture, exact counts + truncated flags, and
// OR scoped-token grants.
func TestServicePostureLivePostgres(t *testing.T) {
	ctx, db, writerStore := openReadModelProofDB(t)
	now := time.Date(2026, 12, 13, 6, 0, 0, 0, time.UTC)

	seedScope(ctx, t, db, "scope-a", "gen-a-old", "gen-a-old", now.Add(-time.Hour))
	seedScope(ctx, t, db, "scope-a", "gen-a-active", "gen-a-active", now)
	seedScope(ctx, t, db, "scope-b", "gen-b-active", "gen-b-active", now)
	seedScope(ctx, t, db, "operator:vulnerability_suppressions", "gen-op-active", "gen-op-active", now)

	// 1. Seed Dependabot alerts through the canonical reconciliation writer
	// (active generation: 2 open [high, medium], 1 dismissed [low]; superseded
	// generation: 1 open [critical] that must be excluded; tenant B: 1 open).
	reconcileWriter := securityalert.PostgresSecurityAlertReconciliationWriter{
		DB:  storagepostgres.SQLDB{DB: db},
		Now: func() time.Time { return now },
	}
	if _, err := reconcileWriter.WriteSecurityAlertReconciliations(ctx, securityalert.SecurityAlertReconciliationWrite{
		IntentID:     "intent-a-active",
		ScopeID:      "scope-a",
		GenerationID: "gen-a-active",
		SourceSystem: "github",
		Cause:        "live_posture_test",
		Decisions: []securityalert.SecurityAlertReconciliationDecision{
			{
				Provider: "github", ProviderAlertID: "dep-1", ProviderAlertNumber: 1,
				ProviderState: "open", RepositoryID: "repository:r_a", ProviderRepositoryID: "gh:r_a",
				PackageID: "pkg:npm/lodash", Severity: "high", Status: securityalert.SecurityAlertReconciliationMatched,
			},
			{
				Provider: "github", ProviderAlertID: "dep-2", ProviderAlertNumber: 2,
				ProviderState: "open", RepositoryID: "repository:r_a", ProviderRepositoryID: "gh:r_a",
				PackageID: "pkg:npm/axios", Severity: "medium", Status: securityalert.SecurityAlertReconciliationUnmatched,
			},
			{
				Provider: "github", ProviderAlertID: "dep-3", ProviderAlertNumber: 3,
				ProviderState: "dismissed", RepositoryID: "repository:r_a", ProviderRepositoryID: "gh:r_a",
				PackageID: "pkg:npm/minimist", Severity: "low", Status: securityalert.SecurityAlertReconciliationDismissed,
			},
		},
	}); err != nil {
		t.Fatalf("write active dependabot reconciliations: %v", err)
	}
	if _, err := reconcileWriter.WriteSecurityAlertReconciliations(ctx, securityalert.SecurityAlertReconciliationWrite{
		IntentID:     "intent-a-old",
		ScopeID:      "scope-a",
		GenerationID: "gen-a-old",
		SourceSystem: "github",
		Cause:        "superseded_gen",
		Decisions: []securityalert.SecurityAlertReconciliationDecision{
			{
				Provider: "github", ProviderAlertID: "dep-old", ProviderAlertNumber: 99,
				ProviderState: "open", RepositoryID: "repository:r_a", ProviderRepositoryID: "gh:r_a",
				PackageID: "pkg:npm/old", Severity: "critical", Status: securityalert.SecurityAlertReconciliationMatched,
			},
		},
	}); err != nil {
		t.Fatalf("write superseded dependabot reconciliation: %v", err)
	}
	if _, err := reconcileWriter.WriteSecurityAlertReconciliations(ctx, securityalert.SecurityAlertReconciliationWrite{
		IntentID:     "intent-b-active",
		ScopeID:      "scope-b",
		GenerationID: "gen-b-active",
		SourceSystem: "github",
		Cause:        "other_tenant",
		Decisions: []securityalert.SecurityAlertReconciliationDecision{
			{
				Provider: "github", ProviderAlertID: "dep-b", ProviderAlertNumber: 50,
				ProviderState: "open", RepositoryID: "repository:r_b", ProviderRepositoryID: "gh:r_b",
				PackageID: "pkg:npm/secret", Severity: "critical", Status: securityalert.SecurityAlertReconciliationMatched,
			},
		},
	}); err != nil {
		t.Fatalf("write tenant B dependabot reconciliation: %v", err)
	}

	// 2. Seed CVE impact rows in supply_chain_impact_finding_supports:
	// - ck-1 has TWO active support rows (must deduplicate to 1 finding: critical, KEV, reachable)
	// - ck-2 has ONE active support row (high, affected_derived, non-KEV, not_called)
	// - ck-suppressed has active source + active operator false_positive override (excluded)
	// - ck-old is on superseded gen-a-old (excluded)
	// - ck-tenant-b belongs to repository:r_b (excluded)
	seedSupport := func(factID, canonicalKey, scopeID, ownerScopeID, genID, repoID, status, sevBucket, supState, payload string, prio int) {
		mustExecLive(ctx, t, db, `
INSERT INTO supply_chain_impact_finding_supports (
  fact_id, canonical_key, scope_id, owner_scope_id, generation_id, finding_id,
  has_payload_finding_id, priority_score, source_confidence, suppression_state,
  impact_status, ecosystem, severity_bucket, repository_id, cve_id, payload
) VALUES ($1,$2,$3,$4,$5,$6,1,$7,'direct',$8,$9,'npm',$10,$11,$12,$13::jsonb)`,
			factID, canonicalKey, scopeID, ownerScopeID, genID, "finding:"+factID,
			prio, supState, status, sevBucket, repoID, "CVE-2026-"+factID, payload)
	}
	seedSupport("f-ck1-a", "ck-1", "scope-a", "scope-a", "gen-a-active", "repository:r_a",
		"affected_exact", "critical", "active", `{"known_exploited":true,"reachability":{"state":"reachable"}}`, 95)
	seedSupport("f-ck1-b", "ck-1", "scope-a", "scope-a", "gen-a-active", "repository:r_a",
		"affected_exact", "critical", "active", `{"known_exploited":true,"reachability":{"state":"reachable"}}`, 80)
	seedSupport("f-ck2", "ck-2", "scope-a", "scope-a", "gen-a-active", "repository:r_a",
		"affected_derived", "high", "active", `{"known_exploited":false,"reachability":{"state":"not_called"}}`, 70)
	seedSupport("f-sup-src", "ck-suppressed", "scope-a", "scope-a", "gen-a-active", "repository:r_a",
		"affected_exact", "high", "active", `{"known_exploited":true,"reachability":{"state":"reachable"}}`, 90)
	seedSupport("f-sup-op", "ck-suppressed", "operator:vulnerability_suppressions", "", "gen-op-active", "repository:r_a",
		"affected_exact", "high", "false_positive", `{"suppression":{"state":"false_positive"}}`, 100)
	// Malformed expires_at on an operator suppression must be treated as expired
	// via pg_input_is_valid rather than crashing the CVE posture query.
	seedSupport("f-bad-exp-src", "ck-bad-exp", "scope-a", "scope-a", "gen-a-active", "repository:r_a",
		"affected_exact", "medium", "active", `{"known_exploited":false,"reachability":{"state":"unknown"}}`, 75)
	seedSupport("f-bad-exp-op", "ck-bad-exp", "operator:vulnerability_suppressions", "", "gen-op-active", "repository:r_a",
		"affected_exact", "medium", "accepted_risk", `{"suppression":{"state":"accepted_risk","expires_at":"not-a-timestamp"}}`, 100)
	seedSupport("f-old", "ck-old", "scope-a", "scope-a", "gen-a-old", "repository:r_a",
		"affected_exact", "critical", "active", `{"known_exploited":true,"reachability":{"state":"reachable"}}`, 99)
	seedSupport("f-tenant-b", "ck-b", "scope-b", "scope-b", "gen-b-active", "repository:r_b",
		"affected_exact", "critical", "active", `{"known_exploited":true,"reachability":{"state":"reachable"}}`, 99)

	// 3. Seed 12 code scanning alerts (12 distinct rules -> TopRules truncated=true, Total=12)
	// and 2 secret scanning alerts (metadata-only).
	fence := storagereadmodel.Fence{Token: 1, ObservedAt: now}
	codeAlerts := make([]storagereadmodel.ScanningAlert, 0, 14)
	for i := 1; i <= 12; i++ {
		state := "open"
		if i > 8 {
			state = "fixed"
		}
		codeAlerts = append(codeAlerts, storagereadmodel.ScanningAlert{
			Fence:     fence,
			AlertKind: storagereadmodel.AlertKindCodeScanning, Provider: "github",
			RepositoryID: "repository:r_a", AlertKey: fmt.Sprintf("code-%02d", i),
			State: state, Severity: "high", RuleID: fmt.Sprintf("rule/r-%02d", i),
			ProviderUpdatedAt: &now,
		})
	}
	codeAlerts = append(codeAlerts,
		storagereadmodel.ScanningAlert{
			Fence:     fence,
			AlertKind: storagereadmodel.AlertKindSecretScanning, Provider: "github",
			RepositoryID: "repository:r_a", AlertKey: "sec-1", State: "open",
			SecretType: "aws_access_key_id", Validity: "active", ProviderUpdatedAt: &now,
		},
		storagereadmodel.ScanningAlert{
			Fence:     fence,
			AlertKind: storagereadmodel.AlertKindSecretScanning, Provider: "github",
			RepositoryID: "repository:r_a", AlertKey: "sec-2", State: "resolved",
			SecretType: "github_pat", Validity: "inactive", ProviderUpdatedAt: &now,
		},
	)
	if _, err := writerStore.UpsertScanningAlerts(ctx, storagereadmodel.ScanningAlertWrite{
		ScopeID:      "scope-a",
		GenerationID: "gen-a-active",
		Alerts:       codeAlerts,
	}); err != nil {
		t.Fatalf("seed scanning alerts: %v", err)
	}

	// 4. Seed 12 SBOM components for repository:r_a (SamplePackages=10, Truncated=true, TotalComponents=12).
	sbomComps := make([]storagereadmodel.SBOMComponent, 0, 12)
	for i := 1; i <= 12; i++ {
		sbomComps = append(sbomComps, storagereadmodel.SBOMComponent{
			Fence:      fence,
			DocumentID: "doc-a", ComponentKey: fmt.Sprintf("comp-%02d", i),
			PURL: fmt.Sprintf("pkg:npm/lib-%02d@1.0.0", i), PackageName: fmt.Sprintf("lib-%02d", i),
			Ecosystem: "npm", Version: "1.0.0", Licenses: []string{"MIT"},
			RepositoryIDs: []string{"repository:r_a"}, WorkloadIDs: []string{"workload:w_a"},
		})
	}
	if _, err := writerStore.ReplaceSBOMComponents(ctx, storagereadmodel.SBOMComponentWrite{
		ScopeID:      "scope-a",
		GenerationID: "gen-a-active",
		Components:   sbomComps,
	}); err != nil {
		t.Fatalf("seed SBOM components: %v", err)
	}

	enricher := supplyreadmodel.NewPostureEnricher(liveSQLReadStore{db: db})

	// Before backfill marker is complete, CVE impact posture MUST fail closed.
	unreadySec, unreadyErr := enricher.ForService(ctx, "repository:r_a", "workload:w_a", supplyreadmodel.Grant{AllScopes: true})
	if unreadyErr == nil {
		t.Fatal("expected CVE impact posture error while supports backfill marker is incomplete")
	}
	if unreadySec.CVEImpact.TotalFindings != 0 {
		t.Fatalf("unready CVEImpact.TotalFindings = %d, want 0", unreadySec.CVEImpact.TotalFindings)
	}

	// Mark supports backfill complete at current contract version.
	mustExecLive(ctx, t, db, `
INSERT INTO supply_chain_impact_finding_supports_backfill (marker_name, contract_version, completed_at)
VALUES ($1, $2, $3)
ON CONFLICT (marker_name) DO UPDATE SET contract_version = EXCLUDED.contract_version, completed_at = EXCLUDED.completed_at`,
		storagepostgres.SupplyChainImpactSupportsBackfillMarker,
		storagepostgres.SupplyChainImpactSupportsContractVersion,
		now)

	// P2-2: Scoped grant with AllowedRepositoryIDs=["repository:r_a"] and an
	// unrelated AllowedScopeIDs=["scope-unrelated"] MUST succeed via OR semantics.
	grantA := supplyreadmodel.Grant{
		AllowedRepositoryIDs: []string{"repository:r_a"},
		AllowedScopeIDs:      []string{"scope-unrelated"},
	}
	got, err := enricher.ForService(ctx, "repository:r_a", "workload:w_a", grantA)
	if err != nil {
		t.Fatalf("ForService(grantA) error = %v (read_errors=%v)", err, got.ReadErrors)
	}
	if got.Dependabot.Total != 3 || got.Dependabot.Open != 2 || got.Dependabot.BySeverity["high"] != 1 || got.Dependabot.BySeverity["medium"] != 1 || got.Dependabot.BySeverity["low"] != 1 || got.Dependabot.BySeverity["critical"] != 0 {
		t.Fatalf("Dependabot posture = %+v, want total=3 open=2 high=1 medium=1 low=1 critical=0", got.Dependabot)
	}
	if got.CVEImpact.TotalFindings != 3 || got.CVEImpact.AffectedFindings != 3 || got.CVEImpact.KEVFindings != 1 || got.CVEImpact.ReachableFindings != 1 || got.CVEImpact.BySeverity["critical"] != 1 || got.CVEImpact.BySeverity["high"] != 1 || got.CVEImpact.BySeverity["medium"] != 1 {
		t.Fatalf("CVEImpact posture = %+v, want total=3 affected=3 kev=1 reachable=1 critical=1 high=1 medium=1 (malformed expires_at treated as expired)", got.CVEImpact)
	}
	if got.CodeScanning.Total != 12 || got.CodeScanning.Open != 8 || len(got.CodeScanning.TopRules) != 10 || !got.CodeScanning.Truncated {
		t.Fatalf("CodeScanning posture = %+v, want total=12 open=8 top_rules=10 truncated=true", got.CodeScanning)
	}
	if !got.SecretScanning.MetadataOnly || got.SecretScanning.Total != 2 || got.SecretScanning.Open != 1 || got.SecretScanning.ByValidity["active"] != 1 || got.SecretScanning.BySecretType["aws_access_key_id"] != 1 {
		t.Fatalf("SecretScanning posture = %+v, want metadata_only=true total=2 open=1 active=1", got.SecretScanning)
	}
	if got.PackageSummary.TotalComponents != 12 || len(got.PackageSummary.SamplePackages) != 10 || !got.PackageSummary.Truncated || got.PackageSummary.ByEcosystem["npm"] != 12 {
		t.Fatalf("PackageSummary posture = %+v, want total=12 sample=10 truncated=true npm=12", got.PackageSummary)
	}

	// Verify serialized JSON contains zero forbidden secret fields.
	raw, err := json.Marshal(got.Map())
	if err != nil {
		t.Fatalf("marshal posture map: %v", err)
	}
	for _, forbidden := range []string{"raw_secret", "snippet", "sarif_message", "dismissed_comment"} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("posture JSON leaked forbidden key %q: %s", forbidden, string(raw))
		}
	}

	// Tenant B grant requesting repository:r_a MUST observe zero counts across every section.
	denied, err := enricher.ForService(ctx, "repository:r_a", "workload:w_a", supplyreadmodel.Grant{
		AllowedRepositoryIDs: []string{"repository:r_b"},
	})
	if err != nil {
		t.Fatalf("ForService(tenantB on r_a) error = %v", err)
	}
	if denied.HasData() {
		t.Fatalf("tenant B grant must see zero posture for repository:r_a, got %+v", denied)
	}
}

// TestSBOMComponentsCrossTenantArrayIntersectionLive proves P1-2 and list-query
// tenant grant isolation on live Postgres 18:
//   - a scoped caller reading a shared sbom_components_current row belonging to
//     both repository:r_a and repository:r_b never sees tenant B's
//     repository_ids or workload_ids,
//   - ListSBOMComponents enforces repo-only, scope-only, both-arm OR, and
//     foreign grants without leaking foreign-only rows, and
//   - ListCodeScanningAlerts and ListSecretScanningAlerts enforce repo-only,
//     scope-only, both-arm OR, and foreign grants across scopes and repos.
func TestSBOMComponentsCrossTenantArrayIntersectionLive(t *testing.T) {
	ctx, db, writerStore := openReadModelProofDB(t)
	now := time.Date(2026, 12, 13, 6, 0, 0, 0, time.UTC)

	seedScope(ctx, t, db, "scope-shared", "gen-shared-1", "gen-shared-1", now)
	seedScope(ctx, t, db, "scope:a", "gen-a-1", "gen-a-1", now)
	seedScope(ctx, t, db, "scope:b", "gen-b-1", "gen-b-1", now)
	fence := storagereadmodel.Fence{Token: 1, ObservedAt: now}
	if _, err := writerStore.ReplaceSBOMComponents(ctx, storagereadmodel.SBOMComponentWrite{
		ScopeID:      "scope-shared",
		GenerationID: "gen-shared-1",
		Components: []storagereadmodel.SBOMComponent{
			{
				Fence:      fence,
				DocumentID: "doc-shared", ComponentKey: "comp-shared",
				PURL: "pkg:npm/lodash@4.17.21", PackageName: "lodash", Ecosystem: "npm", Version: "4.17.21",
				RepositoryIDs: []string{"repository:r_a", "repository:r_b"},
				WorkloadIDs:   []string{"workload:w_a", "workload:w_b"},
			},
		},
	}); err != nil {
		t.Fatalf("seed shared SBOM components: %v", err)
	}
	if _, err := writerStore.ReplaceSBOMComponents(ctx, storagereadmodel.SBOMComponentWrite{
		ScopeID:      "scope:a",
		GenerationID: "gen-a-1",
		Components: []storagereadmodel.SBOMComponent{
			{
				Fence:      fence,
				DocumentID: "doc-a-only", ComponentKey: "comp-a-only",
				PURL: "pkg:npm/internal-a@1.0.0", PackageName: "internal-a", Ecosystem: "npm", Version: "1.0.0",
				RepositoryIDs: []string{"repository:r_a"},
				WorkloadIDs:   []string{"workload:w_a"},
			},
		},
	}); err != nil {
		t.Fatalf("seed scope:a SBOM components: %v", err)
	}
	if _, err := writerStore.ReplaceSBOMComponents(ctx, storagereadmodel.SBOMComponentWrite{
		ScopeID:      "scope:b",
		GenerationID: "gen-b-1",
		Components: []storagereadmodel.SBOMComponent{
			{
				Fence:      fence,
				DocumentID: "doc-b-only", ComponentKey: "comp-b-only",
				PURL: "pkg:npm/internal-b@1.0.0", PackageName: "internal-b", Ecosystem: "npm", Version: "1.0.0",
				RepositoryIDs: []string{"repository:r_b"},
				WorkloadIDs:   []string{"workload:w_b"},
			},
		},
	}); err != nil {
		t.Fatalf("seed scope:b SBOM components: %v", err)
	}

	readStore := supplyreadmodel.NewPostgresStoreWithReadStore(liveSQLReadStore{db: db})
	rows, err := readStore.ListSBOMComponents(ctx, supplyreadmodel.SBOMComponentFilter{
		Grant: supplyreadmodel.Grant{AllowedRepositoryIDs: []string{"repository:r_a"}},
		Limit: 10,
	})
	if err != nil {
		t.Fatalf("ListSBOMComponents(tenant A): %v", err)
	}
	if gotKeys := sbomComponentKeys(rows); !slices.Equal(gotKeys, []string{"comp-a-only", "comp-shared"}) {
		t.Fatalf("ListSBOMComponents(repo r_a) keys = %v, want [comp-a-only comp-shared] (must exclude foreign comp-b-only)", gotKeys)
	}
	byKey := map[string]supplyreadmodel.SBOMComponentRow{}
	for _, row := range rows {
		byKey[row.ComponentKey] = row
	}

	shared := byKey["comp-shared"]
	if len(shared.RepositoryIDs) != 1 || shared.RepositoryIDs[0] != "repository:r_a" {
		t.Fatalf("shared row RepositoryIDs = %v, want [repository:r_a] (must strip repository:r_b)", shared.RepositoryIDs)
	}
	if len(shared.WorkloadIDs) != 0 {
		t.Fatalf("shared row WorkloadIDs = %v, want empty (must strip cross-tenant workload_ids)", shared.WorkloadIDs)
	}

	onlyA := byKey["comp-a-only"]
	if len(onlyA.RepositoryIDs) != 1 || onlyA.RepositoryIDs[0] != "repository:r_a" || len(onlyA.WorkloadIDs) != 1 || onlyA.WorkloadIDs[0] != "workload:w_a" {
		t.Fatalf("single-tenant row = (repos=%v, workloads=%v), want ([repository:r_a], [workload:w_a])", onlyA.RepositoryIDs, onlyA.WorkloadIDs)
	}

	scopeBRows, err := readStore.ListSBOMComponents(ctx, supplyreadmodel.SBOMComponentFilter{
		Grant: supplyreadmodel.Grant{AllowedScopeIDs: []string{"scope:b"}},
		Limit: 10,
	})
	if err != nil {
		t.Fatalf("ListSBOMComponents(scope:b): %v", err)
	}
	if gotKeys := sbomComponentKeys(scopeBRows); !slices.Equal(gotKeys, []string{"comp-b-only"}) {
		t.Fatalf("ListSBOMComponents(scope:b) keys = %v, want [comp-b-only]", gotKeys)
	}

	orRows, err := readStore.ListSBOMComponents(ctx, supplyreadmodel.SBOMComponentFilter{
		Grant: supplyreadmodel.Grant{
			AllowedScopeIDs:      []string{"scope:a"},
			AllowedRepositoryIDs: []string{"repository:r_b"},
		},
		Limit: 10,
	})
	if err != nil {
		t.Fatalf("ListSBOMComponents(scope:a OR repo r_b): %v", err)
	}
	if gotKeys := sbomComponentKeys(orRows); !slices.Equal(gotKeys, []string{"comp-a-only", "comp-b-only", "comp-shared"}) {
		t.Fatalf("ListSBOMComponents(scope:a OR repo r_b) keys = %v, want [comp-a-only comp-b-only comp-shared]", gotKeys)
	}

	foreignRows, err := readStore.ListSBOMComponents(ctx, supplyreadmodel.SBOMComponentFilter{
		Grant: supplyreadmodel.Grant{AllowedRepositoryIDs: []string{"repository:r_foreign"}},
		Limit: 10,
	})
	if err != nil {
		t.Fatalf("ListSBOMComponents(foreign): %v", err)
	}
	if len(foreignRows) != 0 {
		t.Fatalf("ListSBOMComponents(foreign) keys = %v, want empty", sbomComponentKeys(foreignRows))
	}

	t.Run("scanning_alerts_tenant_isolation", func(t *testing.T) {
		verifyScanningAlertsTenantIsolationLive(ctx, t, writerStore, readStore, now)
	})
}
