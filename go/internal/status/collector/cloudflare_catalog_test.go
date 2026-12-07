// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/scope"
)

func TestDefaultCatalogMetadataIncludesCloudflare(t *testing.T) {
	t.Parallel()

	meta, ok := defaultCatalogMetadata()[string(scope.CollectorCloudflare)]
	if !ok {
		t.Fatal("defaultCatalogMetadata() missing cloudflare")
	}
	if meta.displayName != "Cloudflare" || !meta.claimDriven || meta.sourceScope != "account" {
		t.Fatalf("cloudflare catalog metadata = %+v, want {Cloudflare true account}", meta)
	}
}
