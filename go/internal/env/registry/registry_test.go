// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package registry

import (
	"strings"
	"testing"
)

func TestDefaultRegistryBuilds(t *testing.T) {
	t.Parallel()
	r := Default()
	if len(r.Entries()) == 0 {
		t.Fatal("Default registry is empty")
	}
}

func TestDefaultRegistryIncludesRulePackDir(t *testing.T) {
	t.Parallel()
	entry, ok := Default().Lookup("ESHU_RULE_PACK_DIR")
	if !ok {
		t.Fatal("ESHU_RULE_PACK_DIR missing from Default()")
	}
	if entry.Type != VarString || entry.Subsystem != "reducer" || entry.Default != "" {
		t.Fatalf("ESHU_RULE_PACK_DIR metadata = (%q, %q, %q), want (string, reducer, empty)", entry.Type, entry.Subsystem, entry.Default)
	}
	if findings := Default().Validate(map[string]string{"ESHU_RULE_PACK_DIR": "/etc/eshu/packs"}, true); len(findings) != 0 {
		t.Fatalf("registered ESHU_RULE_PACK_DIR rejected: %+v", findings)
	}
}

func TestDefaultRegistryRetiresInfraInventoryBackfillRunner(t *testing.T) {
	t.Parallel()
	entry, ok := Default().Lookup("ESHU_REDUCER_MAINTENANCE_ENABLED")
	if !ok {
		t.Fatal("ESHU_REDUCER_MAINTENANCE_ENABLED missing from Default()")
	}
	if strings.Contains(entry.Description, "InfraInventoryBackfillRunner") {
		t.Fatalf("ESHU_REDUCER_MAINTENANCE_ENABLED description still mentions retired InfraInventoryBackfillRunner: %q", entry.Description)
	}
	if !strings.Contains(entry.Description, "InfraInventoryReconcileRunner") {
		t.Fatalf("ESHU_REDUCER_MAINTENANCE_ENABLED description missing InfraInventoryReconcileRunner: %q", entry.Description)
	}
}

func TestDefaultRegistryRetiresWinnersAuditAndStagedRouting(t *testing.T) {
	t.Parallel()
	r := Default()
	routing, ok := r.Lookup("ESHU_POSTGRES_READ_ROUTING")
	if !ok {
		t.Fatal("ESHU_POSTGRES_READ_ROUTING missing from Default()")
	}
	for _, retired := range []string{"stale-audits", "staged-audits"} {
		for _, allowed := range routing.Allowed {
			if allowed == retired {
				t.Fatalf("ESHU_POSTGRES_READ_ROUTING still allows retired mode %q", retired)
			}
		}
	}
	for _, retired := range []string{
		"ESHU_SUPPLY_CHAIN_IMPACT_WINNERS_AUDIT_INTERVAL",
		"ESHU_SUPPLY_CHAIN_IMPACT_WINNERS_AUDIT_RANGE_BUDGET",
		"ESHU_SUPPLY_CHAIN_IMPACT_WINNERS_AUDIT_TICK_BUDGET",
	} {
		if _, ok := r.Lookup(retired); ok {
			t.Fatalf("retired env var %s still registered in Default()", retired)
		}
	}
}

func TestDefaultRegistryRetiresCloudResourceStampBackfillVars(t *testing.T) {
	t.Parallel()
	entry, ok := Default().Lookup("ESHU_REDUCER_MAINTENANCE_ENABLED")
	if !ok {
		t.Fatal("ESHU_REDUCER_MAINTENANCE_ENABLED missing from Default()")
	}
	if strings.Contains(entry.Description, "CloudResourceStampBackfillRunner") {
		t.Fatalf("ESHU_REDUCER_MAINTENANCE_ENABLED description still mentions retired CloudResourceStampBackfillRunner: %q", entry.Description)
	}
	if !strings.Contains(entry.Description, "CloudResourceOriginBackfillRunner") {
		t.Fatalf("ESHU_REDUCER_MAINTENANCE_ENABLED description missing CloudResourceOriginBackfillRunner: %q", entry.Description)
	}
}

