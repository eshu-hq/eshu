// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package facts

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/facts/contract"
	factsincident "github.com/eshu-hq/eshu/go/internal/facts/incident"
	"github.com/eshu-hq/eshu/go/internal/facts/semantic"
)

func TestGeneratedFactKindRegistryCoversCoreContracts(t *testing.T) {
	t.Parallel()

	entries := FactKindRegistry()
	if err := ValidateFactKindRegistry(entries); err != nil {
		t.Fatalf("ValidateFactKindRegistry(FactKindRegistry()) error = %v, want nil", err)
	}

	byKind := testFactKindRegistryByKind(entries)
	for _, kind := range CoreFactKinds() {
		entry, ok := byKind[kind]
		if !ok {
			t.Fatalf("FactKindRegistry() missing core kind %q", kind)
		}
		if entry.AdmissionExempt {
			// Exempt kinds carry no schema version by design; assert only the
			// non-version contract metadata and that they classify unknown.
			if entry.SchemaVersion != "" {
				t.Fatalf("admission-exempt kind %q has schema version %q, want blank", kind, entry.SchemaVersion)
			}
			if _, ok := SchemaVersion(kind); ok {
				t.Fatalf("SchemaVersion(%q) ok = true for admission-exempt kind, want false", kind)
			}
		} else {
			schemaVersion, ok := SchemaVersion(kind)
			if !ok {
				t.Fatalf("SchemaVersion(%q) ok = false, want true", kind)
			}
			if entry.SchemaVersion != schemaVersion {
				t.Fatalf("registry schema for %q = %q, want %q", kind, entry.SchemaVersion, schemaVersion)
			}
		}
		if entry.LifecycleOwner == "" || entry.ReducerDomain == "" || entry.ProjectionHook == "" || entry.AdmissionHook == "" || entry.ReadSurface == "" {
			t.Fatalf("registry entry for %q has incomplete contract metadata: %+v", kind, entry)
		}
	}
}

func TestValidateFactKindRegistryCatchesDrift(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		mutate  func([]FactKindRegistryEntry) []FactKindRegistryEntry
		wantErr string
	}{
		{
			name: "missing fact kind",
			mutate: func(entries []FactKindRegistryEntry) []FactKindRegistryEntry {
				return entries[1:]
			},
			wantErr: "missing registry entry",
		},
		{
			name: "missing schema version",
			mutate: func(entries []FactKindRegistryEntry) []FactKindRegistryEntry {
				entries[0].SchemaVersion = ""
				return entries
			},
			wantErr: "schema_version",
		},
		{
			name: "missing projection hook",
			mutate: func(entries []FactKindRegistryEntry) []FactKindRegistryEntry {
				entries[0].ProjectionHook = ""
				return entries
			},
			wantErr: "projection_hook",
		},
		{
			name: "missing admission hook",
			mutate: func(entries []FactKindRegistryEntry) []FactKindRegistryEntry {
				entries[0].AdmissionHook = ""
				return entries
			},
			wantErr: "admission_hook",
		},
		{
			name: "missing read surface",
			mutate: func(entries []FactKindRegistryEntry) []FactKindRegistryEntry {
				entries[0].ReadSurface = ""
				return entries
			},
			wantErr: "read_surface",
		},
		{
			name: "semantic fact without policy gate",
			mutate: func(entries []FactKindRegistryEntry) []FactKindRegistryEntry {
				for i := range entries {
					if entries[i].Kind == semantic.SemanticCodeHintFactKind {
						entries[i].TruthProfile = FactKindTruthOptionalSemantic
						entries[i].PolicyGate = ""
						return entries
					}
				}
				t.Fatalf("test fixture missing %q", semantic.SemanticCodeHintFactKind)
				return entries
			},
			wantErr: "policy_gate",
		},
		{
			name: "deterministic fact provider key dependence",
			mutate: func(entries []FactKindRegistryEntry) []FactKindRegistryEntry {
				for i := range entries {
					if entries[i].TruthProfile == FactKindTruthDeterministic {
						entries[i].ProviderKeyIndependent = false
						return entries
					}
				}
				t.Fatal("test fixture missing deterministic registry entry")
				return entries
			},
			wantErr: "provider_key_independent",
		},
		{
			name: "removed_in without deprecated_in",
			mutate: func(entries []FactKindRegistryEntry) []FactKindRegistryEntry {
				entries[0].RemovedIn = "2.0.0"
				entries[0].DeprecatedIn = ""
				return entries
			},
			wantErr: "removed_in",
		},
		{
			name: "non-semver deprecated_in",
			mutate: func(entries []FactKindRegistryEntry) []FactKindRegistryEntry {
				entries[0].DeprecatedIn = "next"
				return entries
			},
			wantErr: "deprecated_in",
		},
		{
			name: "non-semver removed_in",
			mutate: func(entries []FactKindRegistryEntry) []FactKindRegistryEntry {
				entries[0].DeprecatedIn = "1.2.0"
				entries[0].RemovedIn = "soon"
				return entries
			},
			wantErr: "removed_in",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			entries := tc.mutate(FactKindRegistry())
			err := ValidateFactKindRegistry(entries)
			if err == nil {
				t.Fatalf("ValidateFactKindRegistry() error = nil, want %q", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("ValidateFactKindRegistry() error = %q, want substring %q", err, tc.wantErr)
			}
		})
	}
}

