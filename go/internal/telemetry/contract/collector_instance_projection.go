// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contract

// Collector instance projection repair (#11715). The workflow coordinator runs
// one repair pass after each successful reconcile, re-deriving the typed
// extension_hosted and scan interval projection of collector_instances rows
// another writer left not current.
const (
	// SpanCollectorInstanceProjectionRepair wraps one repair pass, from the
	// first not-current page read through the recount. Attributes carry
	// counts only (repaired, raced, suppressed, not_current) and the closed
	// pass outcome, never instance ids or configuration.
	SpanCollectorInstanceProjectionRepair = "collector_instance_projection.repair"
)
