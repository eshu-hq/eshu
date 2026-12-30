// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projector

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/eshu-hq/eshu/go/internal/projector"
	"github.com/eshu-hq/eshu/go/internal/projector/failure"
	"github.com/eshu-hq/eshu/go/internal/projector/runtime"
	"github.com/eshu-hq/eshu/go/internal/scope"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	postgresdb "github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// This file holds the ProjectorQueue Ack/Fail lifecycle unit tests. The
// sibling Heartbeat tests and the recordingExecQueryer test fixtures live in
// projector_queue_heartbeat_test.go — split out (#4450) to keep both files
// under the repo's 500-line cap after the exponential-backoff-with-jitter
// change added assertions and comments to several retry tests.

// waitingWakeCountRows stubs the one-row (reopened, cleared) result of a
// #10876 waiting-wake statement for hermetic Ack/activation tests.
type waitingWakeCountRows struct {
	reopened, cleared int64
	done              bool
}

func (r *waitingWakeCountRows) Next() bool   { ok := !r.done; r.done = true; return ok }
func (r *waitingWakeCountRows) Err() error   { return nil }
func (r *waitingWakeCountRows) Close() error { return nil }
func (r *waitingWakeCountRows) Scan(dest ...any) error {
	*dest[0].(*int64) = r.reopened
	*dest[1].(*int64) = r.cleared
	return nil
}

func TestProjectorQueueAckPromotesGenerationAndSupersedesPriorActive(t *testing.T) {
	t.Parallel()

	db := &recordingExecQueryer{queryRows: []postgresdb.Rows{&recordingRows{}, &waitingWakeCountRows{}}}
	queue := NewProjectorQueue(db, "projector-1", 30*time.Second)
	queue.Now = func() time.Time {
		return time.Date(2026, time.April, 12, 14, 30, 0, 0, time.UTC)
	}

	work := projector.ScopeGenerationWork{
		WorkItemID: "work-under-test",
		Scope:      scope.IngestionScope{ScopeID: "scope-123"},
		Generation: scope.ScopeGeneration{
			GenerationID: "generation-456",
		},
	}

	if err := queue.Ack(context.Background(), work, runtime.Result{}); err != nil {
		t.Fatalf("Ack() error = %v, want nil", err)
	}

	if got, want := db.beginCalls, 1; got != want {
		t.Fatalf("begin count = %d, want %d", got, want)
	}
	if got, want := len(db.execs), 8; got != want {
		t.Fatalf("exec count = %d, want %d", got, want)
	}
	if !strings.Contains(db.execs[0].query, "set_config('lock_timeout', $1, true)") ||
		len(db.execs[0].args) != 1 || db.execs[0].args[0] != "2000ms" {
		t.Fatalf("Ack first statement = %q %v, want transaction-local 2s lock_timeout", db.execs[0].query, db.execs[0].args)
	}

	checks := []struct {
		query string
		want  []string
	}{
		{
			query: db.execs[1].query,
			want: []string{
				"UPDATE ingestion_scopes",
				"active_generation_id = $3",
			},
		},
		{
			query: db.execs[2].query,
			want: []string{
				"UPDATE fact_work_items",
				"status = 'succeeded'",
				"attempt_count = $5",
			},
		},
		{
			query: db.execs[3].query,
			want: []string{
				"UPDATE fact_work_items AS stale",
				"status = 'superseded'",
				"stale.status IN ('pending', 'retrying', 'failed', 'dead_letter')",
			},
		},
		{
			query: db.execs[4].query,
			want: []string{
				"UPDATE scope_generations",
				"status = 'superseded'",
				"generation_id <> $3",
				"status = 'active'",
			},
		},
		{
			query: db.execs[5].query,
			want: []string{
				"UPDATE scope_generations",
				"status = 'active'",
				"activated_at = COALESCE(activated_at, $1)",
			},
		},
		{
			// #7584: the activation obligation commits with the activation.
			query: db.execs[6].query,
			want: []string{
				"INSERT INTO activation_obligations (scope_id, generation_id, work_item_id)",
				"ON CONFLICT (scope_id, generation_id) DO UPDATE",
				"WHERE activation_obligations.state = 'obsolete'",
			},
		},
		{
			// #7635: the producer activation obligation commits with the
			// activation, owed unconditionally; the settle retires
			// generations without producer evidence.
			query: db.execs[7].query,
			want: []string{
				"INSERT INTO producer_activation_obligations (scope_id, generation_id, work_item_id)",
				"ON CONFLICT (scope_id, generation_id) DO UPDATE",
				"WHERE producer_activation_obligations.state = 'obsolete'",
			},
		},
	}
	if args := db.execs[6].args; len(args) != 3 || args[0] != "scope-123" ||
		args[1] != "generation-456" || args[2] != "projector_scope-123_generation-456" {
		t.Fatalf("Ack() obligation args = %v, want exact scope, generation and projector work item", args)
	}
	if args := db.execs[7].args; len(args) != 3 || args[0] != "scope-123" ||
		args[1] != "generation-456" || args[2] != "projector_scope-123_generation-456" {
		t.Fatalf("Ack() producer obligation args = %v, want exact scope, generation and projector work item", args)
	}
	for _, check := range checks {
		for _, want := range check.want {
			if !strings.Contains(check.query, want) {
				t.Fatalf("Ack() query missing %q:\n%s", want, check.query)
			}
		}
	}
	// #10876: the activation reopens parked generation_active waits in the
	// same transaction. The delta-baseline fence query runs first; the wake
	// is the waiting-table query.
	var wake *struct {
		query string
		args  []any
	}
	for i := range db.queries {
		if strings.Contains(db.queries[i].query, "reducer_waiting_items") {
			wake = &struct {
				query string
				args  []any
			}{db.queries[i].query, db.queries[i].args}
		}
	}
	if wake == nil {
		t.Fatalf("Ack() runs no waiting-table wake query (%d queries)", len(db.queries))
	}
	if len(wake.args) != 3 || wake.args[1] != "generation_active" {
		t.Fatalf("Ack() wake args = %v, want (now, generation_active, key)", wake.args)
	}
}