func TestValidateFactKindRegistryAcceptsPreV11EntriesWithoutOptionalFields(t *testing.T) {
	t.Parallel()

	entries := FactKindRegistry()
	for i := range entries {
		entries[i].PayloadSchema = ""
		entries[i].DeprecatedIn = ""
		entries[i].RemovedIn = ""
	}
	if err := ValidateFactKindRegistry(entries); err != nil {
		t.Fatalf("ValidateFactKindRegistry() with blank v1.1 fields error = %v, want nil", err)
	}
}

func TestValidateFactKindRegistryAcceptsPopulatedV11Fields(t *testing.T) {
	t.Parallel()

	entries := FactKindRegistry()
	found := false
	for i := range entries {
		if entries[i].Kind == cloud.AWSResourceFactKind {
			entries[i].PayloadSchema = "github.com/eshu-hq/eshu-sdk/factschema/schema/aws_resource.v1.schema.json"
			entries[i].DeprecatedIn = "1.2.0"
			entries[i].RemovedIn = "2.0.0"
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("test fixture missing %q", cloud.AWSResourceFactKind)
	}
	if err := ValidateFactKindRegistry(entries); err != nil {
		t.Fatalf("ValidateFactKindRegistry() with populated v1.1 fields error = %v, want nil", err)
	}
}

func TestFactKindRegistryClassifiesSemanticFacts(t *testing.T) {
	t.Parallel()

	entry, ok := FactKindRegistryEntryFor(semantic.SemanticDocumentationObservationFactKind)
	if !ok {
		t.Fatalf("FactKindRegistryEntryFor(%q) ok = false, want true", semantic.SemanticDocumentationObservationFactKind)
	}
	if entry.TruthProfile != FactKindTruthOptionalSemantic {
		t.Fatalf("semantic truth profile = %q, want %q", entry.TruthProfile, FactKindTruthOptionalSemantic)
	}
	if entry.PolicyGate == "" {
		t.Fatalf("semantic policy gate is empty: %+v", entry)
	}
	if entry.ProviderKeyIndependent {
		t.Fatalf("semantic entry provider_key_independent = true, want false: %+v", entry)
	}
}

func TestReducerDerivedFindingGovernanceRegistry(t *testing.T) {
	t.Parallel()

	cases := []struct {
		kind          string
		readSurface   string
		payloadSchema string
	}{
		{
			kind:          "reducer_supply_chain_impact_finding",
			readSurface:   "GET /api/v0/supply-chain/impact/findings",
			payloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/reducer_supply_chain_impact_finding.v1.schema.json",
		},
		{
			kind:          "reducer_aws_cloud_runtime_drift_finding",
			readSurface:   "POST /api/v0/aws/runtime-drift/findings",
			payloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/reducer_aws_cloud_runtime_drift_finding.v1.schema.json",
		},
		{
			kind:          "reducer_multi_cloud_runtime_drift_finding",
			readSurface:   "POST /api/v0/cloud/runtime-drift/findings",
			payloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/reducer_multi_cloud_runtime_drift_finding.v1.schema.json",
		},
		{
			kind:          "reducer_package_ownership_correlation",
			readSurface:   "GET /api/v0/package-registry/correlations",
			payloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/reducer_package_ownership_correlation.v1.schema.json",
		},
		{
			kind:          "reducer_package_consumption_correlation",
			readSurface:   "GET /api/v0/package-registry/correlations",
			payloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/reducer_package_consumption_correlation.v1.schema.json",
		},
		{
			kind:          "reducer_package_publication_correlation",
			readSurface:   "GET /api/v0/package-registry/correlations",
			payloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/reducer_package_publication_correlation.v1.schema.json",
		},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.kind, func(t *testing.T) {
			t.Parallel()

			entry, ok := FactKindRegistryEntryFor(tc.kind)
			if !ok {
				t.Fatalf("FactKindRegistryEntryFor(%q) ok = false, want true", tc.kind)
			}
			if entry.AdmissionExempt {
				t.Fatalf("registry entry for %q AdmissionExempt = true, want false", tc.kind)
			}
			if got, want := entry.SchemaVersion, "1.0.0"; got != want {
				t.Fatalf("registry entry for %q SchemaVersion = %q, want %q", tc.kind, got, want)
			}
			if got := entry.PayloadSchema; got != tc.payloadSchema {
				t.Fatalf("registry entry for %q PayloadSchema = %q, want %q", tc.kind, got, tc.payloadSchema)
			}
			if got := entry.ReadSurface; got != tc.readSurface {
				t.Fatalf("registry entry for %q ReadSurface = %q, want %q", tc.kind, got, tc.readSurface)
			}
			if version, ok := SchemaVersion(tc.kind); !ok || version != "1.0.0" {
				t.Fatalf("SchemaVersion(%q) = (%q, %v), want (1.0.0, true)", tc.kind, version, ok)
			}
			if err := ValidateSchemaVersion(tc.kind, "2.0.0"); err == nil {
				t.Fatalf("ValidateSchemaVersion(%q, 2.0.0) error = nil, want unsupported major", tc.kind)
			}
		})
	}
}

