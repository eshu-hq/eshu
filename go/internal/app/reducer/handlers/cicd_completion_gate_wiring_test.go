// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package handlers

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"
)

// TestNewCICDRunCorrelationWriterWiresCompletionOwedMarker proves the
// production writer carries the queue leaf's completion-owed marker
// under the shared work-queue lease owner when the database can open
// the transaction the marker is recorded in (Wave 1A-L3, #13538).
func TestNewCICDRunCorrelationWriterWiresCompletionOwedMarker(t *testing.T) {
	t.Parallel()

	writer := NewCICDRunCorrelationWriter(postgres.SQLDB{})
	if writer.Beginner == nil {
		t.Fatal("writer.Beginner is nil, want the transactional beginner")
	}
	marker, ok := writer.CompletionOwed.(reducerqueue.CICDCompletionOwedMarker)
	if !ok {
		t.Fatalf("writer.CompletionOwed = %T, want reducerqueue.CICDCompletionOwedMarker", writer.CompletionOwed)
	}
	if marker.LeaseOwner != WorkQueueLeaseOwner {
		t.Fatalf("marker.LeaseOwner = %q, want %q", marker.LeaseOwner, WorkQueueLeaseOwner)
	}
}

// TestNewCICDRunCorrelationWriterWithoutBeginnerKeepsAutocommit proves a
// database with no transaction beginner leaves both transactional fields
// unset, so the writer keeps its autocommit behavior instead of
// recording a marker it cannot commit.
func TestNewCICDRunCorrelationWriterWithoutBeginnerKeepsAutocommit(t *testing.T) {
	t.Parallel()

	writer := NewCICDRunCorrelationWriter(&fakeReducerDB{})
	if writer.Beginner != nil {
		t.Fatalf("writer.Beginner = %T, want nil", writer.Beginner)
	}
	if writer.CompletionOwed != nil {
		t.Fatalf("writer.CompletionOwed = %T, want nil", writer.CompletionOwed)
	}
}
