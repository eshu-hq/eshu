// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package facts

import (
	"errors"
	"strings"
	"testing"
)

func TestDomainFamilyConstantsMatchADRContract(t *testing.T) {
	t.Parallel()

	want := map[DomainFamily]string{
		DomainFamilyCode:              "code",
		DomainFamilyDocumentation:     "documentation",
		DomainFamilyCloudInfra:        "cloud_infra",
		DomainFamilyIdentitySecrets:   "identity_secrets",
		DomainFamilyKubernetesRuntime: "kubernetes_runtime",
		DomainFamilySupplyChain:       "supply_chain",
		DomainFamilyOperations:        "operations",
		DomainFamilyReducerDerived:    "reducer_derived",
	}
	if len(want) != 8 {
		t.Fatalf("expected 8 domain families, got %d", len(want))
	}
	for constant, expected := range want {
		if string(constant) != expected {
			t.Fatalf("DomainFamily constant = %q, want %q", constant, expected)
		}
	}
}

func TestDomainFamilyCoversEveryRegisteredFactKind(t *testing.T) {
	t.Parallel()

	validFamilies := map[string]struct{}{
		string(DomainFamilyCode):              {},
		string(DomainFamilyDocumentation):     {},
		string(DomainFamilyCloudInfra):        {},
		string(DomainFamilyIdentitySecrets):   {},
		string(DomainFamilyKubernetesRuntime): {},
		string(DomainFamilySupplyChain):       {},
		string(DomainFamilyOperations):        {},
		string(DomainFamilyReducerDerived):    {},
	}

	entries := FactKindRegistry()
	if len(entries) == 0 {
		t.Fatal("FactKindRegistry() returned zero entries")
	}

	seen := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		seen[entry.Kind] = struct{}{}
		first, err := DomainFamilyForFactKind(entry.Kind)
		if err != nil {
			t.Fatalf("DomainFamilyForFactKind(%q) error = %v, want nil", entry.Kind, err)
		}
		if _, ok := validFamilies[first]; !ok {
			t.Fatalf("DomainFamilyForFactKind(%q) = %q, not one of the 8 valid families", entry.Kind, first)
		}
		second, err := DomainFamilyForFactKind(entry.Kind)
		if err != nil {
			t.Fatalf("second DomainFamilyForFactKind(%q) error = %v, want nil", entry.Kind, err)
		}
		if first != second {
			t.Fatalf("DomainFamilyForFactKind(%q) not deterministic: %q != %q", entry.Kind, first, second)
		}
	}

	for _, coreKind := range CoreFactKinds() {
		if _, ok := seen[coreKind]; !ok {
			t.Fatalf("CoreFactKinds() entry %q missing from FactKindRegistry()", coreKind)
		}
	}
}

