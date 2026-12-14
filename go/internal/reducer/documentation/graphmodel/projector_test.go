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
	err    error
}

func (r *recordingWriter) WriteDocumentGraph(_ context.Context, w Write) (WriteStats, error) {
	r.writes = append(r.writes, w)
	return WriteStats{NodesCreated: len(w.Documents)}, r.err
}

func TestProjectorWritesTheBuiltDocumentGraph(t *testing.T) {
	writer := &recordingWriter{}
	stats, err := (&Projector{Writer: writer}).Project(context.Background(), []facts.Envelope{
		documentFact("doc-1", "https://a.invalid", 1, t0, false),
	}, "scope-1", "gen-2", DeltaDocuments{})
	if err != nil || len(writer.writes) != 1 || stats.NodesCreated != 1 {
		t.Fatalf("err = %v writes = %d stats = %+v", err, len(writer.writes), stats)
	}
	if writer.writes[0].ScopeID != "scope-1" || writer.writes[0].Sweep == nil {
		t.Fatalf("write = %+v", writer.writes[0])
	}
}

func TestProjectorSkipsAGenerationWithoutDocuments(t *testing.T) {
	writer := &recordingWriter{}
	if _, err := (&Projector{Writer: writer}).Project(context.Background(), nil, "scope-1", "gen-2", DeltaDocuments{}); err != nil {
		t.Fatal(err)
	}
	if len(writer.writes) != 0 {
		t.Fatalf("writes = %d, want none", len(writer.writes))
	}
}

func TestProjectorWrapsWriterErrors(t *testing.T) {
	sentinel := errors.New("neo4j down")
	_, err := (&Projector{Writer: &recordingWriter{err: sentinel}}).Project(context.Background(), []facts.Envelope{
		documentFact("doc-1", "", 1, t0, false),
	}, "scope-1", "gen-2", DeltaDocuments{})
	if !errors.Is(err, sentinel) {
		t.Fatalf("err = %v, want wrapped sentinel", err)
	}
}

func TestProjectorRequiresAWriter(t *testing.T) {
	if _, err := (&Projector{}).Project(context.Background(), nil, "s", "g", DeltaDocuments{}); err == nil {
		t.Fatal("nil writer accepted")
	}
}
