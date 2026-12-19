// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"database/sql"
	"log/slog"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

type fakeScopeRetireWriteRows struct{}

func (fakeScopeRetireWriteRows) RunCypherWriteRows(_ context.Context, _ string, _ map[string]any) ([]map[string]any, error) {
	return nil, nil
}

func TestScopeRetirementRunnerForRequiresGraphWriteRowsRunner(t *testing.T) {
	t.Parallel()

	db := postgres.SQLDB{DB: &sql.DB{}}
	if got := scopeRetirementRunnerFor(db, nil, nil, slog.Default()); got != nil {
		t.Fatalf("scopeRetirementRunnerFor(nil graph candidate) = %#v, want nil", got)
	}
	if got := scopeRetirementRunnerFor(db, struct{}{}, nil, slog.Default()); got != nil {
		t.Fatalf("scopeRetirementRunnerFor(non-writer candidate) = %#v, want nil", got)
	}
	got := scopeRetirementRunnerFor(db, fakeScopeRetireWriteRows{}, nil, slog.Default())
	if got == nil {
		t.Fatal("scopeRetirementRunnerFor(valid writer) = nil, want non-nil runner")
	}
	if got.GraphRetractor == nil {
		t.Fatal("scopeRetirementRunnerFor(valid writer) returned runner with nil GraphRetractor")
	}
}
