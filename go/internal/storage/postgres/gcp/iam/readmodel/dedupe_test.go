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
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/gcp/iam/readmodel"
)

// TestReplaceDedupeResolvesWriteGenerationBeforeComparing proves the
// in-memory duplicate-key dedupe resolves an empty Fence.GenerationID to the
// write's generation before it ranks fences, so it picks the same winner the
// SQL fencing guard would.
func TestReplaceDedupeResolvesWriteGenerationBeforeComparing(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		a, b       fenced.Fence
		wantFactID string
	}{
		"same resolved generation ranks by token": {
			a:          fenced.Fence{GenerationID: "", Token: 1, ObservedAt: t0},
			b:          fenced.Fence{GenerationID: "gen-2", Token: 2, ObservedAt: t0.Add(-time.Hour)},
			wantFactID: "b",
		},
		"empty generation resolves before generation tie-break": {
			a:          fenced.Fence{GenerationID: "", Token: 1, ObservedAt: t0},
			b:          fenced.Fence{GenerationID: "gen-1", Token: 1, ObservedAt: t0},
			wantFactID: "a",
		},
	}
	for name, tc := range cases {
		for _, reversed := range []bool{false, true} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				a := binding("roles/viewer", "", 0)
				a.Fence, a.FactID = tc.a, "a"
				b := binding("roles/viewer", "", 0)
				b.Fence, b.FactID = tc.b, "b"
				bindings := []readmodel.Binding{a, b}
				if reversed {
					bindings = []readmodel.Binding{b, a}
				}
				database := &fake.DB{}
				if _, err := readmodel.NewStore(database).Replace(context.Background(), readmodel.Write{
					ScopeID: "s", GenerationID: "gen-2", Bindings: bindings,
				}); err != nil {
					t.Fatalf("Replace: %v", err)
				}
				args := database.Executed("INSERT INTO gcp_iam_bindings_current")[0].Args
				if facts := args[4].(array.StringArray); len(facts) != 1 || facts[0] != tc.wantFactID {
					t.Fatalf("reversed=%v fact ids = %v, want [%s]", reversed, facts, tc.wantFactID)
				}
			})
		}
	}
}
