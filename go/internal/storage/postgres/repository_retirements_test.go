// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"testing"

	retirementstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/retirement/store"
)

func retirementRoundTripTestRequest() retirementstore.RetirementRequest {
	return retirementstore.RetirementRequest{
		RetirementID:       "rr_test01",
		RepoID:             "git-repo-scope:test",
		ScopeID:            "git-repo-scope:test@main",
		ReasonCode:         retirementstore.RetirementReasonOperatorRetired,
		ReasonHash:         "reason-hash",
		ActorClass:         "operator",
		IdempotencyKeyHash: "key-hash",
	}
}

// TestRetirementTombstoneRoundTripLive proves the tombstone against real
// Postgres: insert opens pending/fenced, a repeated key returns the same row
// without a second row, and a second key for the same open repo is refused.
func TestRetirementTombstoneRoundTripLive(t *testing.T) {
	database, ctx := openIsolatedLiveDB(t, "retire_tombstone",
		"set ESHU_POSTGRES_DSN to run the retirement tombstone Postgres proof")
	store := retirementstore.NewRetirementStore(SQLDB{DB: database})

	req := retirementRoundTripTestRequest()
	first, err := store.InsertPending(ctx, req)
	if err != nil {
		t.Fatalf("InsertPending: %v", err)
	}
	if first.State != retirementstore.RetirementStatePending || first.Phase != retirementstore.RetirementPhaseFenced {
		t.Fatalf("record = %s/%s, want pending/fenced", first.State, first.Phase)
	}

	open, err := store.GetOpen(ctx, req.RepoID)
	if err != nil {
		t.Fatalf("GetOpen: %v", err)
	}
	if open == nil || open.RetirementID != first.RetirementID {
		t.Fatalf("open = %+v, want retirement %s", open, first.RetirementID)
	}

	repeat, err := store.InsertPending(ctx, req)
	if err != nil {
		t.Fatalf("idempotent repeat InsertPending: %v", err)
	}
	if repeat.RetirementID != first.RetirementID {
		t.Fatalf("repeat id = %s, want %s (same row, no duplicate)", repeat.RetirementID, first.RetirementID)
	}

	second := req
	second.IdempotencyKeyHash = "other-key"
	second.RetirementID = "rr_test02"
	if _, err := store.InsertPending(ctx, second); err == nil {
		t.Fatalf("second open retirement for one repo succeeded, want refusal")
	}

	preview, err := store.Preview(ctx, req.RepoID, []string{req.ScopeID})
	if err != nil {
		t.Fatalf("Preview: %v", err)
	}
	if preview.Generations != 0 || preview.FactWorkItems != 0 ||
		preview.ContentFiles != 0 || preview.SharedIntents != 0 ||
		preview.UnroutableIntents != 0 || preview.DeadLetters != 0 {
		t.Fatalf("preview on empty scope = %+v, want zeros", preview)
	}
}

func TestPageRetirementIsComplete(t *testing.T) {
	t.Parallel()

	cases := []struct {
		state string
		want  bool
	}{
		{state: retirementstore.RetirementStateComplete, want: true},
		{state: retirementstore.RetirementStatePending, want: false},
		{state: retirementstore.RetirementStateFailed, want: false},
		{state: "", want: false},
	}
	for _, tc := range cases {
		got := (retirementstore.PageRetirement{State: tc.state}).IsComplete()
		if got != tc.want {
			t.Errorf("retirementstore.PageRetirement{State: %q}.IsComplete() = %v, want %v", tc.state, got, tc.want)
		}
	}
}
