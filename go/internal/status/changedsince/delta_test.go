// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package changedsince

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSummaryOmitsInternalCurrentDeltaBaseFieldsFromJSON(t *testing.T) {
	t.Parallel()

	raw, err := json.Marshal(Summary{
		ScopeID:                      "scope:repo:a",
		Unavailable:                  true,
		UnavailableReason:            "baseline_not_comparable",
		CurrentIsDelta:               true,
		CurrentDeltaBaseGenerationID: "gen-base-pruned",
		CurrentDeltaBaseCommit:       "deadbeef",
		CurrentDeltaBaseReason:       "base_pruned",
	})
	if err != nil {
		t.Fatalf("marshal Summary: %v", err)
	}
	encoded := string(raw)
	for _, forbidden := range []string{
		"current_delta_base_generation_id",
		"current_delta_base_commit",
		"current_delta_base_reason",
		"gen-base-pruned",
		"deadbeef",
		"base_pruned",
	} {
		if strings.Contains(encoded, forbidden) {
			t.Fatalf("Summary JSON leaked internal field or value %q: %s", forbidden, encoded)
		}
	}
}
