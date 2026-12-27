// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"testing"

	pgtfstate "github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
)

// TestIngesterWiringCarriesBackendCallerLabels proves the ingester's #10102
// wiring: the ingestion store buildIngesterCollectorService commits through
// and the config-state-drift runtime trigger buildIngesterProjectorService
// enqueues through both carry caller=ingester. Deleting either Caller
// assignment in terraform_backend_caller_wiring.go fails this test; the
// emission itself (field to histogram sample) is proven in
// internal/storage/postgres (ingestion_backfill_caller_test.go and the
// overlay caller tests).
func TestIngesterWiringCarriesBackendCallerLabels(t *testing.T) {
	t.Parallel()

	t.Run("ingestion store", func(t *testing.T) {
		t.Parallel()

		store := newIngesterIngestionStore(nil, nil, nil)
		if store.TerraformBackendCaller != pgtfstate.TerraformBackendCallerIngester {
			t.Fatalf("TerraformBackendCaller = %q, want %q", store.TerraformBackendCaller, pgtfstate.TerraformBackendCallerIngester)
		}
	})

	t.Run("config state drift trigger", func(t *testing.T) {
		t.Parallel()

		trigger := newIngesterConfigStateDriftTrigger(nil, nil, nil)
		if trigger.Caller != pgtfstate.TerraformBackendCallerIngester {
			t.Fatalf("Caller = %q, want %q", trigger.Caller, pgtfstate.TerraformBackendCallerIngester)
		}
	})
}
