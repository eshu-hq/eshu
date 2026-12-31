// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graph

import (
	"context"
	"database/sql"
	"log/slog"
	"testing"
	"time"

	retirementrunner "github.com/eshu-hq/eshu/go/internal/reducer/retirement/runner"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	retirementstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/retirement/store"
)

type fakeScopeRetireWriteRows struct{}

func (fakeScopeRetireWriteRows) RunCypherWriteRows(_ context.Context, _ string, _ map[string]any) ([]map[string]any, error) {
	return nil, nil
}

func TestScopeRetirementRunnerForRequiresGraphWriteRowsRunner(t *testing.T) {
	t.Parallel()

	db := postgres.SQLDB{DB: &sql.DB{}}
	if got := ScopeRetirementRunnerFor(db, nil, nil, slog.Default()); got != nil {
		t.Fatalf("ScopeRetirementRunnerFor(nil graph candidate) = %#v, want nil", got)
	}
	if got := ScopeRetirementRunnerFor(db, struct{}{}, nil, slog.Default()); got != nil {
		t.Fatalf("ScopeRetirementRunnerFor(non-writer candidate) = %#v, want nil", got)
	}
	got := ScopeRetirementRunnerFor(db, fakeScopeRetireWriteRows{}, nil, slog.Default())
	if got == nil {
		t.Fatal("ScopeRetirementRunnerFor(valid writer) = nil, want non-nil runner")
	}
	if got.Store == nil {
		t.Fatal("ScopeRetirementRunnerFor(valid writer) returned runner with nil Store")
	}
	if got.GraphRetractor == nil {
		t.Fatal("ScopeRetirementRunnerFor(valid writer) returned runner with nil GraphRetractor")
	}
}

func TestRetirementClaimedPurgerRejectsEmptyClaimedPurgeRequest(t *testing.T) {
	t.Parallel()

	adapter := retirementClaimedPurger{purger: retirementstore.NewRetirementPurger(nil, nil)}
	_, err := adapter.PurgeClaimedRetirement(context.Background(), retirementrunner.ClaimedPurgeRequest{
		ClaimUntil: time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC),
	})
	if err == nil {
		t.Fatal("PurgeClaimedRetirement(empty request) error = nil, want validation error")
	}
}
