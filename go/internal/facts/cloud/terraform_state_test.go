// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud

import "testing"

func TestTerraformStateFamilyDeclaresConsumedCatalogKinds(t *testing.T) {
	t.Parallel()

	found := map[string]string{}
	for _, k := range TerraformStateFamilyDeclaration.Kinds {
		found[k.Kind] = string(k.Disposition)
	}
	for _, kind := range []string{"terraform_state_provider_binding", "terraform_state_snapshot"} {
		disp, ok := found[kind]
		if !ok {
			t.Fatalf("TerraformStateFamilyDeclaration missing kind %q", kind)
		}
		if disp != "" {
			t.Fatalf("kind %q disposition = %q, want empty (consumed by reducer/terraform/catalog)", kind, disp)
		}
	}
}
