// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel_test

import (
	"context"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fenced"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fenced/fake"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/workitem/readmodel"
)

// TestUpsertDedupeResolvesWriteGenerationBeforeComparing proves the in-memory
// duplicate-key dedupe resolves an empty Fence.GenerationID to the write's
// generation before it ranks fences, so it picks the same winner the SQL
// fencing guard would. Without the resolution an empty generation compares
// as a different generation and the ranking inverts.
func TestUpsertDedupeResolvesWriteGenerationBeforeComparing(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		writeGen   string
		a, b       fenced.Fence
		wantFactID string
	}{
		// Both fences resolve to gen-2, so the higher token wins even though
		// its observed_at is earlier (clock skew between retries).
		"same resolved generation ranks by token": {
			writeGen:   "gen-2",
			a:          fenced.Fence{GenerationID: "", Token: 1, ObservedAt: t0},
			b:          fenced.Fence{GenerationID: "gen-2", Token: 2, ObservedAt: t0.Add(-time.Hour)},
			wantFactID: "b",
		},
		// The empty fence resolves to gen-2, which outranks gen-1 at equal
		// (observed_at, token); unresolved, "gen-1" > "" would win.
		"empty generation resolves before generation tie-break": {
			writeGen:   "gen-2",
			a:          fenced.Fence{GenerationID: "", Token: 1, ObservedAt: t0},
			b:          fenced.Fence{GenerationID: "gen-1", Token: 1, ObservedAt: t0},
			wantFactID: "a",
		},
	}
	for name, tc := range cases {
		for _, reversed := range []bool{false, true} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				a := item("1", "", 0, t0)
				a.Fence, a.FactID = tc.a, "a"
				b := item("1", "", 0, t0)
				b.Fence, b.FactID = tc.b, "b"
				items := []readmodel.WorkItem{a, b}
				if reversed {
					items = []readmodel.WorkItem{b, a}
				}
				database := &fake.DB{}
				if _, err := readmodel.NewStore(database).Upsert(context.Background(), readmodel.Write{
					ScopeID: "s", GenerationID: tc.writeGen, Items: items,
				}); err != nil {
					t.Fatalf("Upsert: %v", err)
				}
				args := database.Executed("INSERT INTO work_items_current")[0].Args
				if facts := args[6].(array.StringArray); len(facts) != 1 || facts[0] != tc.wantFactID {
					t.Fatalf("reversed=%v fact ids = %v, want [%s]", reversed, facts, tc.wantFactID)
				}
			})
		}
	}
}
