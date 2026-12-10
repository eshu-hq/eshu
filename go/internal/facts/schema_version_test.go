// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package facts

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/facts/docs"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
)

func TestIsCanonicalSchemaVersion(t *testing.T) {
	t.Parallel()

	cases := []struct {
		version string
		want    bool
	}{
		{"1.0.0", true},
		{"1.1.0", true},
		{"2.0.0", true},
		{"10.20.30", true},
		{"", false},
		{" 1.0.0 ", false}, // surrounding whitespace is not canonical
		{"1", false},
		{"1.0", false},
		{"v1.0.0", false}, // the registered form carries no leading v
		{"next", false},
		{"1.0.0-rc1", false},
		{"1.0.0+build", false},
		{"01.0.0", false},
	}
	for _, tc := range cases {
		if got := IsCanonicalSchemaVersion(tc.version); got != tc.want {
			t.Errorf("IsCanonicalSchemaVersion(%q) = %v, want %v", tc.version, got, tc.want)
		}
	}
}

func TestEveryCoreFactKindHasRegisteredSchemaVersion(t *testing.T) {
	t.Parallel()

	for _, kind := range CoreFactKinds() {
		if entry, ok := FactKindRegistryEntryFor(kind); ok && entry.AdmissionExempt {
			// Admission-exempt kinds are registered for their contract
			// metadata only and intentionally carry no schema version.
			continue
		}
		version, ok := SchemaVersion(kind)
		if !ok {
			t.Fatalf("core fact kind %q has no registered schema version; add its family to schemaVersionFamilies", kind)
		}
		if !schemaSemverPattern.MatchString(version) {
			t.Fatalf("core fact kind %q registered version %q is not semantic version", kind, version)
		}
	}
}

func TestDocumentationFamilySchemaVersions(t *testing.T) {
	t.Parallel()

	if got, _ := SchemaVersion(docs.SectionFactKind); got != docs.SectionFactSchemaVersion {
		t.Fatalf("SchemaVersion(documentation_section) = %q, want %q", got, docs.SectionFactSchemaVersion)
	}
	if got, _ := SchemaVersion(docs.SourceFactKind); got != docs.FactSchemaVersion {
		t.Fatalf("SchemaVersion(documentation_source) = %q, want %q", got, docs.FactSchemaVersion)
	}
	// A core documentation kind on an unsupported major must be rejected, not
	// treated as unknown_kind.
	if got := ClassifySchemaVersion(docs.SectionFactKind, "9.0.0"); got != CompatibilityUnsupportedMajor {
		t.Fatalf("ClassifySchemaVersion(documentation_section, 9.0.0) = %q, want %q", got, CompatibilityUnsupportedMajor)
	}
	if err := ValidateSchemaVersion(docs.SectionFactKind, "9.0.0"); err == nil {
		t.Fatal("ValidateSchemaVersion(documentation_section, 9.0.0) error = nil, want unsupported")
	}
}

// BenchmarkValidateSchemaVersion measures the per-fact admission cost on the
// projection hot path: one O(1) registry lookup plus, for an owned kind, a
// canonical-version check and semver compare.
func BenchmarkValidateSchemaVersion(b *testing.B) {
	kind := cloud.TerraformStateFactKinds()[0]
	version, _ := SchemaVersion(kind)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := ValidateSchemaVersion(kind, version); err != nil {
			b.Fatalf("ValidateSchemaVersion error = %v, want nil", err)
		}
	}
}

// BenchmarkSchemaVersionLookup measures the registry lookup for a fact kind that
// core does not own (the pass-through path for out-of-tree component facts).
func BenchmarkSchemaVersionLookup(b *testing.B) {
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = SchemaVersion("dev.example.not_a_core_kind")
	}
}

func TestSchemaVersionDispatchesToFamilies(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		factKind string
	}{
		{"terraform state", cloud.TerraformStateFactKinds()[0]},
		{"oci registry", chain.OCIRegistryFactKinds()[0]},
		{"aws", cloud.AWSFactKinds()[0]},
		{"observability", ObservabilityFactKinds()[0]},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, ok := SchemaVersion(tc.factKind)
			if !ok {
				t.Fatalf("SchemaVersion(%q) ok = false, want true", tc.factKind)
			}
			if got == "" {
				t.Fatalf("SchemaVersion(%q) = empty, want a version", tc.factKind)
			}
		})
	}
}

func TestSchemaVersionUnknownKind(t *testing.T) {
	t.Parallel()

	if _, ok := SchemaVersion("dev.example.not_a_core_kind"); ok {
		t.Fatal("SchemaVersion(unknown) ok = true, want false")
	}
}

