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
	probe        ScopeProbe
	err          error
	scopeID      string
	generationID string
}

func (w *scopeRowsWriter) ReplaceScopeGeneration(context.Context, pgobs.GenerationWrite) (pgobs.WriteResult, error) {
	return pgobs.WriteResult{}, errors.New("unexpected write")
}

func (w *scopeRowsWriter) ProbeScope(_ context.Context, scopeID, generationID string) (ScopeProbe, error) {
	w.scopeID, w.generationID = scopeID, generationID
	return w.probe, w.err
}

// TestProjectorProbeScope proves the projector delegates the #12436
// zero-refresh probe to its Writer with the scope and generation, returns
// the writer's answer unchanged (rows and superseded alike), passes errors
// through wrapped, and refuses a nil writer.
func TestProjectorProbeScope(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	for _, want := range []ScopeProbe{
		{HasRows: true, ActiveGenerationID: "gen-2"},
		{ActiveGenerationID: "gen-2"},
		{HasRows: true, ActiveGenerationID: "gen-3", Superseded: true},
	} {
		writer := &scopeRowsWriter{probe: want}
		got, err := NewProjector(writer, nil).ProbeScope(ctx, "scope-a", "gen-2")
		if err != nil || got != want || writer.scopeID != "scope-a" || writer.generationID != "gen-2" {
			t.Fatalf("ProbeScope() = %+v, %v (scope %q gen %q); want %+v, nil, scope-a, gen-2", got, err, writer.scopeID, writer.generationID, want)
		}
	}
	boom := errors.New("probe failed")
	if _, err := NewProjector(&scopeRowsWriter{err: boom}, nil).ProbeScope(ctx, "scope-a", "gen-2"); !errors.Is(err, boom) {
		t.Fatalf("ProbeScope() error = %v, want wrapped %v", err, boom)
	}
	var nilProjector *Projector
	if _, err := nilProjector.ProbeScope(ctx, "scope-a", "gen-2"); err == nil {
		t.Fatal("nil Projector ProbeScope() error = nil, want error")
	}
}
