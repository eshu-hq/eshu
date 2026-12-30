// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projector

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/contract/invariant"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"
)

// claimAttemptQueryer answers one projector claim with a row carrying the
// scripted attempt_count (column index 9 of the claim projection, matching
// claimConflictRow). The post-claim terminal-wait probe gets no rows.
// A non-nil rowErr stages a driver iteration failure that surfaces from
// rows.Err after the row scans, mirroring a read that fails mid-stream.
type claimAttemptQueryer struct {
	attemptCount int
	rowErr       error
}

func (f *claimAttemptQueryer) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, errors.New("unexpected exec")
}

func (f *claimAttemptQueryer) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	if query == reducerqueue.TerminalGenerationActiveWaitKeysQuery {
		return &queueFakeRows{}, nil
	}
	row := claimConflictRow()
	row[9] = f.attemptCount
	return &queueFakeRows{rows: [][]any{row}, rowErr: f.rowErr}, nil
}

// TestProjectorQueueClaimKeepsPositiveAttemptCount is the live-boundary
// read gate for attempt positivity: the claim statement runs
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
// attempt_count 0 means the post-claim count was lost, so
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

// TestProjectorQueueClaimRowErrorSkipsAttemptTripwire pins the ordering of
// the claim read validation: a rows.Err failure must surface as the read
// error without firing the attempt-count tripwire, even when the scanned
// row carries attempt_count 0. Firing there would misattribute a failed read
// as a lost increment (and panic in test/tagged builds). Not parallel: it
// installs a counting violation reporter to prove the tripwire stays
// silent on the read-error path.
func TestProjectorQueueClaimRowErrorSkipsAttemptTripwire(t *testing.T) {
	readErr := errors.New("simulated row iteration failure")
	for _, attemptCount := range []int{1, 0} {
		queue := NewProjectorQueue(&claimAttemptQueryer{attemptCount: attemptCount, rowErr: readErr}, "projector-1", time.Minute)
		var reported []string
		invariant.SetViolationReporter(func(name string, _ ...any) { reported = append(reported, name) })
		func() {
			defer invariant.SetViolationReporter(nil)
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("Claim() with rows.Err() failure panicked: %v, want the read error", r)
				}
			}()
			_, _, err := queue.Claim(context.Background())
			if !errors.Is(err, readErr) {
				t.Fatalf("Claim() with rows.Err() failure error = %v, want %v", err, readErr)
			}
		}()
		if len(reported) != 0 {
			t.Fatalf("Claim() with rows.Err() failure reported %v, want no invariant report", reported)
		}
	}
}