func TestDefaultRegistryIncludesStatusDiagnosticReport(t *testing.T) {
	t.Parallel()
	entry, ok := Default().Lookup("ESHU_STATUS_DIAGNOSTIC_REPORT")
	if !ok {
		t.Fatal("status diagnostic output path missing from default registry")
	}
	if entry.Type != VarString || entry.Subsystem != "api" || entry.Default != "" {
		t.Fatalf("diagnostic metadata=(%q,%q,%q), want string,api,disabled", entry.Type, entry.Subsystem, entry.Default)
	}
	if findings := Default().Validate(map[string]string{"ESHU_STATUS_DIAGNOSTIC_REPORT": "diagnostic.json"}, true); len(findings) != 0 {
		t.Fatalf("registered diagnostic configuration rejected: %+v", findings)
	}
}

// TestDefaultRegistryIncludesDeclarativeProvidersFile pins the #12777
// boot-time reconciler variable and its #12793 enabled: false kill-switch
// documentation: a string file path in the auth subsystem with no default,
// so an unset deployment stays in local-user mode.
func TestDefaultRegistryIncludesDeclarativeProvidersFile(t *testing.T) {
	t.Parallel()
	entry, ok := Default().Lookup("ESHU_AUTH_PROVIDERS_DECLARATIVE_FILE")
	if !ok {
		t.Fatal("ESHU_AUTH_PROVIDERS_DECLARATIVE_FILE missing from default registry")
	}
	if entry.Type != VarString || entry.Subsystem != "auth" || entry.Default != "" {
		t.Fatalf("ESHU_AUTH_PROVIDERS_DECLARATIVE_FILE metadata = (%q, %q, %q), want (string, auth, empty)", entry.Type, entry.Subsystem, entry.Default)
	}
	for _, want := range []string{"enabled: false", "#12793", "nothing active to disable"} {
		if !strings.Contains(entry.Description, want) {
			t.Fatalf("ESHU_AUTH_PROVIDERS_DECLARATIVE_FILE description missing %q: %q", want, entry.Description)
		}
	}
	if findings := Default().Validate(map[string]string{"ESHU_AUTH_PROVIDERS_DECLARATIVE_FILE": "/etc/eshu/providers.yaml"}, true); len(findings) != 0 {
		t.Fatalf("registered declarative providers file rejected: %+v", findings)
	}
}

func TestDefaultRegistryIncludesAuthSAMLAndDefaultTenant(t *testing.T) {
	t.Parallel()
	r := Default()

	saml, ok := r.Lookup("ESHU_AUTH_SAML_ENABLED")
	if !ok {
		t.Fatal("ESHU_AUTH_SAML_ENABLED missing from default registry")
	}
	if saml.Type != VarBool || saml.Default != "false" || saml.Subsystem != "api" {
		t.Fatalf("ESHU_AUTH_SAML_ENABLED metadata = (%q, %q, %q), want (bool, false, api)", saml.Type, saml.Default, saml.Subsystem)
	}

	tenant, ok := r.Lookup("ESHU_DEFAULT_TENANT_ID")
	if !ok {
		t.Fatal("ESHU_DEFAULT_TENANT_ID missing from default registry")
	}
	if tenant.Type != VarString || tenant.Default != "default" || tenant.Subsystem != "api" {
		t.Fatalf("ESHU_DEFAULT_TENANT_ID metadata = (%q, %q, %q), want (string, default, api)", tenant.Type, tenant.Default, tenant.Subsystem)
	}
}

func TestDefaultRegistryIncludesSetupTokenAndReopenSettings(t *testing.T) {
	t.Parallel()
	r := Default()
	for _, tc := range []struct {
		name     string
		typeOf   VarType
		defValue string
	}{
		{"ESHU_SETUP_TOKEN", VarString, ""},
		{"ESHU_SETUP_TOKEN_FILE", VarString, ""},
		{"ESHU_AUTH_SETUP_REOPEN", VarBool, "false"},
	} {
		entry, ok := r.Lookup(tc.name)
		if !ok {
			t.Fatalf("%s missing from default registry", tc.name)
		}
		if entry.Type != tc.typeOf || entry.Subsystem != "auth" || entry.Default != tc.defValue {
			t.Fatalf("%s metadata = (%q, %q, %q), want (%q, auth, %q)", tc.name, entry.Type, entry.Subsystem, entry.Default, tc.typeOf, tc.defValue)
		}
	}
}

