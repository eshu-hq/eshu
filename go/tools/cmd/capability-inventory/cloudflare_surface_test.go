// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/scope"
)

func TestCollectorFactKindsIncludesCloudflare(t *testing.T) {
	t.Parallel()

	kinds, ok := collectorFactKinds()[string(scope.CollectorCloudflare)]
	if !ok {
		t.Fatal("collectorFactKinds() missing cloudflare")
	}
	if len(kinds) != 8 {
		t.Fatalf("len(cloudflare fact kinds) = %d, want 8", len(kinds))
	}
	for _, want := range []string{"cloudflare_zone", "cloudflare_dns_record", "cloudflare_waf_ruleset"} {
		if !slices.Contains(kinds, want) {
			t.Errorf("cloudflare collectorFactKinds() missing %q", want)
		}
	}
}
