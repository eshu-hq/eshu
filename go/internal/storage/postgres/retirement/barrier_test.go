// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retirement_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/retirement"
)

func TestClaimNextScansIntentBarrierAt(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	barrier := time.Date(2026, 12, 22, 11, 0, 0, 0, time.FixedZone("EST", -5*3600))
	row := claimRow(now)
	row[18] = barrier
	rec, err := retirement.NewStore(&fakeDB{results: [][][]any{{row}}}).ClaimNext(context.Background(), "owner-a", time.Minute)
	if err != nil {
		t.Fatalf("ClaimNext: %v", err)
	}
	if !rec.IntentBarrierAt.Equal(barrier.UTC()) {
		t.Fatalf("IntentBarrierAt = %v, want %v", rec.IntentBarrierAt, barrier.UTC())
	}
	rec, err = retirement.NewStore(&fakeDB{results: [][][]any{{claimRow(now)}}}).ClaimNext(context.Background(), "owner-a", time.Minute)
	if err != nil || !rec.IntentBarrierAt.IsZero() {
		t.Fatalf("unstamped claim = %+v, %v; want zero IntentBarrierAt", rec, err)
	}
}

func TestAdvancePhaseOutcomes(t *testing.T) {
	t.Parallel()
	// Success: one statement, no probe.
	fake := &fakeDB{results: [][][]any{{{"rr_1"}}}}
	if err := retirement.NewStore(fake).AdvancePhase(context.Background(), "rr_1", "owner-a", 3, "fenced", "barrier"); err != nil {
		t.Fatalf("AdvancePhase: %v", err)
	}
	if len(fake.queries) != 1 || !strings.Contains(fake.queries[0], "phase = $4") ||
		!strings.Contains(fake.queries[0], "lease_epoch = $3") {
		t.Fatalf("advance queries = %v", fake.queries)
	}
	if fake.args[0][3] != "fenced" || fake.args[0][4] != "barrier" {
		t.Fatalf("advance args = %v, want expected=fenced next=barrier", fake.args[0])
	}
	// Zero rows but the lease probe finds the row: phase mismatch.
	fake = &fakeDB{results: [][][]any{nil, {{"quiesce"}}}}
	err := retirement.NewStore(fake).AdvancePhase(context.Background(), "rr_1", "owner-a", 3, "fenced", "barrier")
	if !errors.Is(err, retirement.ErrPhaseMismatch) || errors.Is(err, retirement.ErrLeaseLost) {
		t.Fatalf("mismatch err = %v, want ErrPhaseMismatch only", err)
	}
	// Zero rows and an empty probe: lease lost.
	fake = &fakeDB{results: [][][]any{nil, nil}}
	if err := retirement.NewStore(fake).AdvancePhase(context.Background(), "rr_1", "owner-a", 3, "fenced", "barrier"); !errors.Is(err, retirement.ErrLeaseLost) {
		t.Fatalf("lease lost err = %v", err)
	}
	// Validation issues no statement.
	fake = &fakeDB{}
	store := retirement.NewStore(fake)
	for _, tc := range [][2]string{{"", "barrier"}, {"fenced", ""}, {" ", "barrier"}} {
		if err := store.AdvancePhase(context.Background(), "rr_1", "owner-a", 3, tc[0], tc[1]); err == nil {
			t.Fatalf("AdvancePhase(%q,%q) accepted", tc[0], tc[1])
		}
	}
	if err := store.AdvancePhase(context.Background(), "", "owner-a", 3, "fenced", "barrier"); err == nil {
		t.Fatal("empty retirement id accepted")
	}
	if len(fake.queries) != 0 {
		t.Fatalf("validation issued queries: %v", fake.queries)
	}
	// Wrapped statement and probe errors.
	dbErr := errors.New("pg down")
	if err := retirement.NewStore(&fakeDB{queryErr: dbErr}).AdvancePhase(context.Background(), "rr_1", "owner-a", 3, "fenced", "barrier"); !errors.Is(err, dbErr) {
		t.Fatalf("advance wrap = %v", err)
	}
	probeErr := errors.New("probe boom")
	if err := retirement.NewStore(&fakeDB{results: [][][]any{nil}, queryErrs: []error{nil, probeErr}}).AdvancePhase(context.Background(), "rr_1", "owner-a", 3, "fenced", "barrier"); !errors.Is(err, probeErr) {
		t.Fatalf("advance probe wrap = %v", err)
	}
	rErr := errors.New("rows broken")
	if err := retirement.NewStore(&fakeDB{results: [][][]any{nil, nil}, rowsErrs: []error{nil, rErr}}).AdvancePhase(context.Background(), "rr_1", "owner-a", 3, "fenced", "barrier"); !errors.Is(err, rErr) {
		t.Fatalf("advance probe rowsErr = %v", err)
	}
}

