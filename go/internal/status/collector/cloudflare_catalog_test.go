// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/scope"
)

func TestDefaultCatalogMetadataIncludesCloudflare(t *testing.T) {
	t.Parallel()

	for _, entry := range DefaultCatalog() {
		if entry.CollectorKind != string(scope.CollectorCloudflare) {
			continue
		}
		if entry.DisplayName != "Cloudflare" || !entry.ClaimDriven || entry.SourceScope != "account" {
			t.Fatalf("cloudflare catalog entry = %+v, want {Cloudflare true account}", entry)
		}
		return
	}
	t.Fatal("DefaultCatalog() missing cloudflare")
}
