// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package group

import "testing"

// TestCanonicalizeCIDRMasksValidPrefixAndRejectsUnparseable pins the endpoint
// identity helper: a parseable CIDR is masked to its network form, and an
// unparseable prefix returns ok=false so the caller materializes no node.
func TestCanonicalizeCIDRMasksValidPrefixAndRejectsUnparseable(t *testing.T) {
	t.Parallel()

	got, ok := canonicalizeCIDR(" 10.0.0.1/8 ")
	if !ok || got != "10.0.0.0/8" {
		t.Fatalf("canonicalizeCIDR(host bits) = %q, %v, want 10.0.0.0/8, true", got, ok)
	}

	got, ok = canonicalizeCIDR("2001:DB8::1/32")
	if !ok || got != "2001:db8::/32" {
		t.Fatalf("canonicalizeCIDR(ipv6) = %q, %v, want 2001:db8::/32, true", got, ok)
	}

	got, ok = canonicalizeCIDR("not-a-cidr")
	if ok || got != "" {
		t.Fatalf("canonicalizeCIDR(unparseable) = %q, %v, want empty, false", got, ok)
	}
}
