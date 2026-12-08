// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// claimAttemptQueryer answers one projector claim with a row carrying the
// scripted attempt_count (column index 9 of the claim projection, matching
// claimConflictRow). The post-claim terminal-wait probe gets no rows.
type claimAttemptQueryer struct {
	attemptCount int
}

func (f *claimAttemptQueryer) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, errors.New("unexpected exec")
}

func (f *claimAttemptQueryer) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	if query == terminalGenerationActiveWaitKeysQuery {
		return &queueFakeRows{}, nil
	}
	row := claimConflictRow()
	row[9] = f.attemptCount
	return &queueFakeRows{rows: [][]any{row}}, nil
}

// TestProjectorQueueClaimKeepsPositiveAttemptCount is the live-boundary
// read gate for attempt monotonicity: the claim statement runs
// attempt_count = work.attempt_count + 1, so a claimed row carries at
// least 1. ProjectorQueue.Claim is reached from cmd/projector,
// cmd/ingester, and cmd/bootstrap-index.
func TestProjectorQueueClaimKeepsPositiveAttemptCount(t *testing.T) {
	t.Parallel()
	queue := NewProjectorQueue(&claimAttemptQueryer{attemptCount: 1}, "projector-1", time.Minute)
	work, ok, err := queue.Claim(context.Background())
	if err != nil {
		t.Fatalf("Claim() error = %v, want nil", err)
	}
	if !ok || work.AttemptCount != 1 {
		t.Fatalf("Claim() = (AttemptCount %d, %v), want claimed attempt 1", work.AttemptCount, ok)
	}
}

// TestProjectorQueueClaimZeroAttemptCountFiresTripwire pins the sensitivity
// of postgres.projector_claim_attempt_positive: a claimed row at
// attempt_count 0 means the claim's monotonic +1 step was lost, so
// invariant.Always must fire. It panics under go test.
func TestProjectorQueueClaimZeroAttemptCountFiresTripwire(t *testing.T) {
	t.Parallel()
	queue := NewProjectorQueue(&claimAttemptQueryer{attemptCount: 0}, "projector-1", time.Minute)
	defer func() {
		r := recover()
		if r == nil {
			t.Error("Claim() with attempt_count 0 did not panic, want postgres.projector_claim_attempt_positive tripwire")
			return
		}
		msg, ok := r.(string)
		if !ok || !strings.Contains(msg, "postgres.projector_claim_attempt_positive") {
			t.Errorf("Claim() panic = %v, want postgres.projector_claim_attempt_positive", r)
		}
	}()
	_, _, _ = queue.Claim(context.Background())
}
