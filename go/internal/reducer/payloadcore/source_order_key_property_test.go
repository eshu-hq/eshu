// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package payloadcore

import (
	"testing"

	"pgregory.net/rapid"
)

// sourceOrderTestRow is the minimal row shape the duplicate-uid tie-break
// reads: only SourceOrderKeyField matters, matching the production row
// builders that always stamp it as a string.
func sourceOrderTestRow(key string) map[string]any {
	return map[string]any{SourceOrderKeyField: key}
}

// resolveTestWinner folds rows through PreferMaxSourceOrderKey in slice order,
// the same accumulation the within-scope duplicate-uid resolution and the
// cross-scope owner ledger both perform.
func resolveTestWinner(rows []map[string]any) map[string]any {
	var winner map[string]any
	for _, row := range rows {
		if PreferMaxSourceOrderKey(winner, row) {
			winner = row
		}
	}
	return winner
}

// TestPreferMaxSourceOrderKeyOrderInvariant pins that the elected contributor
// is the greatest SourceOrderKey regardless of arrival order. Facts reach the
// reducer in worker-dependent order; if the winner depended on fold order,
// the same generation would elect different owners on retry. The keys are
// drawn distinct so the maximum is unique and the comparison is total.
func TestPreferMaxSourceOrderKeyOrderInvariant(t *testing.T) {
	t.Parallel()
	rapid.Check(t, func(t *rapid.T) {
		keys := rapid.SliceOfNDistinct(
			rapid.StringMatching(`[a-z0-9]{1,8}`),
			1, 8,
			rapid.ID[string],
		).Draw(t, "keys")
		rows := make([]map[string]any, 0, len(keys))
		for _, key := range keys {
			rows = append(rows, sourceOrderTestRow(key))
		}
		forward := resolveTestWinner(rows)
		reversed := make([]map[string]any, 0, len(rows))
		for i := len(rows) - 1; i >= 0; i-- {
			reversed = append(reversed, rows[i])
		}
		backward := resolveTestWinner(reversed)
		if forward[SourceOrderKeyField] != backward[SourceOrderKeyField] {
			t.Fatalf("winner depends on arrival order:\nforward: %q\nbackward: %q",
				forward[SourceOrderKeyField], backward[SourceOrderKeyField])
		}
		max := keys[0]
		for _, key := range keys[1:] {
			if key > max {
				max = key
			}
		}
		if forward[SourceOrderKeyField] != max {
			t.Fatalf("winner %q is not the greatest key %q (keys %q)",
				forward[SourceOrderKeyField], max, keys)
		}
	})
}

// TestPreferMaxSourceOrderKeyNilExisting pins the seed rule: with no prior
// contributor the candidate always wins, so the first fact observed for a uid
// is never dropped.
func TestPreferMaxSourceOrderKeyNilExisting(t *testing.T) {
	t.Parallel()
	rapid.Check(t, func(t *rapid.T) {
		key := rapid.String().Draw(t, "key")
		if !PreferMaxSourceOrderKey(nil, sourceOrderTestRow(key)) {
			t.Fatalf("nil existing did not prefer candidate key %q", key)
		}
	})
}
