// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud

import "testing"

func TestSecurityFindingFactKindsAndSchemaVersions(t *testing.T) {
	t.Parallel()

	kinds := SecurityFindingFactKinds()
	wantKinds := []string{
		SecurityFindingFactKind,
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
}

func TestSecurityFindingFactKindsReturnsCopy(t *testing.T) {
	t.Parallel()

	kinds := SecurityFindingFactKinds()
	kinds[0] = "mutated"

	if got := SecurityFindingFactKinds()[0]; got != SecurityFindingFactKind {
		t.Fatalf("SecurityFindingFactKinds()[0] = %q, want %q", got, SecurityFindingFactKind)
	}
}
