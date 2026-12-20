// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backendconformance

import (
	"slices"
	"sync"
)

// DifferentialRecorder collects records in execution order. It is safe for
// concurrent use.
//
// OnRecord, when non-nil, receives every record as it is added, and the
// recorder retains nothing: streaming is the bounded-memory mode (#12106).
// The graph/capture sessions stream records to disk as statements execute,
// so a SIGTERM-killed replay binary loses at most the in-flight statement
// and a long-running process holds no growing slice. Set OnRecord before
// the first Add; records added before it is set stay retained. OnRecord
// must not call back into the recorder. A recorder with no OnRecord
// retains every record for [DifferentialRecorder.Records] callers.
type DifferentialRecorder struct {
	mu       sync.Mutex
	records  []DifferentialRecord
	added    int
	OnRecord func(DifferentialRecord)
}

// NewDifferentialRecorder returns an empty recorder.
func NewDifferentialRecorder() *DifferentialRecorder {
	return &DifferentialRecorder{}
}

// Add appends one record, or streams it without retaining when OnRecord
// is set.
func (r *DifferentialRecorder) Add(record DifferentialRecord) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.added++
	stream := r.OnRecord
	if stream == nil {
		r.records = append(r.records, record)
	}
	r.mu.Unlock()
	// Stream outside the lock: the sink blocks on disk, and holding the
	// recorder lock through that would serialize every capturing statement.
	if stream != nil {
		stream(record)
	}
}

// Added counts every record Add accepted, retained or streamed, so a
// streaming caller can still report how many statements it saw.
func (r *DifferentialRecorder) Added() int {
	if r == nil {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.added
}

// Records returns a copy of the retained records in execution order. In
// streaming mode (OnRecord set) nothing is retained, so Records is empty
// and [DifferentialRecorder.Added] carries the count.
func (r *DifferentialRecorder) Records() []DifferentialRecord {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.records)
}