func TestDomainFamilyLegacyKinds(t *testing.T) {
	t.Parallel()

	cases := []struct {
		kind string
		want DomainFamily
	}{
		// Legacy git/code/parser kinds
		{kind: "fileFact", want: DomainFamilyCode},
		{kind: "repositoryFact", want: DomainFamilyCode},
		{kind: "content_entityFact", want: DomainFamilyCode},
		{kind: "content", want: DomainFamilyCode},
		{kind: "content_entity", want: DomainFamilyCode},
		{kind: "parsed_file_data", want: DomainFamilyCode},
		{kind: "shared_followup", want: DomainFamilyCode},
		{kind: "code_dataflow_scanned", want: DomainFamilyCode},
		{kind: "code_dataflow_function", want: DomainFamilyCode},
		{kind: "code_function_summary", want: DomainFamilyCode},
		{kind: "code_function_source", want: DomainFamilyCode},
		{kind: "code_taint_evidence", want: DomainFamilyCode},
		{kind: "code_interproc_evidence", want: DomainFamilyCode},

		// Legacy crossplane kinds documented in ADR #11944
		{kind: "crossplane_xrd", want: DomainFamilyCloudInfra},
		{kind: "crossplane_xrds", want: DomainFamilyCloudInfra},
		{kind: "crossplane_composition", want: DomainFamilyCloudInfra},
		{kind: "crossplane_compositions", want: DomainFamilyCloudInfra},
		{kind: "crossplane_claim", want: DomainFamilyCloudInfra},
		{kind: "crossplane_claims", want: DomainFamilyCloudInfra},
		{kind: "crossplane_resource", want: DomainFamilyCloudInfra},

		// Extracted satellite collector-aws-cloud.* kinds (2026-12-15 live census)
		{kind: "collector-aws-cloud.record", want: DomainFamilyCloudInfra},
		{kind: "collector-aws-cloud.snapshot", want: DomainFamilyCloudInfra},
		{kind: "collector-aws-cloud.warning", want: DomainFamilyCloudInfra},

		// Unregistered reducer-derived kinds emitted directly by reducers
		{kind: "reducer_eshu_search_document", want: DomainFamilyReducerDerived},
		{kind: "reducer_cloud_resource_identity", want: DomainFamilyReducerDerived},
		{kind: "reducer_container_image_identity", want: DomainFamilyReducerDerived},
		{kind: "reducer_workload_identity", want: DomainFamilyReducerDerived},
		{kind: "reducer_ci_cd_run_correlation", want: DomainFamilyReducerDerived},
		{kind: "reducer_sbom_attestation_attachment", want: DomainFamilyReducerDerived},
		{kind: "reducer_platform_materialization", want: DomainFamilyReducerDerived},
		{kind: "reducer_service_catalog_correlation", want: DomainFamilyReducerDerived},
		{kind: "reducer_incident_repository_correlation", want: DomainFamilyReducerDerived},
		{kind: "reducer_kubernetes_correlation", want: DomainFamilyReducerDerived},
		{kind: "reducer_observability_coverage_correlation", want: DomainFamilyReducerDerived},
		{kind: "reducer_security_alert_reconciliation", want: DomainFamilyReducerDerived},
		{kind: "reducer_secrets_iam_identity_trust_chain", want: DomainFamilyReducerDerived},
		{kind: "reducer_secrets_iam_privilege_posture_observation", want: DomainFamilyReducerDerived},
		{kind: "reducer_secrets_iam_secret_access_path", want: DomainFamilyReducerDerived},
		{kind: "reducer_secrets_iam_posture_gap", want: DomainFamilyReducerDerived},
		{kind: "reducer_secrets_iam_vault_cloud_bridge", want: DomainFamilyReducerDerived},
		{kind: "reducer_file_reachability_digest", want: DomainFamilyReducerDerived},
	}

	for _, tc := range cases {
		t.Run(tc.kind, func(t *testing.T) {
			t.Parallel()
			got, err := DomainFamilyForFactKind(tc.kind)
			if err != nil {
				t.Fatalf("DomainFamilyForFactKind(%q) error = %v, want nil", tc.kind, err)
			}
			if got != string(tc.want) {
				t.Fatalf("DomainFamilyForFactKind(%q) = %q, want %q", tc.kind, got, tc.want)
			}
		})
	}
}