func TestProjectorQueueFailMarksGenerationFailedWithoutClearingOtherActiveGeneration(t *testing.T) {
	t.Parallel()

	db := &recordingExecQueryer{}
	queue := NewProjectorQueue(db, "projector-1", 30*time.Second)
	queue.Now = func() time.Time {
		return time.Date(2026, time.April, 12, 14, 30, 0, 0, time.UTC)
	}

	work := projector.ScopeGenerationWork{
		WorkItemID: "work-under-test",
		Scope:      scope.IngestionScope{ScopeID: "scope-123"},
		Generation: scope.ScopeGeneration{
			GenerationID: "generation-456",
		},
	}

	if err := queue.Fail(context.Background(), work, errProjectionFailed); err != nil {
		t.Fatalf("Fail() error = %v, want nil", err)
	}

	if got, want := len(db.execs), 1; got != want {
		t.Fatalf("exec count = %d, want %d", got, want)
	}

	query := db.execs[0].query
	for _, want := range []string{
		"UPDATE scope_generations",
		"status = 'failed'",
		"UPDATE ingestion_scopes",
		"active_generation_id = CASE",
		"UPDATE fact_work_items",
		"status = 'dead_letter'",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("Fail() query missing %q:\n%s", want, query)
		}
	}
	// #11015: the terminal Fail reopens parked generation_active waits for
	// the retired generation; the retry path (sibling Fail tests) wakes
	// nothing. The wake is the waiting-table query.
	var wake *recordedExecCall
	for i := range db.queries {
		if strings.Contains(db.queries[i].query, "reducer_waiting_items") {
			wake = &db.queries[i]
		}
	}
	if wake == nil {
		t.Fatalf("Fail() runs no waiting-table wake query (%d queries)", len(db.queries))
	}
	if len(wake.args) != 3 || wake.args[1] != "generation_active" {
		t.Fatalf("Fail() wake args = %v, want (now, generation_active, key)", wake.args)
	}
}

func TestProjectorQueueFailRetriesRetryableErrorWithinAttemptBudget(t *testing.T) {
	t.Parallel()

	db := &recordingExecQueryer{}
	queue := NewProjectorQueue(db, "projector-1", 30*time.Second)
	queue.RetryDelay = 2 * time.Minute
	queue.MaxAttempts = 3
	queue.Now = func() time.Time {
		return time.Date(2026, time.April, 12, 14, 30, 0, 0, time.UTC)
	}

	work := projector.ScopeGenerationWork{
		WorkItemID: "work-under-test",
		Scope:      scope.IngestionScope{ScopeID: "scope-123"},
		Generation: scope.ScopeGeneration{
			GenerationID: "generation-456",
		},
		AttemptCount: 1,
	}

	if err := queue.Fail(context.Background(), work, &retryableTestError{message: "transient projector failure"}); err != nil {
		t.Fatalf("Fail() error = %v, want nil", err)
	}

	if got, want := len(db.execs), 1; got != want {
		t.Fatalf("exec count = %d, want %d", got, want)
	}

	query := db.execs[0].query
	for _, want := range []string{
		"UPDATE fact_work_items",
		"status = 'retrying'",
		"next_attempt_at = $5",
		"visible_at = $5",
		"failure_class = $2",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("Fail() retry query missing %q:\n%s", want, query)
		}
	}

	if got, want := db.execs[0].args[1], "projection_retryable"; got != want {
		t.Fatalf("failure class = %v, want %v", got, want)
	}
	// Exponential backoff (#4450): AttemptCount=1 doubles RetryDelay to 4m
	// (baseDelay*(1<<attempt)); JitterFraction is unset (0) so this stays
	// deterministic with no added jitter term.
	if got, want := db.execs[0].args[4], queue.Now().Add(2*queue.RetryDelay); got != want {
		t.Fatalf("next attempt = %v, want %v", got, want)
	}
	// #11015: the retry path keeps the generation pending and wakes nothing.
	for _, q := range db.queries {
		if strings.Contains(q.query, "reducer_waiting_items") {
			t.Fatalf("retry Fail() runs a waiting-table wake query, want none")
		}
	}
}

