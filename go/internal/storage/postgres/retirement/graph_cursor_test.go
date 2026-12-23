// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retirement_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/retirement"
)

func TestAdvanceGraphCursorOutcomes(t *testing.T) {
	t.Parallel()
	// Plain cursor advance: one lease-guarded, phase-guarded,
	// monotonic statement and no probe.
	fake := &fakeDB{results: [][][]any{{{"rr_1"}}}}
	if err := retirement.NewStore(fake).AdvanceGraphCursor(context.Background(), "rr_1", "owner-a", 3, "graph_retract", 4, "", 0); err != nil {
		t.Fatalf("AdvanceGraphCursor: %v", err)
	}
	if len(fake.queries) != 1 || !strings.Contains(fake.queries[0], "graph_step_cursor = $5") ||
		!strings.Contains(fake.queries[0], "graph_step_cursor < $5") ||
		!strings.Contains(fake.queries[0], "phase = $4") ||
		strings.Contains(fake.queries[0], "rows_deleted") {
		t.Fatalf("plain cursor queries = %v", fake.queries)
	}
	if fake.args[0][3] != "graph_retract" || fake.args[0][4] != 4 {
		t.Fatalf("plain cursor args = %v, want phase=graph_retract cursor=4", fake.args[0])
	}
	// Counted advance merges the delta into rows_deleted atomically.
	fake = &fakeDB{results: [][][]any{{{"rr_1"}}}}
	if err := retirement.NewStore(fake).AdvanceGraphCursor(context.Background(), "rr_1", "owner-a", 3, "graph_retract", 5, "g5_canonical", 12); err != nil {
		t.Fatalf("AdvanceGraphCursor counted: %v", err)
	}
	if len(fake.queries) != 1 || !strings.Contains(fake.queries[0], "jsonb_set") ||
		!strings.Contains(fake.queries[0], "rows_deleted") {
		t.Fatalf("counted cursor queries = %v", fake.queries)
	}
	if fake.args[0][5] != "g5_canonical" || fake.args[0][6] != int64(12) {
		t.Fatalf("counted cursor args = %v, want key=g5_canonical delta=12", fake.args[0])
	}
	// Zero rows but the lease probe finds the row: phase (or cursor)
	// drift, not a lost lease.
	fake = &fakeDB{results: [][][]any{nil, {{"census"}}}}
	err := retirement.NewStore(fake).AdvanceGraphCursor(context.Background(), "rr_1", "owner-a", 3, "graph_retract", 4, "", 0)
	if !errors.Is(err, retirement.ErrPhaseMismatch) || errors.Is(err, retirement.ErrLeaseLost) {
		t.Fatalf("drift err = %v, want ErrPhaseMismatch only", err)
	}
	// Zero rows and an empty probe: lease lost.
	fake = &fakeDB{results: [][][]any{nil, nil}}
	if err := retirement.NewStore(fake).AdvanceGraphCursor(context.Background(), "rr_1", "owner-a", 3, "graph_retract", 4, "", 0); !errors.Is(err, retirement.ErrLeaseLost) {
		t.Fatalf("lease lost err = %v", err)
	}
	// Validation issues no statement.
	fake = &fakeDB{}
	store := retirement.NewStore(fake)
	bad := []struct {
		phase  string
		cursor int
		key    string
		delta  int64
	}{
		{"", 1, "", 0},
		{"graph_retract", -1, "", 0},
		{"graph_retract", 1, "", 5},
		{"graph_retract", 1, "g5", -1},
		{"graph_retract", 1, " ", 5},
	}
	for _, tc := range bad {
		if err := store.AdvanceGraphCursor(context.Background(), "rr_1", "owner-a", 3, tc.phase, tc.cursor, tc.key, tc.delta); err == nil {
			t.Fatalf("AdvanceGraphCursor(%q,%d,%q,%d) accepted", tc.phase, tc.cursor, tc.key, tc.delta)
		}
	}
	if err := store.AdvanceGraphCursor(context.Background(), "", "owner-a", 3, "graph_retract", 1, "", 0); err == nil {
		t.Fatal("empty retirement id accepted")
	}
	if err := store.AdvanceGraphCursor(context.Background(), "rr_1", " ", 3, "graph_retract", 1, "", 0); err == nil {
		t.Fatal("blank lease owner accepted")
	}
	if len(fake.queries) != 0 {
		t.Fatalf("validation issued queries: %v", fake.queries)
	}
	// Wrapped statement and probe errors keep their cause.
	dbErr := errors.New("pg down")
	if err := retirement.NewStore(&fakeDB{queryErr: dbErr}).AdvanceGraphCursor(context.Background(), "rr_1", "owner-a", 3, "graph_retract", 1, "", 0); !errors.Is(err, dbErr) {
		t.Fatalf("advance wrap = %v", err)
	}
	probeErr := errors.New("probe boom")
	if err := retirement.NewStore(&fakeDB{results: [][][]any{nil}, queryErrs: []error{nil, probeErr}}).AdvanceGraphCursor(context.Background(), "rr_1", "owner-a", 3, "graph_retract", 1, "", 0); !errors.Is(err, probeErr) {
		t.Fatalf("probe wrap = %v", err)
	}
	rowsErr := errors.New("rows boom")
	if err := retirement.NewStore(&fakeDB{results: [][][]any{nil, nil}, rowsErrs: []error{nil, rowsErr}}).AdvanceGraphCursor(context.Background(), "rr_1", "owner-a", 3, "graph_retract", 1, "", 0); !errors.Is(err, rowsErr) {
		t.Fatalf("probe rows wrap = %v", err)
	}
}

func TestClaimNextScansRowsDeleted(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	row := claimRow(now)
	row[19] = `{"shared_projection_intents": 7, "parameter_retract_skipped": 1}`
	rec, err := retirement.NewStore(&fakeDB{results: [][][]any{{row}}}).ClaimNext(context.Background(), "owner-a", time.Minute)
	if err != nil {
		t.Fatalf("ClaimNext: %v", err)
	}
	if rec.RowsDeleted["shared_projection_intents"] != 7 || rec.RowsDeleted["parameter_retract_skipped"] != 1 {
		t.Fatalf("RowsDeleted = %v, want scanned counts", rec.RowsDeleted)
	}
	// An empty JSON object scans to an empty (non-error) count set.
	rec, err = retirement.NewStore(&fakeDB{results: [][][]any{{claimRow(now)}}}).ClaimNext(context.Background(), "owner-a", time.Minute)
	if err != nil || len(rec.RowsDeleted) != 0 {
		t.Fatalf("empty counts claim = %+v, %v; want no counts", rec, err)
	}
	// Malformed counts fail the claim closed, with the decode cause
	// preserved for classification.
	row = claimRow(now)
	row[19] = `{not json`
	_, err = retirement.NewStore(&fakeDB{results: [][][]any{{row}}}).ClaimNext(context.Background(), "owner-a", time.Minute)
	var syntaxErr *json.SyntaxError
	if !errors.As(err, &syntaxErr) {
		t.Fatalf("malformed rows_deleted err = %v, want a wrapped json.SyntaxError", err)
	}
}
