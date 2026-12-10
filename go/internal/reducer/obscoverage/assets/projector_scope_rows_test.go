// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package assets

import (
	"context"
	"errors"
	"testing"

	pgobs "github.com/eshu-hq/eshu/go/internal/storage/postgres/observabilityassets"
)

// scopeRowsWriter answers the #12436 zero-refresh probe.
type scopeRowsWriter struct {
	has     bool
	err     error
	scopeID string
}

func (w *scopeRowsWriter) ReplaceScopeGeneration(context.Context, pgobs.GenerationWrite) (pgobs.WriteResult, error) {
	return pgobs.WriteResult{}, errors.New("unexpected write")
}

func (w *scopeRowsWriter) ScopeHasRows(_ context.Context, scopeID string) (bool, error) {
	w.scopeID = scopeID
	return w.has, w.err
}

// TestProjectorScopeHasRows proves the projector delegates the #12436
// zero-refresh probe to its Writer, passes errors through wrapped, and
// refuses a nil writer.
func TestProjectorScopeHasRows(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	for _, want := range []bool{true, false} {
		writer := &scopeRowsWriter{has: want}
		got, err := NewProjector(writer, nil).ScopeHasRows(ctx, "scope-a")
		if err != nil || got != want || writer.scopeID != "scope-a" {
			t.Fatalf("ScopeHasRows() = %v, %v (scope %q); want %v, nil, scope-a", got, err, writer.scopeID, want)
		}
	}
	boom := errors.New("probe failed")
	if _, err := NewProjector(&scopeRowsWriter{err: boom}, nil).ScopeHasRows(ctx, "scope-a"); !errors.Is(err, boom) {
		t.Fatalf("ScopeHasRows() error = %v, want wrapped %v", err, boom)
	}
	var nilProjector *Projector
	if _, err := nilProjector.ScopeHasRows(ctx, "scope-a"); err == nil {
		t.Fatal("nil Projector ScopeHasRows() error = nil, want error")
	}
}