func TestProjectorQueueFailSanitizesFailureTextForPostgres(t *testing.T) {
	t.Parallel()

	db := &recordingExecQueryer{}
	queue := NewProjectorQueue(db, "projector-1", 30*time.Second)
	work := projector.ScopeGenerationWork{
		WorkItemID: "work-under-test",
		Scope:      scope.IngestionScope{ScopeID: "scope-123"},
		Generation: scope.ScopeGeneration{
			GenerationID: "generation-456",
		},
	}

	raw := "bad\x00" + string([]byte{0xff}) + "message"
	if err := queue.Fail(context.Background(), work, errors.New(raw)); err != nil {
		t.Fatalf("Fail() error = %v, want nil", err)
	}
	if got, want := len(db.execs), 1; got != want {
		t.Fatalf("exec count = %d, want %d", got, want)
	}

	// arg[2] is the failure message; arg[3] is the structured triage details.
	// Both must be NUL-free and valid UTF-8 so Postgres accepts them.
	for _, idx := range []int{2, 3} {
		got, _ := db.execs[0].args[idx].(string)
		if strings.Contains(got, "\x00") {
			t.Fatalf("failure arg[%d] contains NUL: %q", idx, got)
		}
		if !utf8.ValidString(got) {
			t.Fatalf("failure arg[%d] is not valid UTF-8: %q", idx, got)
		}
	}

	// The message field is exactly the sanitized cause text.
	if got, _ := db.execs[0].args[2].(string); got != "badmessage" {
		t.Fatalf("failure message arg = %q, want %q", got, "badmessage")
	}
	// The triage details field carries the structured triage classification.
	if got, _ := db.execs[0].args[3].(string); !strings.Contains(got, "triage=") {
		t.Fatalf("failure details arg = %q, want it to contain triage classification", got)
	}
}

func TestProjectorQueueFailLifecycleRetriesGraphWriteTimeoutWithinAttemptBudget(t *testing.T) {
	t.Parallel()

	db := &recordingExecQueryer{}
	queue := NewProjectorQueue(db, "projector-1", 30*time.Second)
	queue.Now = func() time.Time {
		return time.Date(2026, time.April, 12, 14, 30, 0, 0, time.UTC)
	}
	work := projector.ScopeGenerationWork{
		WorkItemID: "work-under-test",
		Scope:      scope.IngestionScope{ScopeID: "scope-123"},
		Generation: scope.ScopeGeneration{
			GenerationID: "generation-456",
		},
		AttemptCount: 1,
	}
	cause := sourcecypher.GraphWriteTimeoutError{
		Operation:   "neo4j execute group timed out",
		Timeout:     30 * time.Second,
		TimeoutHint: "ESHU_CANONICAL_WRITE_TIMEOUT",
		Summary:     "phase=files rows=100 chunk=21/24",
		Cause:       context.DeadlineExceeded,
	}

	if err := queue.Fail(context.Background(), work, cause); err != nil {
		t.Fatalf("Fail() error = %v, want nil", err)
	}

	if !strings.Contains(db.execs[0].query, "status = 'retrying'") {
		t.Fatalf("timeout should retry within attempt budget, query:\n%s", db.execs[0].query)
	}
	if got, want := db.execs[0].args[1], "projection_retryable"; got != want {
		t.Fatalf("failure class = %v, want %v", got, want)
	}
	if got, want := db.execs[0].args[3], "phase=files rows=100 chunk=21/24"; got != want {
		t.Fatalf("failure details = %v, want %v", got, want)
	}
	// Exponential backoff (#4450): AttemptCount=1 doubles the 30s default base
	// delay to 60s (baseDelay*(1<<attempt)); JitterFraction is unset (0) so
	// this stays deterministic with no added jitter term.
	if got, want := db.execs[0].args[4], queue.Now().Add(60*time.Second); got != want {
		t.Fatalf("next attempt = %v, want %v", got, want)
	}
}

