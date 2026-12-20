// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package querycontract

import "testing"

func TestClassifyAndRedactCIDR(t *testing.T) {
	t.Parallel()
	tests := []struct {
		raw    string
		class  string
		redact string
		isPub  bool
	}{
		{"0.0.0.0/0", CIDRClassPublicAny, "0.0.0.0/0", true},
		{"::/0", CIDRClassPublicAny, "::/0", true},
		{"8.8.8.0/24", CIDRClassPublicSpecific, "8.8.8.0/24", true},
		{"10.0.0.0/8", CIDRClassRFC1918, "", false},
		{"192.168.1.0/24", CIDRClassRFC1918, "", false},
		{"100.64.0.0/10", CIDRClassRFC1918, "", false},
		{"fc00::/7", CIDRClassRFC1918, "", false},
		{"169.254.0.0/16", CIDRClassLinkLocal, "", false},
		{"fe80::/10", CIDRClassLinkLocal, "", false},
		{"not-a-cidr", CIDRClassUnknown, "", false},
		{"", CIDRClassUnknown, "", false},
	}
	for _, tc := range tests {
		if got := ClassifyCIDR(tc.raw); got != tc.class {
			t.Errorf("ClassifyCIDR(%q)=%q want %q", tc.raw, got, tc.class)
		}
		if got := RedactCIDR(tc.raw); got != tc.redact {
			t.Errorf("RedactCIDR(%q)=%q want %q", tc.raw, got, tc.redact)
		}
		if got := IsPublicCIDR(tc.raw); got != tc.isPub {
			t.Errorf("IsPublicCIDR(%q)=%v want %v", tc.raw, got, tc.isPub)
		}
	}
}
