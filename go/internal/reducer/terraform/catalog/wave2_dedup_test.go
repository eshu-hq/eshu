// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package catalog

import (
	"testing"

	terraformcatalog "github.com/eshu-hq/eshu/go/internal/storage/postgres/terraform/catalog"
)

// TestExtractLockProvidersPrefersSourceOverName pins the Wave 2 migration of
// extractLockProviders to textutil.FirstNonEmpty: the lock provider source
// comes from the first non-blank of the item's source field, then its name,
// with surrounding whitespace trimmed before normalization.
func TestExtractLockProvidersPrefersSourceOverName(t *testing.T) {
	t.Parallel()

	parsed := map[string]any{
		"terraform_lock_providers": []any{
			map[string]any{"source": "   ", "name": "aws", "version": "5.0.0"},
			map[string]any{"source": "hashicorp/azurerm", "name": "", "version": "3.0.0"},
			map[string]any{"source": "  hashicorp/random  ", "name": "random", "version": ""},
		},
	}
	out := map[string]terraformcatalog.ProviderDeclarationRow{}
	extractLockProviders("scope", "gen", "r1", "rel/path.tf", parsed, out)

	if len(out) != 3 {
		t.Fatalf("extractLockProviders recorded %d rows, want 3: %+v", len(out), out)
	}
	sources := map[string]bool{}
	for _, row := range out {
		sources[row.ProviderSource] = true
		if row.RepoID != "r1" {
			t.Fatalf("row %+v has RepoID %q, want r1", row, row.RepoID)
		}
	}
	for _, want := range []string{
		"registry.terraform.io/hashicorp/aws",
		"registry.terraform.io/hashicorp/azurerm",
		"registry.terraform.io/hashicorp/random",
	} {
		if !sources[want] {
			t.Fatalf("recorded sources %v are missing %q", sources, want)
		}
	}
}

// TestExtractLockProvidersBlankSourceAndNameSkipsItem pins the all-blank edge
// of the same migration: an item with neither source nor name normalizes to
// nothing and records no row, instead of emitting an empty-source row.
func TestExtractLockProvidersBlankSourceAndNameSkipsItem(t *testing.T) {
	t.Parallel()

	parsed := map[string]any{
		"terraform_lock_providers": []any{
			map[string]any{"source": "  ", "name": "   "},
		},
	}
	out := map[string]terraformcatalog.ProviderDeclarationRow{}
	extractLockProviders("scope", "gen", "r1", "rel/path.tf", parsed, out)

	if len(out) != 0 {
		t.Fatalf("extractLockProviders recorded %+v for a sourceless item, want no rows", out)
	}
}
