// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package packer

import "testing"

// TestResolveSafePackerVarsResolvesEveryUserVarQuotingForm pins the Wave 2
// migration of resolveSafePackerVars to textutil.FirstNonEmpty: the legacy
// {{user ...}} reference resolves whether the variable name arrives in
// backticks, double quotes, or single quotes, because exactly one capture
// group carries the name in each form.
func TestResolveSafePackerVarsResolvesEveryUserVarQuotingForm(t *testing.T) {
	t.Parallel()

	vars := map[string]string{"myvar": "1.2.3"}
	tests := []struct {
		name string
		raw  string
		want string
	}{
		{name: "backtick", raw: "{{user `myvar`}}", want: "1.2.3"},
		{name: "double quote", raw: `{{user "myvar"}}`, want: "1.2.3"},
		{name: "single quote", raw: "{{user 'myvar'}}", want: "1.2.3"},
		{name: "hcl", raw: "${var.myvar}", want: "1.2.3"},
		{name: "unknown untouched", raw: "{{user `unknown`}}", want: "{{user `unknown`}}"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := resolveSafePackerVars(tc.raw, vars); got != tc.want {
				t.Fatalf("resolveSafePackerVars(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}