func TestDomainFamilyBoundaryDisambiguations(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		kind string
		want DomainFamily
	}{
		// IAM vs non-IAM AWS/GCP/Azure/S3/K8s boundaries
		{name: "aws iam permission goes to identity_secrets", kind: "aws_iam_permission", want: DomainFamilyIdentitySecrets},
		{name: "aws iam principal goes to identity_secrets", kind: "aws_iam_principal", want: DomainFamilyIdentitySecrets},
		{name: "aws iam access analyzer goes to identity_secrets", kind: "aws_iam_access_analyzer_finding", want: DomainFamilyIdentitySecrets},
		{name: "aws resource policy permission goes to cloud_infra", kind: "aws_resource_policy_permission", want: DomainFamilyCloudInfra},
		{name: "aws resource goes to cloud_infra", kind: "aws_resource", want: DomainFamilyCloudInfra},
		{name: "gcp iam policy observation goes to identity_secrets", kind: "gcp_iam_policy_observation", want: DomainFamilyIdentitySecrets},
		{name: "gcp iam principal goes to identity_secrets", kind: "gcp_iam_principal", want: DomainFamilyIdentitySecrets},
		{name: "gcp cloud resource goes to cloud_infra", kind: "gcp_cloud_resource", want: DomainFamilyCloudInfra},
		{name: "azure identity observation goes to cloud_infra", kind: "azure_identity_observation", want: DomainFamilyCloudInfra},
		{name: "s3 external principal grant goes to identity_secrets", kind: "s3_external_principal_grant", want: DomainFamilyIdentitySecrets},
		{name: "s3 bucket posture goes to cloud_infra", kind: "s3_bucket_posture", want: DomainFamilyCloudInfra},
		{name: "ec2 posture goes to cloud_infra", kind: "ec2_instance_posture", want: DomainFamilyCloudInfra},
		{name: "rds posture goes to cloud_infra", kind: "rds_instance_posture", want: DomainFamilyCloudInfra},
		{name: "eks irsa annotation goes to identity_secrets", kind: "eks_irsa_annotation", want: DomainFamilyIdentitySecrets},
		{name: "eks pod identity association goes to identity_secrets", kind: "eks_pod_identity_association", want: DomainFamilyIdentitySecrets},
		{name: "k8s rbac role goes to identity_secrets", kind: "k8s_rbac_role", want: DomainFamilyIdentitySecrets},
		{name: "kubernetes live pod template goes to kubernetes_runtime", kind: "kubernetes_live.pod_template", want: DomainFamilyKubernetesRuntime},
		{name: "vault auth role goes to identity_secrets", kind: "vault_auth_role", want: DomainFamilyIdentitySecrets},
		{name: "secrets iam coverage warning goes to identity_secrets", kind: "secrets_iam_coverage_warning", want: DomainFamilyIdentitySecrets},
		{name: "cloudflare zone goes to cloud_infra", kind: "cloudflare_zone", want: DomainFamilyCloudInfra},
		{name: "cloud security finding goes to cloud_infra", kind: "cloud_security_finding", want: DomainFamilyCloudInfra},
		{name: "aws cloudtrail activity summary goes to cloud_infra", kind: "aws_cloudtrail_activity_summary", want: DomainFamilyCloudInfra},
		{name: "terraform state resource goes to cloud_infra", kind: "terraform_state_resource", want: DomainFamilyCloudInfra},

		// Documentation vs code vs semantic boundaries
		{name: "documentation document goes to documentation", kind: "documentation_document", want: DomainFamilyDocumentation},
		{name: "semantic documentation observation goes to documentation", kind: "semantic.documentation_observation", want: DomainFamilyDocumentation},
		{name: "semantic code hint goes to code", kind: "semantic.code_hint", want: DomainFamilyCode},
		{name: "file goes to code", kind: "file", want: DomainFamilyCode},
		{name: "repository goes to code", kind: "repository", want: DomainFamilyCode},
		{name: "codeowners goes to code", kind: "codeowners.ownership", want: DomainFamilyCode},
		{name: "config key divergence goes to code", kind: "config_key_divergence", want: DomainFamilyCode},
		{name: "ref overlay goes to code", kind: "ref_overlay.branch_observation", want: DomainFamilyCode},
		{name: "submodule pin goes to code", kind: "submodule.pin", want: DomainFamilyCode},
		{name: "runtime declaration goes to code", kind: "runtime_declaration.version", want: DomainFamilyCode},

		// Kubernetes runtime vs supply chain vs operations vs reducer_derived
		{name: "oci registry manifest goes to kubernetes_runtime", kind: "oci_registry.image_manifest", want: DomainFamilyKubernetesRuntime},
		{name: "ci run goes to kubernetes_runtime", kind: "ci.run", want: DomainFamilyKubernetesRuntime},
		{name: "vulnerability cve goes to supply_chain", kind: "vulnerability.cve", want: DomainFamilySupplyChain},
		{name: "sbom document goes to supply_chain", kind: "sbom.document", want: DomainFamilySupplyChain},
		{name: "attestation statement goes to supply_chain", kind: "attestation.statement", want: DomainFamilySupplyChain},
		{name: "package registry package goes to supply_chain", kind: "package_registry.package", want: DomainFamilySupplyChain},
		{name: "scanner worker analysis goes to supply_chain", kind: "scanner_worker.analysis", want: DomainFamilySupplyChain},
		{name: "security alert repository alert goes to supply_chain", kind: "security_alert.repository_alert", want: DomainFamilySupplyChain},
		{name: "security alert scanning coverage goes to supply_chain", kind: "security_alert.scanning_coverage", want: DomainFamilySupplyChain},
		{name: "incident record goes to operations", kind: "incident.record", want: DomainFamilyOperations},
		{name: "incident routing resource goes to operations", kind: "incident_routing.applied_pagerduty_resource", want: DomainFamilyOperations},
		{name: "change record goes to operations", kind: "change.record", want: DomainFamilyOperations},
		{name: "work item record goes to operations", kind: "work_item.record", want: DomainFamilyOperations},
		{name: "observability active alert goes to operations", kind: "observability.active_alert", want: DomainFamilyOperations},
		{name: "service catalog entity goes to operations", kind: "service_catalog.entity", want: DomainFamilyOperations},
		{name: "reducer supply chain finding goes to reducer_derived", kind: "reducer_supply_chain_impact_finding", want: DomainFamilyReducerDerived},
		{name: "reducer cloud asset resolution goes to reducer_derived", kind: "reducer_cloud_asset_resolution", want: DomainFamilyReducerDerived},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := DomainFamilyForFactKind(tc.kind)
			if err != nil {
				t.Fatalf("DomainFamilyForFactKind(%q) error = %v, want nil", tc.kind, err)
			}
			if got != string(tc.want) {
				t.Fatalf("DomainFamilyForFactKind(%q) = %q, want %q", tc.kind, got, tc.want)
			}
		})
	}
}