func TestReducerCloudAssetResolutionRegistryIsAdmissionExempt(t *testing.T) {
	t.Parallel()

	const kind = "reducer_cloud_asset_resolution"
	entry, ok := FactKindRegistryEntryFor(kind)
	if !ok {
		t.Fatalf("FactKindRegistryEntryFor(%q) ok = false, want true", kind)
	}
	if !entry.AdmissionExempt {
		t.Fatalf("registry entry for %q AdmissionExempt = false, want true", kind)
	}
	if entry.SchemaVersion != "" {
		t.Fatalf("registry entry for %q SchemaVersion = %q, want blank", kind, entry.SchemaVersion)
	}
	if entry.PayloadSchema != "" {
		t.Fatalf("registry entry for %q PayloadSchema = %q, want blank", kind, entry.PayloadSchema)
	}
	if entry.ReadSurface != "none" {
		t.Fatalf("registry entry for %q ReadSurface = %q, want none", kind, entry.ReadSurface)
	}
	if version, ok := SchemaVersion(kind); ok {
		t.Fatalf("SchemaVersion(%q) = (%q, true), want ok=false", kind, version)
	}
	for _, candidate := range []string{"", "1.0.0", "2.0.0", "not-a-version"} {
		if got := ClassifySchemaVersion(kind, candidate); got != CompatibilityUnknownKind {
			t.Fatalf("ClassifySchemaVersion(%q, %q) = %q, want %q", kind, candidate, got, CompatibilityUnknownKind)
		}
		if err := ValidateSchemaVersion(kind, candidate); err != nil {
			t.Fatalf("ValidateSchemaVersion(%q, %q) = %v, want nil", kind, candidate, err)
		}
	}
}

func TestW1fTypedFamiliesCarryPayloadSchemas(t *testing.T) {
	t.Parallel()

	for _, kind := range append(append([]string{}, WorkItemFactKinds()...), append(factsincident.IncidentContextFactKinds(), factsincident.IncidentRoutingFactKinds()...)...) {
		kind := kind
		t.Run(kind, func(t *testing.T) {
			t.Parallel()

			entry, ok := FactKindRegistryEntryFor(kind)
			if !ok {
				t.Fatalf("FactKindRegistryEntryFor(%q) ok = false, want true", kind)
			}
			if entry.PayloadSchema == "" {
				t.Fatalf("FactKindRegistryEntryFor(%q).PayloadSchema is blank; W1f typed families must register schema refs", kind)
			}
		})
	}
}

func testFactKindRegistryByKind(entries []FactKindRegistryEntry) map[string]FactKindRegistryEntry {
	byKind := make(map[string]FactKindRegistryEntry, len(entries))
	for _, entry := range entries {
		byKind[entry.Kind] = entry
	}
	return byKind
}

func TestCloudDNSRecordKindsMaterializedInRegistry(t *testing.T) {
	t.Parallel()

	for _, kind := range []string{cloud.AWSDNSRecordFactKind, cloud.GCPDNSRecordFactKind, cloud.AzureDNSRecordFactKind, cloud.CloudflareDNSRecordFactKind} {
		entry, ok := FactKindRegistryEntryFor(kind)
		if !ok {
			t.Fatalf("FactKindRegistryEntryFor(%q) ok = false, want true", kind)
		}
		if entry.ReducerDomain != "dns_record_materialization" || entry.ProjectionHook != "dns_record_materialization" || entry.ReadSurface != "GET /api/v0/cloud/dns-records" {
			t.Fatalf("FactKindRegistryEntryFor(%q) = %+v, want dns_record_materialization / GET /api/v0/cloud/dns-records", kind, entry)
		}
		if entry.PayloadSchema == "" {
			t.Fatalf("FactKindRegistryEntryFor(%q).PayloadSchema is blank", kind)
		}
	}
}

