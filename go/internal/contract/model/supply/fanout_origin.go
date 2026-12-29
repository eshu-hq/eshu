// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package supply

import (
	"strings"
)

// IsSuppressionInvalidationScope reports whether scopeID may be reopened by an
// operator suppression pass. Every owned asset scope qualifies, along with
// non-asset non-catalog scopes (such as legacy or fixture
// vulnerability_intelligence:* scopes) that hold finding supports; shared
// vuln-intel:// feeds, derived images, and operator scopes remain excluded.
func IsSuppressionInvalidationScope(scopeID string) bool {
	if IsAssetDirtyTriggerScope(scopeID) {
		return true
	}
	s := strings.TrimSpace(scopeID)
	if s == "" ||
		strings.HasPrefix(s, VulnIntelScopePrefix) ||
		strings.HasPrefix(s, DerivedImageScopePrefix) ||
		strings.HasPrefix(s, "operator:") {
		return false
	}
	return true
}

// TriggerReasonSuppression marks dirty triggers emitted when an operator
// suppression pass mutates suppression state for one or more CVEs.
const TriggerReasonSuppression = "suppression"

// PayloadKeyStage2B1Backfill marks fact_work_items reopened or enqueued by
// a Stage 2B-1 backfill dirty trigger until that evaluation completes.
const PayloadKeyStage2B1Backfill = "stage2b1_backfill"

// TriggerReasonStage2B1Backfill identifies coalesced dirty triggers and
// reopened reducer work items scheduled by Stage 2B-1 convergence backfill.
const TriggerReasonStage2B1Backfill = "stage2b1_backfill"
