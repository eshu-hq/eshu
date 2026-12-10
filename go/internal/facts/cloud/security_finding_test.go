// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud

import "testing"

func TestSecurityFindingFactKindsAndSchemaVersions(t *testing.T) {
	t.Parallel()

	kinds := SecurityFindingFactKinds()
	wantKinds := []string{
		SecurityFindingFactKind,
		ResourceVulnerabilityPostureFactKind,
		TrustedAdvisorCheckFactKind,
		TrustedAdvisorResourceFactKind,
	}
	if len(kinds) != len(wantKinds) {
		t.Fatalf("len(SecurityFindingFactKinds()) = %d, want %d", len(kinds), len(wantKinds))
	}
	for i, want := range wantKinds {
		if kinds[i] != want {
			t.Fatalf("SecurityFindingFactKinds()[%d] = %q, want %q", i, kinds[i], want)
		}
		version, ok := SecurityFindingSchemaVersion(want)
		if !ok || version != SecurityFindingSchemaVersionV1 {
			t.Fatalf("SecurityFindingSchemaVersion(%q) = %q, %v, want %q, true", want, version, ok, SecurityFindingSchemaVersionV1)
		}
	}

	if _, ok := SecurityFindingSchemaVersion("not_a_security_finding_kind"); ok {
		t.Fatalf("SecurityFindingSchemaVersion(unknown) ok = true, want false")
	}
}

func TestSecurityFindingFactKindName(t *testing.T) {
	t.Parallel()

	if SecurityFindingFactKind != "cloud_security_finding" {
		t.Fatalf("SecurityFindingFactKind = %q, want %q", SecurityFindingFactKind, "cloud_security_finding")
	}
	if ResourceVulnerabilityPostureFactKind != "cloud_resource_vulnerability_posture" {
		t.Fatalf("ResourceVulnerabilityPostureFactKind = %q, want %q", ResourceVulnerabilityPostureFactKind, "cloud_resource_vulnerability_posture")
	}
	if TrustedAdvisorCheckFactKind != "cloud_trusted_advisor_check" {
		t.Fatalf("TrustedAdvisorCheckFactKind = %q, want %q", TrustedAdvisorCheckFactKind, "cloud_trusted_advisor_check")
	}
	if TrustedAdvisorResourceFactKind != "cloud_trusted_advisor_resource" {
		t.Fatalf("TrustedAdvisorResourceFactKind = %q, want %q", TrustedAdvisorResourceFactKind, "cloud_trusted_advisor_resource")
	}
}

func TestSecurityFindingFactKindsReturnsCopy(t *testing.T) {
	t.Parallel()

	kinds := SecurityFindingFactKinds()
	kinds[0] = "mutated"

	if got := SecurityFindingFactKinds()[0]; got != SecurityFindingFactKind {
		t.Fatalf("SecurityFindingFactKinds()[0] = %q, want %q", got, SecurityFindingFactKind)
	}
}

func TestSecurityFindingFamilyDeclarationMarksAllKindsConsumed(t *testing.T) {
	t.Parallel()

	if len(SecurityFindingFamilyDeclaration.Kinds) != 4 {
		t.Fatalf("len(SecurityFindingFamilyDeclaration.Kinds) = %d, want 4", len(SecurityFindingFamilyDeclaration.Kinds))
	}
	for _, kind := range SecurityFindingFamilyDeclaration.Kinds {
		if kind.Disposition != "" {
			t.Fatalf("kind %q has Disposition=%q, want empty (consumed by reducer)", kind.Kind, kind.Disposition)
		}
	}
}