func TestProjectorQueueFailMarksRetryableErrorTerminalWhenAttemptBudgetExhausted(t *testing.T) {
	t.Parallel()

	db := &recordingExecQueryer{}
	queue := NewProjectorQueue(db, "projector-1", 30*time.Second)
	queue.MaxAttempts = 2
	queue.Now = func() time.Time {
		return time.Date(2026, time.April, 12, 14, 30, 0, 0, time.UTC)
	}

	work := projector.ScopeGenerationWork{
		WorkItemID: "work-under-test",
		Scope:      scope.IngestionScope{ScopeID: "scope-123"},
		Generation: scope.ScopeGeneration{
			GenerationID: "generation-456",
		},
		AttemptCount: 2,
	}

	if err := queue.Fail(context.Background(), work, &retryableTestError{message: "still broken"}); err != nil {
		t.Fatalf("Fail() error = %v, want nil", err)
	}

	if got, want := len(db.execs), 1; got != want {
		t.Fatalf("exec count = %d, want %d", got, want)
	}

	query := db.execs[0].query
	for _, want := range []string{
		"UPDATE scope_generations",
		"status = 'failed'",
		"UPDATE fact_work_items",
		"status = 'dead_letter'",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("Fail() terminal query missing %q:\n%s", want, query)
		}
	}
}

// TestProjectorQueueFailDeadLettersWithTriageClass proves that when a
// non-Retryable failure is dead-lettered, the durable failure_class carries an
// operator-facing triage class (input_invalid / projection_bug / …) instead of
// the coarse "projection_failed" fallback. This is the dead-letter-triage
// surface for issue #3502 and the live wiring of failure.ClassifyFailure that
// issue #3514 flagged as dead.
func TestProjectorQueueFailDeadLettersWithTriageClass(t *testing.T) {
	t.Parallel()

	db := &recordingExecQueryer{}
	queue := NewProjectorQueue(db, "projector-1", 30*time.Second)
	queue.Now = func() time.Time {
		return time.Date(2026, time.April, 12, 14, 30, 0, 0, time.UTC)
	}

	work := projector.ScopeGenerationWork{
		WorkItemID: "work-under-test",
		Scope:      scope.IngestionScope{ScopeID: "scope-123"},
		Generation: scope.ScopeGeneration{GenerationID: "generation-456"},
	}

	// A non-Retryable input-validation failure must be triaged as input_invalid.
	cause := failure.NewInputValidationError("bad scope_id in fact payload")
	if err := queue.Fail(context.Background(), work, cause); err != nil {
		t.Fatalf("Fail() error = %v, want nil", err)
	}

	if got, want := len(db.execs), 1; got != want {
		t.Fatalf("exec count = %d, want %d", got, want)
	}
	if !strings.Contains(db.execs[0].query, "status = 'dead_letter'") {
		t.Fatalf("Fail() should dead-letter, query:\n%s", db.execs[0].query)
	}
	gotClass, _ := db.execs[0].args[1].(string)
	if gotClass != string(failure.TriageClassInputInvalid) {
		t.Fatalf("dead-letter failure_class = %q, want %q", gotClass, failure.TriageClassInputInvalid)
	}
	gotDetails, _ := db.execs[0].args[3].(string)
	if !strings.Contains(gotDetails, "disposition=non_retryable") {
		t.Fatalf("dead-letter details = %q, want disposition=non_retryable", gotDetails)
	}
}

// TestProjectorQueueFailDeadLettersRetryExhaustedWithTriageClass proves a
// Retryable cause that exhausted its attempt budget is dead-lettered as
// retry_exhausted (the transient bucket), so an operator can distinguish a
// transient pileup from a terminal defect.
func TestProjectorQueueFailDeadLettersRetryExhaustedWithTriageClass(t *testing.T) {
	t.Parallel()

	db := &recordingExecQueryer{}
	queue := NewProjectorQueue(db, "projector-1", 30*time.Second)
	queue.MaxAttempts = 2
	queue.Now = func() time.Time {
		return time.Date(2026, time.April, 12, 14, 30, 0, 0, time.UTC)
	}

	work := projector.ScopeGenerationWork{
		WorkItemID:   "work-under-test",
		Scope:        scope.IngestionScope{ScopeID: "scope-123"},
		Generation:   scope.ScopeGeneration{GenerationID: "generation-456"},
		AttemptCount: 2,
	}

	if err := queue.Fail(context.Background(), work, &retryableTestError{message: "still broken"}); err != nil {
		t.Fatalf("Fail() error = %v, want nil", err)
	}

	if !strings.Contains(db.execs[0].query, "status = 'dead_letter'") {
		t.Fatalf("exhausted Retryable should dead-letter, query:\n%s", db.execs[0].query)
	}
	gotClass, _ := db.execs[0].args[1].(string)
	if gotClass != string(failure.TriageClassRetryExhausted) {
		t.Fatalf("dead-letter failure_class = %q, want %q", gotClass, failure.TriageClassRetryExhausted)
	}
}