func TestDefaultRegistryIncludesPostgresReaderSettings(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		typeOf VarType
	}{
		{"ESHU_POSTGRES_EXPECTED_SYSTEM_ID", VarString},
		{"ESHU_POSTGRES_READ_DSN", VarDSN},
		{"ESHU_POSTGRES_READ_MEMBERS", VarString},
		{"ESHU_POSTGRES_READ_SNAPSHOT_EXPORT_BUILDS", VarString},
		{"ESHU_POSTGRES_READ_MAX_IDLE_CONNS", VarInt},
		{"ESHU_POSTGRES_READ_MAX_OPEN_CONNS", VarInt},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entry, ok := Default().Lookup(tc.name)
			if !ok {
				t.Fatalf("%s missing from default registry", tc.name)
			}
			if entry.Type != tc.typeOf || entry.Subsystem != "postgres" || entry.Default != "" {
				t.Fatalf("%s metadata = (%q, %q, %q), want (%q, postgres, empty dynamic default)", tc.name, entry.Type, entry.Subsystem, entry.Default, tc.typeOf)
			}
		})
	}
}

func TestDefaultRegistryIncludesGraphSchemaAdoptionOnly(t *testing.T) {
	t.Parallel()
	const name = "ESHU_GRAPH_SCHEMA_ADOPT_ONLY"
	entry, ok := Default().Lookup(name)
	if !ok {
		t.Fatalf("%s missing from default registry", name)
	}
	if entry.Type != VarBool || entry.Default != "false" || entry.Subsystem != "graph" {
		t.Fatalf("%s metadata = (%q, %q, %q), want (bool, false, graph)", name, entry.Type, entry.Default, entry.Subsystem)
	}
}

func TestDefaultRegistryIncludesScopedTokenRegistryFile(t *testing.T) {
	t.Parallel()
	r := Default()

	entry, ok := r.Lookup("ESHU_SCOPED_TOKENS_FILE")
	if !ok {
		t.Fatal("ESHU_SCOPED_TOKENS_FILE missing from default registry")
	}
	if entry.Type != VarString {
		t.Fatalf("ESHU_SCOPED_TOKENS_FILE type = %q, want %q", entry.Type, VarString)
	}
	if entry.Subsystem != "api" {
		t.Fatalf("ESHU_SCOPED_TOKENS_FILE subsystem = %q, want api", entry.Subsystem)
	}
}

// TestDefaultRegistryIncludesGovernanceMode covers the one governance variable
// that changes enforcement instead of only status readback: cmd/api and
// the MCP satellite both derive the all-scope route opening from it, and public
// documentation cites it by name, which the docs-cli-env-refs ratchet accepts
// only for a registered variable.
func TestDefaultRegistryIncludesGovernanceMode(t *testing.T) {
	t.Parallel()
	r := Default()

	entry, ok := r.Lookup("ESHU_GOVERNANCE_MODE")
	if !ok {
		t.Fatal("ESHU_GOVERNANCE_MODE missing from default registry")
	}
	if entry.Type != VarEnum {
		t.Fatalf("ESHU_GOVERNANCE_MODE type = %q, want %q", entry.Type, VarEnum)
	}
	if entry.Subsystem != "api" {
		t.Fatalf("ESHU_GOVERNANCE_MODE subsystem = %q, want api", entry.Subsystem)
	}
	if entry.Default != "local_no_policy" {
		t.Fatalf("ESHU_GOVERNANCE_MODE default = %q, want local_no_policy", entry.Default)
	}
	gotAllowed := strings.Join(entry.Allowed, ",")
	wantAllowed := "local_no_policy,hosted_single_tenant,hosted_multi_tenant"
	if gotAllowed != wantAllowed {
		t.Fatalf("ESHU_GOVERNANCE_MODE allowed = %q, want %q", gotAllowed, wantAllowed)
	}
}

func TestDefaultRegistryIncludesSearchIndexReindexSettings(t *testing.T) {
	t.Parallel()
	r := Default()
	for _, tc := range []struct {
		name     string
		typeOf   VarType
		defValue string
	}{
		{"ESHU_GENERATION_RETENTION_SEARCH_INDEX_REINDEX_ENABLED", VarBool, "false"},
		{"ESHU_GENERATION_RETENTION_SEARCH_INDEX_REINDEX_TIMEOUT", VarDuration, "30m"},
		{"ESHU_GENERATION_RETENTION_SEARCH_INDEX_REINDEX_COOLDOWN", VarDuration, "24h"},
		{"ESHU_GENERATION_RETENTION_SEARCH_INDEX_REINDEX_MIN_INDEX_BYTES", VarInt, "4294967296"},
		{"ESHU_GENERATION_RETENTION_SEARCH_INDEX_REINDEX_MIN_INDEX_BYTES_PER_ROW", VarInt, "8192"},
		{"ESHU_GENERATION_RETENTION_SEARCH_INDEX_REINDEX_MAX_INDEX_BYTES", VarInt, "274877906944"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entry, ok := r.Lookup(tc.name)
			if !ok {
				t.Fatalf("%s missing from default registry", tc.name)
			}
			if entry.Type != tc.typeOf || entry.Subsystem != "reducer" || entry.Default != tc.defValue {
				t.Fatalf("%s = (%q, %q, %q), want (%q, reducer, %q)", tc.name, entry.Type, entry.Subsystem, entry.Default, tc.typeOf, tc.defValue)
			}
		})
	}
}

