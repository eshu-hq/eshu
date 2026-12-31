// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package suppression

import (
	"strings"
	"testing"
)

func TestVulnerabilitySuppressionLineageQueryBakesFixedScopeForGenericPlans(t *testing.T) {
	t.Parallel()

	wantScopePredicate := "scope_id = '" + vulnerabilitySuppressionScopeID + "'"
	if !strings.Contains(latestVulnerabilitySuppressionGenerationQuery, wantScopePredicate) {
		t.Fatalf(
			"latest generation query missing fixed-scope predicate %q:\n%s",
			wantScopePredicate,
			latestVulnerabilitySuppressionGenerationQuery,
		)
	}
	if strings.Contains(latestVulnerabilitySuppressionGenerationQuery, "$1") {
		t.Fatalf(
			"latest generation query uses a scope parameter that generic plans cannot match to the partial index:\n%s",
			latestVulnerabilitySuppressionGenerationQuery,
		)
	}
}
