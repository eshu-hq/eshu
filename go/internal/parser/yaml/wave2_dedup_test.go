// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package yaml

import "testing"

// TestAppliedResourceNameFallsBackToDefaults pins the Wave 2 migration of the
// observability row builders to textutil.FirstNonEmpty: a resource with blank
// kind and name renders with the "resource"/"unknown" fallbacks, and padded
// values are trimmed before composing the identity.
func TestAppliedResourceNameFallsBackToDefaults(t *testing.T) {
	t.Parallel()

	if got := appliedResourceName(map[string]any{}); got != "applied_resource.resource.unknown" {
		t.Fatalf("appliedResourceName(empty) = %q, want the full fallback", got)
	}
	if got := appliedResourceName(map[string]any{"kind": "   ", "name": ""}); got != "applied_resource.resource.unknown" {
		t.Fatalf("appliedResourceName(blank) = %q, want the full fallback", got)
	}
	if got := appliedResourceName(map[string]any{"kind": "  Deployment  ", "name": "  web  "}); got != "applied_resource.Deployment.web" {
		t.Fatalf("appliedResourceName(padded) = %q, want trimmed kind and name", got)
	}
	if got := appliedResourceName(map[string]any{"name": "web"}); got != "applied_resource.resource.web" {
		t.Fatalf("appliedResourceName(nameless kind) = %q, want the kind fallback only", got)
	}
}