func TestDefaultRegistryIncludesCrossRepoBackwardEvidenceMaxWait(t *testing.T) {
	t.Parallel()
	r := Default()

	entry, ok := r.Lookup("ESHU_REDUCER_CROSS_REPO_BACKWARD_EVIDENCE_MAX_WAIT")
	if !ok {
		t.Fatal("ESHU_REDUCER_CROSS_REPO_BACKWARD_EVIDENCE_MAX_WAIT missing from default registry")
	}
	if entry.Type != VarDuration || entry.Subsystem != "reducer" || entry.Default != "2h" {
		t.Fatalf("entry = (%q, %q, %q), want (%q, reducer, 2h)", entry.Type, entry.Subsystem, entry.Default, VarDuration)
	}
}

func TestRenderMarkdownEndsWithSingleTrailingNewline(t *testing.T) {
	t.Parallel()

	doc := Default().RenderMarkdown()
	if !strings.HasSuffix(doc, "\n") {
		t.Fatal("RenderMarkdown() output must end with one trailing newline")
	}
	if strings.HasSuffix(doc, "\n\n") {
		t.Fatal("RenderMarkdown() output must not end with a blank line")
	}
}

func TestValidateInvalidValuesAreErrors(t *testing.T) {
	t.Parallel()
	r := Default()

	env := map[string]string{
		"ESHU_POSTGRES_MAX_OPEN_CONNS": "thirty", // not an int
		"ESHU_POSTGRES_PING_TIMEOUT":   "10",     // missing duration unit
		"ESHU_GRAPH_BACKEND":           "sqlite", // not an allowed enum value
		"ESHU_QUERY_PROFILE":           "production",
	}
	findings := r.Validate(env, false)

	wantErr := map[string]bool{
		"ESHU_POSTGRES_MAX_OPEN_CONNS": true,
		"ESHU_POSTGRES_PING_TIMEOUT":   true,
		"ESHU_GRAPH_BACKEND":           true,
	}
	gotErr := map[string]bool{}
	for _, f := range findings {
		if f.Kind == FindingInvalidValue {
			if !f.Error {
				t.Errorf("invalid-value finding for %s should be an error", f.Name)
			}
			gotErr[f.Name] = true
		}
	}
	for name := range wantErr {
		if !gotErr[name] {
			t.Errorf("expected invalid-value finding for %s, got none", name)
		}
	}
	if gotErr["ESHU_QUERY_PROFILE"] {
		t.Error("ESHU_QUERY_PROFILE=production is valid and should not be flagged")
	}
}

func TestValidateDeprecatedAliasWarns(t *testing.T) {
	t.Parallel()
	r := Default()

	findings := r.Validate(map[string]string{"ESHU_REDUCER_CLAIM_DOMAIN": "code"}, false)
	var found bool
	for _, f := range findings {
		if f.Name == "ESHU_REDUCER_CLAIM_DOMAIN" && f.Kind == FindingDeprecated {
			found = true
			if f.Error {
				t.Error("deprecated finding should be a warning, not an error")
			}
		}
	}
	if !found {
		t.Fatal("expected a deprecated finding for ESHU_REDUCER_CLAIM_DOMAIN")
	}
}

func TestValidateAliasIsAccepted(t *testing.T) {
	t.Parallel()
	r := Default()

	// Setting the legacy enable-claims alias is valid (not unknown).
	findings := r.Validate(map[string]string{"ESHU_WORKFLOW_COORDINATOR_ENABLE_CLAIMS": "true"}, true)
	for _, f := range findings {
		if f.Kind == FindingUnknown {
			t.Errorf("alias should be recognized, got unknown finding: %s", f.Message)
		}
	}
}