func TestKubernetesLiveObjectKindsRegisteredInRegistry(t *testing.T) {
	t.Parallel()

	podEntry, ok := FactKindRegistryEntryFor(cloud.KubernetesPodTemplateFactKind)
	if !ok {
		t.Fatalf("FactKindRegistryEntryFor(%q) ok = false, want true", cloud.KubernetesPodTemplateFactKind)
	}
	if podEntry.SchemaVersion != "1.4.0" {
		t.Fatalf("pod_template SchemaVersion = %q, want 1.4.0", podEntry.SchemaVersion)
	}
	for _, kind := range []string{
		cloud.KubernetesServiceFactKind,
		cloud.KubernetesIngressFactKind,
		cloud.KubernetesNodeFactKind,
		cloud.KubernetesPersistentVolumeClaimFactKind,
		cloud.KubernetesPersistentVolumeFactKind,
		cloud.KubernetesConfigMapMetadataFactKind,
		cloud.KubernetesSecretMetadataFactKind,
		cloud.KubernetesNetworkPolicyFactKind,
		cloud.KubernetesHPAFactKind,
		cloud.KubernetesPDBFactKind,
		cloud.KubernetesExternalSecretFactKind,
		cloud.KubernetesGatewayRouteFactKind,
		cloud.KubernetesGitOpsApplicationFactKind,
		cloud.KubernetesPlatformResourceFactKind,
	} {
		entry, ok := FactKindRegistryEntryFor(kind)
		if !ok {
			t.Fatalf("FactKindRegistryEntryFor(%q) ok = false, want true", kind)
		}
		if entry.SchemaVersion != "1.0.0" {
			t.Fatalf("FactKindRegistryEntryFor(%q).SchemaVersion = %q, want 1.0.0", kind, entry.SchemaVersion)
		}
		if entry.PayloadSchema == "" {
			t.Fatalf("FactKindRegistryEntryFor(%q).PayloadSchema is blank", kind)
		}
	}
}

func TestEC2InstancePostureRegisteredWithPayloadSchema(t *testing.T) {
	t.Parallel()

	entry, ok := FactKindRegistryEntryFor(cloud.EC2InstancePostureFactKind)
	if !ok {
		t.Fatalf("FactKindRegistryEntryFor(%q) ok = false, want true", cloud.EC2InstancePostureFactKind)
	}
	const wantSchema = "github.com/eshu-hq/eshu-sdk/factschema/schema/ec2_instance_posture.v1.schema.json"
	if entry.PayloadSchema != wantSchema {
		t.Fatalf("FactKindRegistryEntryFor(%q).PayloadSchema = %q, want %q", cloud.EC2InstancePostureFactKind, entry.PayloadSchema, wantSchema)
	}
}

func TestUntypedFamilyDeclarationsCarryPayloadSchemaDisposition(t *testing.T) {
	t.Parallel()

	checks := []struct {
		family contract.Family
		kinds  []string
		want   contract.PayloadSchemaDisposition
	}{
		{
			family: CICDRunFamilyDeclaration,
			kinds:  []string{"ci.job", "ci.pipeline_definition", "ci.warning"},
			want:   contract.PayloadSchemaPendingSDKBump,
		},
		{
			family: ServiceCatalogFamilyDeclaration,
			kinds: []string{
				"service_catalog.api_link",
				"service_catalog.dependency",
				"service_catalog.scorecard_definition",
				"service_catalog.scorecard_result",
				"service_catalog.warning",
			},
			want: contract.PayloadSchemaPendingSDKBump,
		},
		{
			family: ReducerInternalFamilyDeclaration,
			kinds:  []string{"reducer_cloud_asset_resolution"},
			want:   contract.PayloadSchemaInternalExempt,
		},
	}
	for _, tc := range checks {
		byKind := make(map[string]contract.Kind, len(tc.family.Kinds))
		for _, k := range tc.family.Kinds {
			byKind[k.Kind] = k
		}
		for _, name := range tc.kinds {
			got, ok := byKind[name]
			if !ok {
				t.Fatalf("%s missing kind %q", tc.family.ID, name)
			}
			if got.PayloadSchema != "" {
				t.Fatalf("%s kind %q unexpectedly sets PayloadSchema=%q", tc.family.ID, name, got.PayloadSchema)
			}
			if got.PayloadSchemaDisposition != tc.want || strings.TrimSpace(got.PayloadSchemaReason) == "" {
				t.Fatalf("%s kind %q disposition=%q reason=%q, want %q with non-empty reason", tc.family.ID, name, got.PayloadSchemaDisposition, got.PayloadSchemaReason, tc.want)
			}
		}
	}
}
