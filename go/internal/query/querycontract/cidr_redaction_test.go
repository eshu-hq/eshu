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

func TestClassifyAndRedactCIDRHardening(t *testing.T) {
	t.Parallel()
	tests := []struct {
		raw    string
		class  string
		redact string
		isPub  bool
	}{
		{"::ffff:100.64.0.1/128", CIDRClassRFC1918, "", false},
		{"::ffff:100.64.0.0/106", CIDRClassRFC1918, "", false},
		{"::ffff:100.64.0.1", CIDRClassRFC1918, "", false},
		{"100.64.0.0/8", CIDRClassPublicSpecific, "", true},
		{"100.64.0.0/9", CIDRClassPublicSpecific, "", true},
		{"172.0.0.0/8", CIDRClassPublicSpecific, "", true},
		{"192.0.0.0/8", CIDRClassPublicSpecific, "", true},
		{"169.0.0.0/8", CIDRClassPublicSpecific, "", true},
		{"10.0.0.1/0", CIDRClassPublicAny, "0.0.0.0/0", true},
		{"::ffff:10.0.0.1/0", CIDRClassPublicAny, "::/0", true},
		{"100.64.1.2/8", CIDRClassPublicSpecific, "", true},
		{"169.254.169.254/8", CIDRClassPublicSpecific, "", true},
		{"2001:4860:4860::8888%corp-eth0", CIDRClassUnknown, "", false},
		{"0.0.0.1/32", CIDRClassPrivateOther, "", false},
		{"192.0.2.0/24", CIDRClassPrivateOther, "", false},
		{"198.18.0.0/15", CIDRClassPrivateOther, "", false},
		{"224.0.0.0/4", CIDRClassPrivateOther, "", false},
		{"240.0.0.0/4", CIDRClassPrivateOther, "", false},
		{"2001:db8::/32", CIDRClassPrivateOther, "", false},
		{"0.0.0.0/1", CIDRClassPublicSpecific, "", true},
		{"128.0.0.0/1", CIDRClassPublicSpecific, "", true},
		{"::/1", CIDRClassPublicSpecific, "", true},
		{"10.0.0.0/7", CIDRClassPublicSpecific, "", true},
		{"203.0.114.5/24", CIDRClassPublicSpecific, "203.0.114.0/24", true},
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