func TestValidateUnknownTypoSuggestsKnownName(t *testing.T) {
	t.Parallel()
	r := Default()

	// A near-miss of a registered variable should be flagged even in non-strict
	// mode, with a suggestion.
	findings := r.Validate(map[string]string{"ESHU_POSTGRES_DSNN": "x"}, false)
	var found bool
	for _, f := range findings {
		if f.Name == "ESHU_POSTGRES_DSNN" && f.Kind == FindingUnknown {
			found = true
		}
	}
	if !found {
		t.Fatal("expected an unknown-with-suggestion finding for ESHU_POSTGRES_DSNN")
	}
}

func TestValidateUnknownOutOfScopeSilentByDefault(t *testing.T) {
	t.Parallel()
	r := Default()

	// A legitimate out-of-scope collector variable must not be flagged unless
	// strict mode is requested, to avoid noise. Container-registry credential
	// variables are an out-of-scope example: real ESHU_* names that are not
	// registered here.
	outOfScope := "ESHU_ACR_OCI_PASSWORD"
	if got := r.Validate(map[string]string{outOfScope: "secret"}, false); len(got) != 0 {
		t.Fatalf("non-strict validate flagged out-of-scope var: %+v", got)
	}
	strict := r.Validate(map[string]string{outOfScope: "secret"}, true)
	var found bool
	for _, f := range strict {
		if f.Name == outOfScope && f.Kind == FindingUnknown {
			found = true
		}
	}
	if !found {
		t.Fatal("strict validate should flag the out-of-scope variable")
	}
}

func TestNewRejectsDuplicateName(t *testing.T) {
	t.Parallel()
	_, err := New([]Entry{
		{Name: "ESHU_X", Type: VarString, Subsystem: "runtime"},
		{Name: "ESHU_X", Type: VarString, Subsystem: "runtime"},
	})
	if err == nil {
		t.Fatal("expected error for duplicate name")
	}
}

func TestDefaultRegistrySupplyChainImpactWinnersReadDefaultsTrue(t *testing.T) {
	t.Parallel()
	const name = "ESHU_SUPPLY_CHAIN_IMPACT_WINNERS_READ"
	entry, ok := Default().Lookup(name)
	if !ok {
		t.Fatalf("%s missing from default registry", name)
	}
	if entry.Type != VarBool || entry.Default != "true" || entry.Subsystem != "api" {
		t.Fatalf("%s metadata = (%q, %q, %q), want (bool, true, api)", name, entry.Type, entry.Default, entry.Subsystem)
	}
	if strings.Contains(entry.Description, "stays on the read-time path until the selector read lands") {
		t.Fatalf("%s description still carries stale pre-#11370 explain routing text: %q", name, entry.Description)
	}
	for _, want := range []string{
		"supports_finding_id",
		"supports_image",
		"supports_selector",
		"#11370",
		"no reachable gate-on explain finding lookup reads fact_records",
		"evidence hydration still reads referenced evidence facts by id",
	} {
		if !strings.Contains(entry.Description, want) {
			t.Fatalf("%s description missing %q: %q", name, want, entry.Description)
		}
	}
}

func TestDefaultRegistryIncludesStage2B1FlagsDefaultTrue(t *testing.T) {
	t.Parallel()
	r := Default()
	for _, name := range []string{
		"ESHU_SUPPLY_CHAIN_IMPACT_ASSET_INDEX_BACKFILL_ENABLED",
		"ESHU_SUPPLY_CHAIN_IMPACT_ASSET_OWNED_EVALUATION_ENABLED",
		"ESHU_SUPPLY_CHAIN_IMPACT_VULN_INTEL_CUTOVER_ENABLED",
	} {
		entry, ok := r.Lookup(name)
		if !ok {
			t.Fatalf("%s missing from default registry", name)
		}
		if entry.Type != VarBool || entry.Default != "true" || entry.Subsystem != "reducer" {
			t.Fatalf("%s = (%q, %q, %q), want (bool, true, reducer)", name, entry.Type, entry.Default, entry.Subsystem)
		}
		if findings := r.Validate(map[string]string{name: "false"}, true); len(findings) != 0 {
			t.Fatalf("Validate(%s=false) = %+v, want explicit false opt-out accepted", name, findings)
		}
	}
}

func TestDefaultRegistryRetiresCoreAPIHTTPDisabled(t *testing.T) {
	t.Parallel()
	const name = "ESHU_CORE_API_HTTP_DISABLED"
	if entry, ok := Default().Lookup(name); ok {
		t.Fatalf("%s still registered (%+v); the core-api binary was retired by the Wave 2 pure-Go excision", name, entry)
	}
}