// TestDomainFamilyASCIIOnlyTrimParity pins the Go/SQL trim contract shared
// with migration 506's fact_domain_family(TEXT): only the six ASCII
// whitespace bytes (' ', '\t', '\n', '\r', '\f', '\v') are trimmed, matching
// SQL btrim(kind, E' \t\n\r\f\v'). Wider Unicode spaces (U+0085 NEL,
// U+00A0 NBSP, U+2003 EM SPACE) are NOT trimmed, so a kind wrapped in them
// fails closed instead of mapping. strings.TrimSpace would trim those too,
// silently diverging from SQL on such inputs.
func TestDomainFamilyASCIIOnlyTrimParity(t *testing.T) {
	t.Parallel()

	asciiWrapped := []struct {
		name string
		kind string
		want DomainFamily
	}{
		{"spaces", "  file  ", DomainFamilyCode},
		{"tab", "\tshared_followup\t", DomainFamilyCode},
		{"newline", "\nrepository\n", DomainFamilyCode},
		{"carriage return", "\rcontent\r", DomainFamilyCode},
		{"form feed", "\fcontent_entity\f", DomainFamilyCode},
		{"vertical tab", "\vparsed_file_data\v", DomainFamilyCode},
		{"mixed ascii", " \t\n\r\f\vci.run \t\n\r\f\v", DomainFamilyKubernetesRuntime},
	}
	for _, tc := range asciiWrapped {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := DomainFamilyForFactKind(tc.kind)
			if err != nil {
				t.Fatalf("DomainFamilyForFactKind(%q) error = %v, want nil", tc.kind, err)
			}
			if got != string(tc.want) {
				t.Fatalf("DomainFamilyForFactKind(%q) = %q, want %q", tc.kind, got, tc.want)
			}
		})
	}

	unicodeWrapped := []string{
		"\u0085file\u0085",
		"\u00a0file\u00a0",
		"\u2003file\u2003",
		"\u00a0file",
		"file\u00a0",
	}
	for _, kind := range unicodeWrapped {
		t.Run("unicode space "+kind, func(t *testing.T) {
			t.Parallel()
			got, err := DomainFamilyForFactKind(kind)
			if err == nil {
				t.Fatalf("DomainFamilyForFactKind(%q) = (%q, nil), want fail-closed error", kind, got)
			}
			if got != "" {
				t.Fatalf("DomainFamilyForFactKind(%q) returned non-empty family %q on error", kind, got)
			}
			if !errors.Is(err, ErrUnknownFactDomainFamily) {
				t.Fatalf("DomainFamilyForFactKind(%q) error = %v, want errors.Is(ErrUnknownFactDomainFamily)", kind, err)
			}
		})
	}
}

