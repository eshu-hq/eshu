// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backendconformance

import "testing"

// TestDifferentialRecorderStreamingDoesNotRetain pins the bounded-memory
// contract (#12106): a recorder streaming through OnRecord (the
// graph/capture session shape) must not also retain every record in
// memory, or a long-running API with capture on grows without bound.
// The stream still receives every record, and Added counts them.
func TestDifferentialRecorderStreamingDoesNotRetain(t *testing.T) {
	t.Parallel()
	streamed := 0
	recorder := NewDifferentialRecorder()
	recorder.OnRecord = func(DifferentialRecord) { streamed++ }
	const total = 1000
	for i := 0; i < total; i++ {
		recorder.Add(DifferentialRecord{Backend: "neo4j"})
	}
	if streamed != total {
		t.Fatalf("streamed records = %d, want %d", streamed, total)
	}
	if got := len(recorder.Records()); got != 0 {
		t.Fatalf("retained records = %d, want 0 in streaming mode", got)
	}
	if got := recorder.Added(); got != total {
		t.Fatalf("Added() = %d, want %d", got, total)
	}
}

// TestDifferentialRecorderInMemoryRetains pins the other half: a recorder
// with no stream keeps retaining for Records() callers (unit tests and
// the live differential harness), and Added matches the retained count.
func TestDifferentialRecorderInMemoryRetains(t *testing.T) {
	t.Parallel()
	recorder := NewDifferentialRecorder()
	recorder.Add(DifferentialRecord{Backend: "neo4j"})
	recorder.Add(DifferentialRecord{Backend: "neo4j"})
	if got := len(recorder.Records()); got != 2 {
		t.Fatalf("retained records = %d, want 2 without a stream", got)
	}
	if got := recorder.Added(); got != 2 {
		t.Fatalf("Added() = %d, want 2", got)
	}
}
