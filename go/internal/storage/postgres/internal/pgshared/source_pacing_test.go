// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pgshared_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

// TestEngagedFor covers the engagement-duration branches.
func TestEngagedFor(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 2, 1, 12, 0, 0, 0, time.UTC)
	engaged := pgshared.SourceLatchState{Engaged: true, EngagedAt: now.Add(-30 * time.Minute)}
	if got := pgshared.EngagedFor(engaged, now); got != 30*time.Minute {
		t.Fatalf("EngagedFor(engaged) = %v, want 30m", got)
	}
	if got := pgshared.EngagedFor(pgshared.SourceLatchState{Engaged: false, EngagedAt: now.Add(-time.Hour)}, now); got != 0 {
		t.Fatalf("EngagedFor(disengaged) = %v, want 0", got)
	}
	if got := pgshared.EngagedFor(pgshared.SourceLatchState{Engaged: true}, now); got != 0 {
		t.Fatalf("EngagedFor(unstamped) = %v, want 0", got)
	}
	future := pgshared.SourceLatchState{Engaged: true, EngagedAt: now.Add(time.Hour)}
	if got := pgshared.EngagedFor(future, now); got != 0 {
		t.Fatalf("EngagedFor(future) = %v, want 0", got)
	}
}

// TestSignalQueriesDifferByBound pins the bounded and unbounded builders apart.
func TestSignalQueriesDifferByBound(t *testing.T) {
	t.Parallel()
	if pgshared.SourceClaimableSignalQuery == pgshared.BoundedSourceSignalQuery() {
		t.Fatal("bounded and unbounded signal queries are identical")
	}
	if pgshared.BoundedSourceSignalQuery() != pgshared.BuildSourceClaimableSignalQuery(true) {
		t.Fatal("BoundedSourceSignalQuery does not build the bounded form")
	}
	if pgshared.SourceClaimableSignalQuery != pgshared.BuildSourceClaimableSignalQuery(false) {
		t.Fatal("SourceClaimableSignalQuery does not build the unbounded form")
	}
}

// TestReadSourceBackpressureLatches covers row mapping and error branches.
func TestReadSourceBackpressureLatches(t *testing.T) {
	t.Parallel()
	stamp := time.Date(2026, 2, 1, 11, 0, 0, 0, time.UTC)
	rows := fake.Rows{Data: [][]any{
		{"git", true, sql.NullTime{Time: stamp, Valid: true}},
		{"aws", false, sql.NullTime{}},
	}}
	latches, err := pgshared.ReadSourceBackpressureLatches(context.Background(), &fake.ExecQueryer{QueryResponses: []fake.Rows{rows}})
	if err != nil {
		t.Fatalf("ReadSourceBackpressureLatches() = %v, want nil", err)
	}
	if !latches["git"].Engaged || !latches["git"].EngagedAt.Equal(stamp) {
		t.Fatalf("git latch = %+v, want engaged at stamp", latches["git"])
	}
	if latches["aws"].Engaged || !latches["aws"].EngagedAt.IsZero() {
		t.Fatalf("aws latch = %+v, want disengaged unstamped", latches["aws"])
	}
	sentinel := errors.New("latch read failed")
	if _, err := pgshared.ReadSourceBackpressureLatches(context.Background(), &fake.ExecQueryer{QueryResponses: []fake.Rows{{FailWith: sentinel}}}); !errors.Is(err, sentinel) {
		t.Fatalf("query error = %v, want sentinel", err)
	}
	iterRows := fake.Rows{Data: [][]any{{"git", true, sql.NullTime{}}}, IterErr: sentinel}
	if _, err := pgshared.ReadSourceBackpressureLatches(context.Background(), &fake.ExecQueryer{QueryResponses: []fake.Rows{iterRows}}); !errors.Is(err, sentinel) {
		t.Fatalf("iteration error = %v, want sentinel", err)
	}
}
