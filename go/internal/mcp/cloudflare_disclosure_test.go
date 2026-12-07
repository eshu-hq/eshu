// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mcp

import "testing"

func TestCloudflareContractOnlyKindsDisclosed(t *testing.T) {
	t.Parallel()

	for _, kind := range []string{
		"cloudflare_access_app",
		"cloudflare_collection_warning",
		"cloudflare_dns_record",
		"cloudflare_edge_rule",
		"cloudflare_logpush_job",
		"cloudflare_zero_trust_tunnel",
		"cloudflare_zone",
	} {
		if !isKindDisclosed(kind) {
			t.Errorf("isKindDisclosed(%q) = false, want true until #12303 reducer lands", kind)
		}
	}
	if isKindDisclosed("cloudflare_waf_ruleset") {
		t.Error("isKindDisclosed(cloudflare_waf_ruleset) = true, want false now that internetexposure consumes it")
	}
}
