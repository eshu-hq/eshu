// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contract

// PayloadKeyScopeRetirement is the reducer intent payload key that marks an
// empty scope-retirement generation (#9071). The projector emits one for the
// security_alert_reconciliation lane when a security_alert generation carries
// shard.RetirementFreshnessHint with zero facts, so the reducer can purge
// stale security_scanning_alerts_current and
// security_scanning_alert_coverage_current rows under the active-generation
// retirement fence.
const PayloadKeyScopeRetirement = "scope_retirement"

// IsScopeRetirement reports whether payload carries the scope-retirement
// marker. Only a boolean true counts so a malformed payload never triggers a
// purge.
func IsScopeRetirement(payload map[string]any) bool {
	marker, ok := payload[PayloadKeyScopeRetirement].(bool)
	return ok && marker
}
