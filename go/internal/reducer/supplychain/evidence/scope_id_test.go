// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence

import "testing"

// TestIsSecurityAlertScopeID pins the two accepted security-alert scope
// prefixes and their independence: each prefix alone matches (so dropping
// either HasPrefix arm breaks the test), and anything else does not.
func TestIsSecurityAlertScopeID(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		scope string
		want  bool
	}{
		{"underscore prefix", "security_alert:repo:acme/app", true},
		{"dash prefix", "security-alert:repo:acme/app", true},
		{"trims space", "  security-alert:repo:acme/app  ", true},
		{"near miss", "security_aler:repo:acme/app", false},
		{"other scope", "repository:acme/app", false},
		{"empty", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := IsSecurityAlertScopeID(tc.scope); got != tc.want {
				t.Fatalf("IsSecurityAlertScopeID(%q) = %v, want %v", tc.scope, got, tc.want)
			}
		})
	}
}