// TestAllFactKindDomainFamiliesReturnsIsolatedCopy pins that the accessor
// exposes the full closed map for dynamic parity checks (live PG18 proof,
// writer binding) while never aliasing the mutable package map: mutating or
// deleting through the returned map must not change a later call.
func TestAllFactKindDomainFamiliesReturnsIsolatedCopy(t *testing.T) {
	t.Parallel()

	first := AllFactKindDomainFamilies()
	if len(first) == 0 {
		t.Fatal("AllFactKindDomainFamilies() returned zero entries")
	}
	for _, entry := range FactKindRegistry() {
		if _, ok := first[entry.Kind]; !ok {
			t.Fatalf("AllFactKindDomainFamilies() missing registered kind %q", entry.Kind)
		}
	}
	for kind, want := range first {
		got, err := DomainFamilyForFactKind(kind)
		if err != nil {
			t.Fatalf("DomainFamilyForFactKind(%q) error = %v, want nil", kind, err)
		}
		if got != string(want) {
			t.Fatalf("AllFactKindDomainFamilies()[%q] = %q, DomainFamilyForFactKind = %q", kind, want, got)
		}
	}

	for kind := range first {
		delete(first, kind)
	}
	second := AllFactKindDomainFamilies()
	if len(second) == 0 {
		t.Fatal("AllFactKindDomainFamilies() lost entries after the caller deleted from a prior return")
	}
	if len(second) != len(factKindDomainFamilies) {
		t.Fatalf("AllFactKindDomainFamilies() len = %d, want %d", len(second), len(factKindDomainFamilies))
	}
}

func TestDomainFamilyFailClosedOnUnknownAndBlankKinds(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		kind string
	}{
		{name: "empty string", kind: ""},
		{name: "spaces only", kind: "   "},
		{name: "tabs and newlines", kind: "\t\n"},
		{name: "unknown kind", kind: "unknown_fact_kind"},
		{name: "unregistered aws prefix", kind: "aws_unknown_unregistered"},
		{name: "unregistered code prefix", kind: "code_unknown_unregistered"},
		{name: "unregistered reducer prefix", kind: "reducer_unknown_unregistered"},
		{name: "bare crossplane prefix", kind: "crossplane_"},
		{name: "unmapped collector-aws-cloud suffix", kind: "collector-aws-cloud.unknown"},
		{name: "unmapped synthetic kind", kind: "unmapped.synthetic_kind"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := DomainFamilyForFactKind(tc.kind)
			if err == nil {
				t.Fatalf("DomainFamilyForFactKind(%q) = (%q, nil), want error", tc.kind, got)
			}
			if got != "" {
				t.Fatalf("DomainFamilyForFactKind(%q) returned non-empty family %q on error", tc.kind, got)
			}
			if !errors.Is(err, ErrUnknownFactDomainFamily) {
				t.Fatalf("DomainFamilyForFactKind(%q) error = %v, want errors.Is(ErrUnknownFactDomainFamily)", tc.kind, err)
			}
		})
	}
}

