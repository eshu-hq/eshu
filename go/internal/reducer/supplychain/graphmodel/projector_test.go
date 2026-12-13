// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graphmodel

import (
	"context"
	"errors"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

type recordingWriter struct {
	writes []Write
	stats  WriteStats
	err    error
}

func (w *recordingWriter) record(write Write) (WriteStats, error) {
	w.writes = append(w.writes, write)
	return w.stats, w.err
}

func (w *recordingWriter) WriteSBOMAttestationGraph(_ context.Context, write Write) (WriteStats, error) {
	return w.record(write)
}

func (w *recordingWriter) WriteCICDGraph(_ context.Context, write Write) (WriteStats, error) {
	return w.record(write)
}

func (w *recordingWriter) WriteSecurityAlertGraph(_ context.Context, write Write) (WriteStats, error) {
	return w.record(write)
}

func TestProjectorWritesEachFamily(t *testing.T) {
	writer := &recordingWriter{stats: WriteStats{NodesCreated: 1, EdgesCreated: 2}}
	p := NewProjector(writer, nil)
	ctx := context.Background()
	got, err := p.ProjectCICD(ctx, CICDInput{ScopeID: testScope, GenerationID: testGen, Envelopes: []facts.Envelope{ciRun("1", "repo", 1)}})
	if err != nil || got != writer.stats {
		t.Fatalf("ProjectCICD = %#v, %v", got, err)
	}
	if _, err := p.ProjectSBOMAttestation(ctx, SBOMInput{ScopeID: testScope, GenerationID: testGen, Envelopes: []facts.Envelope{sbomDoc("d", 1)}}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.ProjectSecurityAlerts(ctx, SecurityAlertInput{ScopeID: testScope, GenerationID: testGen, Envelopes: []facts.Envelope{dependencyAlertFact("7", 1)}}); err != nil {
		t.Fatal(err)
	}
	families := []string{}
	for _, w := range writer.writes {
		families = append(families, w.Family)
	}
	want := []string{FamilyCICD, FamilySBOMAttestation, FamilySecurityAlert}
	if len(families) != 3 || families[0] != want[0] || families[1] != want[1] || families[2] != want[2] {
		t.Fatalf("families = %v", families)
	}
}

func TestProjectorSkipsEmptyBuildAndWrapsErrors(t *testing.T) {
	writer := &recordingWriter{}
	p := NewProjector(writer, nil)
	if _, err := p.ProjectCICD(context.Background(), CICDInput{ScopeID: testScope, GenerationID: testGen}); err != nil {
		t.Fatal(err)
	}
	if len(writer.writes) != 0 {
		t.Fatal("an empty build must not call the graph")
	}

	sentinel := errors.New("neo4j unavailable")
	writer.err = sentinel
	_, err := p.ProjectCICD(context.Background(), CICDInput{ScopeID: testScope, GenerationID: testGen, Envelopes: []facts.Envelope{ciRun("1", "repo", 1)}})
	if !errors.Is(err, sentinel) {
		t.Fatalf("err = %v, want wrapped sentinel", err)
	}

	if _, err := (&Projector{}).ProjectCICD(context.Background(), CICDInput{}); err == nil {
		t.Fatal("a nil writer must fail")
	}
}
