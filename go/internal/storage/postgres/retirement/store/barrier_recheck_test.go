// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"strings"
	"testing"
)

// TestRetirementRecheckPredicatesMatchFence pins the 2q recheck to the
// fence's status predicates: the fence quiesces a scope, the recheck
// re-asserts it minutes later, and the two must agree on what counts as
// live. A status-list change on either side fails here so the other side
// is updated deliberately, never by drift.
func TestRetirementRecheckPredicatesMatchFence(t *testing.T) {
	t.Parallel()

	pairs := []struct {
		name    string
		recheck string
		fence   string
	}{
		{"generations", retirementRecheckGenerationsSQL, fencePrecheckGenerationsQuery},
		{"reducer rows", retirementRecheckReducerRowsSQL, fencePrecheckReducerRowsQuery},
		{"live reducer leases", retirementRecheckLiveReducerLeasesSQL, fenceLiveReducerLeasesQuery},
		{"live projector leases", retirementRecheckLiveProjectorLeasesSQL, fenceLiveProjectorLeasesQuery},
	}
	fragments := []string{
		"status IN ('pending', 'active', 'failed')",
		"status IN ('pending', 'retrying', 'failed', 'dead_letter')",
		"status IN ('claimed', 'running') AND claim_until <= clock_timestamp()",
		"status IN ('claimed', 'running') AND claim_until > clock_timestamp()",
	}
	normalize := func(s string) string {
		joined := strings.Join(strings.Fields(s), " ")
		// The fence wraps the claim-expiry conjunct in parentheses the
		// recheck omits, and qualifies columns with table aliases the
		// recheck omits; the pin compares status predicates, neither
		// grouping nor qualification.
		stripped := strings.ReplaceAll(strings.ReplaceAll(joined, "(", ""), ")", "")
		for _, qualifier := range []string{"w.", "g.", "s."} {
			stripped = strings.ReplaceAll(stripped, qualifier, "")
		}
		return stripped
	}
	for _, pair := range pairs {
		recheck, fence := normalize(pair.recheck), normalize(pair.fence)
		matched := false
		for _, raw := range fragments {
			fragment := normalize(raw)
			inRecheck := strings.Contains(recheck, fragment)
			inFence := strings.Contains(fence, fragment)
			if inRecheck && inFence {
				matched = true
			}
			if inRecheck != inFence {
				t.Errorf("%s: fragment %q in recheck=%v but in fence=%v; update both sides deliberately", pair.name, fragment, inRecheck, inFence)
			}
		}
		if !matched {
			t.Errorf("%s: recheck and fence share no status fragment; the recheck no longer measures what the fence quiesced", pair.name)
		}
	}
}

// TestRetirementReassertScopesQuiescedLive proves the 2q recheck: it sees
// a live generation, an actionable reducer row, and live stage leases over
// the tombstone's scopes, and reports quiet only when every one is gone.
// The reopened-row half then simulates a maintenance pass recreating a
// reducer row after quiescence and asserts the recheck catches it: that
// detection is what fails the retirement closed instead of retracting
// under a live writer.
