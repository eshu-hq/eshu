// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package catalog

import "testing"

func TestFailureClassConstants(t *testing.T) {
	t.Parallel()

	if ServiceCatalogCorrelationResolutionNotReadyFailureClass != "service_catalog_correlation_resolution_not_ready" {
		t.Fatalf("unexpected resolution class %q", ServiceCatalogCorrelationResolutionNotReadyFailureClass)
	}
	if RuntimeNotReadyFailureClass != "service_catalog_correlation_runtime_not_ready" {
		t.Fatalf("unexpected runtime class %q", RuntimeNotReadyFailureClass)
	}
}