func TestStampIntentBarrierOutcomes(t *testing.T) {
	t.Parallel()
	stamped := time.Date(2026, 12, 22, 12, 5, 0, 0, time.FixedZone("EST", -5*3600))
	fake := &fakeDB{results: [][][]any{{{stamped}}}}
	got, err := retirement.NewStore(fake).StampIntentBarrier(context.Background(), "rr_1", "owner-a", 3)
	if err != nil || !got.Equal(stamped.UTC()) {
		t.Fatalf("StampIntentBarrier = %v, %v", got, err)
	}
	if !strings.Contains(fake.queries[0], "intent_barrier_at = clock_timestamp()") ||
		!strings.Contains(fake.queries[0], "lease_epoch = $3") {
		t.Fatalf("stamp SQL missing lease guard or clock stamp:\n%s", fake.queries[0])
	}
	if _, err := retirement.NewStore(&fakeDB{results: [][][]any{nil}}).StampIntentBarrier(context.Background(), "rr_1", "owner-a", 3); !errors.Is(err, retirement.ErrLeaseLost) {
		t.Fatalf("stamp lost err = %v", err)
	}
	if _, err := retirement.NewStore(&fakeDB{results: [][][]any{{{"a", "b"}}}}).StampIntentBarrier(context.Background(), "rr_1", "owner-a", 3); !errors.Is(err, errFakeScanArity) {
		t.Fatalf("stamp scan wrap = %v", err)
	}
	rErr := errors.New("rows broken")
	if _, err := retirement.NewStore(&fakeDB{rowsErr: rErr}).StampIntentBarrier(context.Background(), "rr_1", "owner-a", 3); !errors.Is(err, rErr) {
		t.Fatalf("stamp rowsErr = %v", err)
	}
	if _, err := retirement.NewStore(&fakeDB{results: [][][]any{{{stamped}}}, rowsErr: rErr}).StampIntentBarrier(context.Background(), "rr_1", "owner-a", 3); !errors.Is(err, rErr) {
		t.Fatalf("stamp post-scan rowsErr = %v", err)
	}
	dbErr := errors.New("pg down")
	if _, err := retirement.NewStore(&fakeDB{queryErr: dbErr}).StampIntentBarrier(context.Background(), "rr_1", "owner-a", 3); !errors.Is(err, dbErr) {
		t.Fatalf("stamp wrap = %v", err)
	}
	if _, err := retirement.NewStore(&fakeDB{}).StampIntentBarrier(context.Background(), "", "owner-a", 3); err == nil {
		t.Fatal("empty retirement id accepted")
	}
}

