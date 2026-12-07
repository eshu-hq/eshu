// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package facts

import (
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/facts/semantic"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
)

func TestCoreFactKindRegistryIncludesKnownFamilies(t *testing.T) {
	t.Parallel()

	kinds := CoreFactKinds()
	for _, want := range []string{
		cloud.AWSResourceFactKind,
		cloud.AzureCloudResourceFactKind,
		cloud.TerraformStateResourceFactKind,
		ServiceCatalogScorecardResultFactKind,
		semantic.SemanticCodeHintFactKind,
		chain.VulnerabilitySuppressionFactKind,
	} {
		if !slices.Contains(kinds, want) {
			t.Fatalf("CoreFactKinds() missing %q: %v", want, kinds)
		}
		if !IsCoreFactKind(want) {
			t.Fatalf("IsCoreFactKind(%q) = false, want true", want)
		}
	}
	if IsCoreFactKind("dev.example.collector.finding") {
		t.Fatal("IsCoreFactKind(custom kind) = true, want false")
	}
}

func TestCoreFactKindRegistryIsStableAndImmutable(t *testing.T) {
	t.Parallel()

	kinds := CoreFactKinds()
	if !slices.IsSorted(kinds) {
		t.Fatalf("CoreFactKinds() = %v, want sorted order", kinds)
	}
	seen := map[string]struct{}{}
	for _, kind := range kinds {
		if _, ok := seen[kind]; ok {
			t.Fatalf("CoreFactKinds() contains duplicate %q: %v", kind, kinds)
		}
		seen[kind] = struct{}{}
	}
	if len(kinds) == 0 {
		t.Fatal("CoreFactKinds() is empty")
	}
	kinds[0] = "mutated"
	if slices.Contains(CoreFactKinds(), "mutated") {
		t.Fatal("CoreFactKinds() returned mutable backing storage")
	}
}

func TestCoreFactKindRegistryIncludesCloudflareAndSchemaVersion(t *testing.T) {
	t.Parallel()

	core := CoreFactKinds()
	for _, kind := range []string{
		"cloudflare_zone",
		"cloudflare_dns_record",
		"cloudflare_waf_ruleset",
		"cloudflare_edge_rule",
		"cloudflare_zero_trust_tunnel",
		"cloudflare_access_app",
		"cloudflare_logpush_job",
		"cloudflare_collection_warning",
	} {
		if !slices.Contains(core, kind) {
			t.Errorf("CoreFactKinds() missing %q", kind)
		}
		if err := ValidateSchemaVersion(kind, "1.0.0"); err != nil {
			t.Errorf("ValidateSchemaVersion(%q, 1.0.0) error = %v", kind, err)
		}
	}
}