func TestSchemaVersionRegistryCoversEveryVersionedFamily(t *testing.T) {
	t.Parallel()

	registry := SupportedSchemaVersions()
	if len(registry) == 0 {
		t.Fatal("SupportedSchemaVersions() is empty")
	}
	// Every kind in the registry must round-trip through SchemaVersion and have
	// a non-empty semantic version. This is the drift guard: a new family with a
	// schema version must register here.
	for kind, version := range registry {
		got, ok := SchemaVersion(kind)
		if !ok || got != version {
			t.Fatalf("SchemaVersion(%q) = (%q, %v), want (%q, true)", kind, got, ok, version)
		}
		if !schemaSemverPattern.MatchString(version) {
			t.Fatalf("registry version for %q = %q, want semantic version", kind, version)
		}
	}
}

func TestClassifySchemaVersion(t *testing.T) {
	t.Parallel()

	// Anchor on a real core fact kind and its registered version so the
	// old / current / unsupported-future regression uses production data.
	factKind := cloud.TerraformStateFactKinds()[0]
	current, ok := SchemaVersion(factKind)
	if !ok {
		t.Fatalf("SchemaVersion(%q) ok = false, want true", factKind)
	}
	if current != "1.0.0" {
		t.Fatalf("anchor version for %q = %q, want 1.0.0 (update the regression anchor)", factKind, current)
	}

	cases := []struct {
		name      string
		factKind  string
		candidate string
		want      Compatibility
	}{
		{"current is supported", factKind, "1.0.0", CompatibilitySupported},
		{"older major is unsupported", factKind, "0.9.0", CompatibilityUnsupportedMajor},
		{"future major is unsupported", factKind, "2.0.0", CompatibilityUnsupportedMajor},
		{"future minor not yet supported", factKind, "1.1.0", CompatibilityUnsupportedMinor},
		{"future patch not yet supported", factKind, "1.0.1", CompatibilityUnsupportedMinor},
		{"unknown kind", "dev.example.unknown", "1.0.0", CompatibilityUnknownKind},
		{"blank version fails closed as major", factKind, "", CompatibilityUnsupportedMajor},
		{"non-semver version fails closed as major", factKind, "v1", CompatibilityUnsupportedMajor},
		// documentation_section is the one core family registered above 1.0.0
		// (1.1.0), so it exercises the older-same-major backward-compatible path
		// against real data: an older same-major version is supported, and a
		// version ahead of the supported one is not yet authoritative.
		{"older same-major is supported", docs.SectionFactKind, "1.0.0", CompatibilitySupported},
		{"future minor above supported is not authoritative", docs.SectionFactKind, "1.2.0", CompatibilityUnsupportedMinor},
		{"different major is unsupported", docs.SectionFactKind, "2.0.0", CompatibilityUnsupportedMajor},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := ClassifySchemaVersion(tc.factKind, tc.candidate); got != tc.want {
				t.Fatalf("ClassifySchemaVersion(%q, %q) = %q, want %q", tc.factKind, tc.candidate, got, tc.want)
			}
		})
	}
}

func TestValidateSchemaVersion(t *testing.T) {
	t.Parallel()

	factKind := cloud.TerraformStateFactKinds()[0]
	if err := ValidateSchemaVersion(factKind, "1.0.0"); err != nil {
		t.Fatalf("ValidateSchemaVersion(current) error = %v, want nil", err)
	}
	if err := ValidateSchemaVersion(factKind, "2.0.0"); err == nil {
		t.Fatal("ValidateSchemaVersion(future major) error = nil, want unsupported")
	}
	// Unknown kinds are not owned here; the caller decides. Validate returns nil
	// so non-core kinds are not falsely rejected by core validation.
	if err := ValidateSchemaVersion("dev.example.unknown", "1.0.0"); err != nil {
		t.Fatalf("ValidateSchemaVersion(unknown kind) error = %v, want nil", err)
	}
}

func TestSchemaVersionIncludesCloudSecurityFinding(t *testing.T) {
	t.Parallel()

	wantKinds := []string{
		cloud.SecurityFindingFactKind,
		cloud.ResourceVulnerabilityPostureFactKind,
		cloud.TrustedAdvisorCheckFactKind,
		cloud.TrustedAdvisorResourceFactKind,
	}
	kinds := cloud.SecurityFindingFactKinds()
	if len(kinds) != len(wantKinds) {
		t.Fatalf("SecurityFindingFactKinds() = %v, want %v", kinds, wantKinds)
	}
	for i, want := range wantKinds {
		if kinds[i] != want {
			t.Fatalf("SecurityFindingFactKinds()[%d] = %q, want %q", i, kinds[i], want)
		}
		ver, ok := SchemaVersion(want)
		if !ok || ver != "1.0.0" {
			t.Fatalf("SchemaVersion(%q) = (%q, %v), want (\"1.0.0\", true)", want, ver, ok)
		}
		if err := ValidateSchemaVersion(want, "1.0.0"); err != nil {
			t.Fatalf("ValidateSchemaVersion(%s, 1.0.0) error = %v", want, err)
		}
		if err := ValidateSchemaVersion(want, "2.0.0"); err == nil {
			t.Fatalf("ValidateSchemaVersion(%s, 2.0.0) error = nil, want unsupported", want)
		}
	}
}
