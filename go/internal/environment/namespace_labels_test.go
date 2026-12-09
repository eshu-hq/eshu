// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package environment

import "testing"

func TestFromNamespaceLabels(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		labels    map[string]string
		want      string
		wantBound bool
	}{
		"plain key alias":          {map[string]string{"environment": "Production"}, "prod", true},
		"recommended key":          {map[string]string{"app.kubernetes.io/environment": "staging"}, "stage", true},
		"plain key wins":           {map[string]string{"environment": "dev", "app.kubernetes.io/environment": "prod"}, "dev", true},
		"unknown falls through":    {map[string]string{"environment": "platform-team", "app.kubernetes.io/environment": "prod"}, "prod", true},
		"unknown value is unbound": {map[string]string{"environment": "platform-team"}, "", false},
		"no label is unbound":      {map[string]string{"team": "payments"}, "", false},
		"nil labels":               {nil, "", false},
	} {
		got, bound := FromNamespaceLabels(tc.labels)
		if got != tc.want || bound != tc.wantBound {
			t.Errorf("%s: FromNamespaceLabels() = (%q, %v), want (%q, %v)", name, got, bound, tc.want, tc.wantBound)
		}
	}
}