// expectedDomainFamilyByADRRule independently derives the expected family from
// the prefix and singleton ownership rules in
// docs/internal/design/11944-fact-records-list-partitioning.md so any single
// misclassified entry in factKindDomainFamilies fails tests (kills mutant M2).
func expectedDomainFamilyByADRRule(kind string) (DomainFamily, bool) {
	switch {
	case strings.HasPrefix(kind, "reducer_"):
		return DomainFamilyReducerDerived, true
	case strings.HasPrefix(kind, "documentation_"), kind == "semantic.documentation_observation":
		return DomainFamilyDocumentation, true
	case strings.HasPrefix(kind, "aws_iam_"),
		strings.HasPrefix(kind, "gcp_iam_"),
		strings.HasPrefix(kind, "k8s_"),
		strings.HasPrefix(kind, "secrets_iam_"),
		strings.HasPrefix(kind, "vault_"),
		kind == "eks_irsa_annotation",
		kind == "eks_pod_identity_association",
		kind == "s3_external_principal_grant":
		return DomainFamilyIdentitySecrets, true
	case strings.HasPrefix(kind, "kubernetes_live."),
		strings.HasPrefix(kind, "oci_registry."),
		strings.HasPrefix(kind, "ci."):
		return DomainFamilyKubernetesRuntime, true
	case strings.HasPrefix(kind, "vulnerability."),
		strings.HasPrefix(kind, "sbom."),
		strings.HasPrefix(kind, "attestation."),
		strings.HasPrefix(kind, "package_registry."),
		strings.HasPrefix(kind, "scanner_worker."),
		strings.HasPrefix(kind, "security_alert."):
		return DomainFamilySupplyChain, true
	case strings.HasPrefix(kind, "incident."),
		strings.HasPrefix(kind, "incident_routing."),
		strings.HasPrefix(kind, "change."),
		strings.HasPrefix(kind, "work_item."),
		strings.HasPrefix(kind, "observability."),
		strings.HasPrefix(kind, "service_catalog."):
		return DomainFamilyOperations, true
	case strings.HasPrefix(kind, "cloud."),
		strings.HasPrefix(kind, "aws_"),
		strings.HasPrefix(kind, "azure_"),
		strings.HasPrefix(kind, "gcp_"),
		strings.HasPrefix(kind, "cloud_"),
		strings.HasPrefix(kind, "cloudflare_"),
		strings.HasPrefix(kind, "terraform_state_"),
		strings.HasPrefix(kind, "crossplane_"),
		kind == "ec2_instance_posture",
		kind == "rds_instance_posture",
		kind == "s3_bucket_posture",
		kind == "collector-aws-cloud.record",
		kind == "collector-aws-cloud.snapshot",
		kind == "collector-aws-cloud.warning":
		return DomainFamilyCloudInfra, true
	case strings.HasPrefix(kind, "codeowners."),
		strings.HasPrefix(kind, "ref_overlay."),
		strings.HasPrefix(kind, "submodule."),
		strings.HasPrefix(kind, "runtime_declaration."),
		strings.HasPrefix(kind, "code_"),
		kind == "repository",
		kind == "repositoryFact",
		kind == "file",
		kind == "fileFact",
		kind == "content",
		kind == "content_entity",
		kind == "content_entityFact",
		kind == "parsed_file_data",
		kind == "shared_followup",
		kind == "config_key_divergence",
		kind == "semantic.code_hint":
		return DomainFamilyCode, true
	default:
		return "", false
	}
}

func TestDomainFamilyMatchesADRRulesForEveryRegisteredAndMappedKind(t *testing.T) {
	t.Parallel()

	for _, entry := range FactKindRegistry() {
		want, ok := expectedDomainFamilyByADRRule(entry.Kind)
		if !ok {
			t.Fatalf("ADR rule oracle has no rule for registered kind %q", entry.Kind)
		}
		got, err := DomainFamilyForFactKind(entry.Kind)
		if err != nil {
			t.Fatalf("DomainFamilyForFactKind(%q) error = %v, want nil", entry.Kind, err)
		}
		if got != string(want) {
			t.Fatalf("DomainFamilyForFactKind(%q) = %q, want %q per ADR rule", entry.Kind, got, want)
		}
	}

	for kind, mapped := range factKindDomainFamilies {
		want, ok := expectedDomainFamilyByADRRule(kind)
		if !ok {
			t.Fatalf("ADR rule oracle has no rule for mapped kind %q", kind)
		}
		if mapped != want {
			t.Fatalf("factKindDomainFamilies[%q] = %q, want %q per ADR rule", kind, mapped, want)
		}
	}
}