func TestDeleteSharedIntentsBatchOutcomes(t *testing.T) {
	t.Parallel()
	fake := &fakeDB{results: [][][]any{{{int64(3), true}}, {{int64(2), true}}}}
	shared, unroutable, err := retirement.NewStore(fake).DeleteSharedIntentsBatch(
		context.Background(), "rr_1", "owner-a", 3, "repo-1", []string{"scope-1"}, 500)
	if err != nil || shared != 3 || unroutable != 2 {
		t.Fatalf("DeleteSharedIntentsBatch = %d, %d, %v", shared, unroutable, err)
	}
	if len(fake.queries) != 2 ||
		!strings.Contains(fake.queries[0], "shared_projection_intents") ||
		!strings.Contains(fake.queries[1], "shared_projection_unroutable_intents") ||
		!strings.Contains(fake.queries[0], "i.repository_id = $4 OR i.scope_id = ANY($5)") ||
		!strings.Contains(fake.queries[0], "FOR UPDATE") ||
		!strings.Contains(fake.queries[0], "jsonb_set") ||
		!strings.Contains(fake.queries[0], "lease_epoch = $3") ||
		!strings.Contains(fake.queries[0], "LIMIT $6") {
		t.Fatalf("delete queries = %v", fake.queries)
	}
	if fake.args[0][0] != "rr_1" || fake.args[0][1] != "owner-a" || fake.args[0][2] != int64(3) ||
		fake.args[0][3] != "repo-1" || fake.args[0][5] != 500 {
		t.Fatalf("delete args = %v", fake.args[0])
	}
	// Non-positive limits default to 10_000.
	for _, limit := range []int{0, -7} {
		fake = &fakeDB{results: [][][]any{{{int64(0), true}}, {{int64(0), true}}}}
		if _, _, err := retirement.NewStore(fake).DeleteSharedIntentsBatch(context.Background(), "rr_1", "owner-a", 3, "repo-1", []string{"scope-1"}, limit); err != nil {
			t.Fatalf("default limit %d: %v", limit, err)
		}
		if fake.args[0][5] != 10_000 || fake.args[1][5] != 10_000 {
			t.Fatalf("default limit args = %v / %v, want 10000", fake.args[0], fake.args[1])
		}
	}
	// Lost lease (lease_held=false or empty rows) reports ErrLeaseLost and stops before the second table.
	fake = &fakeDB{results: [][][]any{{{int64(0), false}}}}
	if _, _, err := retirement.NewStore(fake).DeleteSharedIntentsBatch(context.Background(), "rr_1", "owner-a", 3, "repo-1", []string{"scope-1"}, 1); !errors.Is(err, retirement.ErrLeaseLost) {
		t.Fatalf("lost lease err = %v, want ErrLeaseLost", err)
	}
	if len(fake.queries) != 1 {
		t.Fatalf("lost lease ran %d statements, want 1", len(fake.queries))
	}
	fake = &fakeDB{results: [][][]any{nil}}
	if _, _, err := retirement.NewStore(fake).DeleteSharedIntentsBatch(context.Background(), "rr_1", "owner-a", 3, "repo-1", []string{"scope-1"}, 1); !errors.Is(err, retirement.ErrLeaseLost) {
		t.Fatalf("empty rows err = %v, want ErrLeaseLost", err)
	}
	fake = &fakeDB{results: [][][]any{{{int64(1), true}}, {{int64(0), false}}}}
	if _, _, err := retirement.NewStore(fake).DeleteSharedIntentsBatch(context.Background(), "rr_1", "owner-a", 3, "repo-1", []string{"scope-1"}, 1); !errors.Is(err, retirement.ErrLeaseLost) {
		t.Fatalf("second table lost lease err = %v, want ErrLeaseLost", err)
	}
	// Validation fails closed without issuing a delete.
	fake = &fakeDB{}
	store := retirement.NewStore(fake)
	if _, _, err := store.DeleteSharedIntentsBatch(context.Background(), "", "owner-a", 3, "repo-1", []string{"scope-1"}, 1); err == nil {
		t.Fatal("empty retirement id accepted")
	}
	if _, _, err := store.DeleteSharedIntentsBatch(context.Background(), "rr_1", "", 3, "repo-1", []string{"scope-1"}, 1); err == nil {
		t.Fatal("empty lease owner accepted")
	}
	if _, _, err := store.DeleteSharedIntentsBatch(context.Background(), "rr_1", "owner-a", 3, " ", []string{"scope-1"}, 1); err == nil {
		t.Fatal("empty repo id accepted")
	}
	if _, _, err := store.DeleteSharedIntentsBatch(context.Background(), "rr_1", "owner-a", 3, "repo-1", nil, 1); err == nil {
		t.Fatal("empty scope ids accepted")
	}
	if _, _, err := store.DeleteSharedIntentsBatch(context.Background(), "rr_1", "owner-a", 3, "repo-1", []string{"scope-1", " "}, 1); err == nil {
		t.Fatal("blank scope id accepted")
	}
	if len(fake.queries) != 0 {
		t.Fatalf("validation issued deletes: %v", fake.queries)
	}
	// Query, Scan, and Rows.Err errors wrap; a first-statement error stops before the second.
	queryErr := errors.New("delete boom")
	fake = &fakeDB{queryErrs: []error{queryErr}}
	if _, _, err := retirement.NewStore(fake).DeleteSharedIntentsBatch(context.Background(), "rr_1", "owner-a", 3, "repo-1", []string{"scope-1"}, 1); !errors.Is(err, queryErr) {
		t.Fatalf("first delete wrap = %v", err)
	}
	if len(fake.queries) != 1 {
		t.Fatalf("first delete error still ran %d statements", len(fake.queries))
	}
	fake = &fakeDB{results: [][][]any{{{int64(1), true}}}, queryErrs: []error{nil, queryErr}}
	if _, _, err := retirement.NewStore(fake).DeleteSharedIntentsBatch(context.Background(), "rr_1", "owner-a", 3, "repo-1", []string{"scope-1"}, 1); !errors.Is(err, queryErr) {
		t.Fatalf("second delete wrap = %v", err)
	}
	fake = &fakeDB{results: [][][]any{{{"bad-arity"}}}}
	if _, _, err := retirement.NewStore(fake).DeleteSharedIntentsBatch(context.Background(), "rr_1", "owner-a", 3, "repo-1", []string{"scope-1"}, 1); !errors.Is(err, errFakeScanArity) {
		t.Fatalf("scan wrap = %v", err)
	}
	rErr := errors.New("rows broken")
	if _, _, err := retirement.NewStore(&fakeDB{rowsErr: rErr}).DeleteSharedIntentsBatch(context.Background(), "rr_1", "owner-a", 3, "repo-1", []string{"scope-1"}, 1); !errors.Is(err, rErr) {
		t.Fatalf("pre-scan rowsErr = %v", err)
	}
	if _, _, err := retirement.NewStore(&fakeDB{results: [][][]any{{{int64(1), true}}}, rowsErr: rErr}).DeleteSharedIntentsBatch(context.Background(), "rr_1", "owner-a", 3, "repo-1", []string{"scope-1"}, 1); !errors.Is(err, rErr) {
		t.Fatalf("post-scan rowsErr = %v", err)
	}
}