func TestDefaultRegistryMCPSatelliteRefPin(t *testing.T) {
	t.Parallel()
	const name = "ESHU_MCP_REF"
	r := Default()
	entry, ok := r.Lookup(name)
	if !ok {
		t.Fatalf("%s missing from default registry", name)
	}
	if entry.Type != VarString || entry.Subsystem != "mcp" || entry.Default != "v0.3.1" {
		t.Fatalf("%s metadata = (%q, %q, %q), want (string, mcp, v0.3.1)", name, entry.Type, entry.Subsystem, entry.Default)
	}
	if findings := r.Validate(map[string]string{name: entry.Default}, true); len(findings) != 0 {
		t.Fatalf("Validate(%s=%q) = %+v, want none", name, entry.Default, findings)
	}
}

// TestDefaultRegistryIncludesAWSFreshnessMinInterval pins the #12470 burst
// bound: a coordinator duration that defaults to 1h.
func TestDefaultRegistryIncludesAWSFreshnessMinInterval(t *testing.T) {
	t.Parallel()
	const name = "ESHU_WORKFLOW_COORDINATOR_AWS_FRESHNESS_MIN_INTERVAL"
	entry, ok := Default().Lookup(name)
	if !ok {
		t.Fatalf("%s missing from default registry", name)
	}
	if entry.Type != VarDuration || entry.Subsystem != "coordinator" || entry.Default != "1h" {
		t.Fatalf("%s metadata = (%q, %q, %q), want (duration, coordinator, 1h)", name, entry.Type, entry.Subsystem, entry.Default)
	}
	if findings := Default().Validate(map[string]string{name: "90m"}, true); len(findings) != 0 {
		t.Fatalf("valid %s rejected: %+v", name, findings)
	}
}

func TestDefaultRegistrySecurityPostureTimeout(t *testing.T) {
	t.Parallel()
	const name = "ESHU_QUERY_SECURITY_POSTURE_TIMEOUT"
	entry, ok := Default().Lookup(name)
	if !ok {
		t.Fatalf("%s missing from default registry", name)
	}
	if entry.Type != VarDuration || entry.Default != "15s" || entry.Subsystem != "api" {
		t.Fatalf("%s metadata = (%q, %q, %q), want (duration, 15s, api)", name, entry.Type, entry.Default, entry.Subsystem)
	}
}

func TestDefaultRegistryOmitsRetiredDifferentialCaptureVars(t *testing.T) {
	t.Parallel()
	r := Default()
	for _, name := range []string{"ESHU_DIFFERENTIAL_CAPTURE", "ESHU_DIFFERENTIAL_CAPTURE_DIR"} {
		if _, ok := r.Lookup(name); ok {
			t.Fatalf("%s must not be registered after retiring differential capture", name)
		}
	}
}

func TestDefaultRegistryDescribesFactQuotaOverrideAsRuntimeEnforced(t *testing.T) {
	t.Parallel()
	const name = "ESHU_COMPONENT_QUOTA_MAX_FACTS_PER_GENERATION"
	entry, ok := Default().Lookup(name)
	if !ok {
		t.Fatalf("%s missing from default registry", name)
	}
	if entry.Type != VarInt {
		t.Fatalf("%s type = %q, want %q", name, entry.Type, VarInt)
	}
	if entry.Subsystem != "component" {
		t.Fatalf("%s subsystem = %q, want %q", name, entry.Subsystem, "component")
	}
	if strings.Contains(entry.Description, "not runtime-enforced") {
		t.Fatalf("%s description still says the override is not runtime-enforced: %q", name, entry.Description)
	}
	if !strings.Contains(entry.Description, "extension-host") && !strings.Contains(entry.Description, "emission") {
		t.Fatalf("%s description = %q, want runtime emission enforcement", name, entry.Description)
	}
}

func TestESHUAPIRefDescriptionNamesGoE2ERunner(t *testing.T) {
	t.Parallel()
	entry, ok := Default().Lookup("ESHU_API_REF")
	if !ok {
		t.Fatal("ESHU_API_REF missing from default registry")
	}
	if !strings.Contains(entry.Description, "go/tools/internal/e2e/pipeline/binaries.go") {
		t.Fatalf("ESHU_API_REF description = %q, want reference to go/tools/internal/e2e/pipeline/binaries.go", entry.Description)
	}
	if strings.Contains(entry.Description, "corpus-host-helpers.sh") {
		t.Fatalf("ESHU_API_REF description still cites retired bash helper: %q", entry.Description)
	}
}
