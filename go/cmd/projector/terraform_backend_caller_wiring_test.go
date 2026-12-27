// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"testing"

	pgtfstate "github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
)

// TestProjectorWiringCarriesBackendCallerLabel proves the standalone
// projector's #10102 wiring: the config-state-drift runtime trigger
// buildProjectorService enqueues through carries caller=projector. Deleting
// the Caller assignment in terraform_backend_caller_wiring.go fails this
// test; the emission itself (trigger Caller to overlay sample) is proven in
// internal/storage/postgres
// (TestConfigStateDriftRuntimeTriggerCarriesCallerToOverlayRead).
func TestProjectorWiringCarriesBackendCallerLabel(t *testing.T) {
	t.Parallel()

	trigger := newProjectorConfigStateDriftTrigger(nil, nil, nil)
	if trigger.Caller != pgtfstate.TerraformBackendCallerProjector {
		t.Fatalf("Caller = %q, want %q", trigger.Caller, pgtfstate.TerraformBackendCallerProjector)
	}
}
