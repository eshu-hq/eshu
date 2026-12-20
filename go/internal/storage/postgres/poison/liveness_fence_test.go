// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package poison

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/recovery"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type captureExecQueryer struct {
	query string
	args  []any
}

func (c *captureExecQueryer) ExecContext(_ context.Context, _ string, _ ...any) (sql.Result, error) {
	return nil, nil
}

func (c *captureExecQueryer) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	c.query = query
	c.args = append([]any(nil), args...)
	return nil, context.Canceled
}

// TestExcludedRecoveryFailureClasses pins the single-source-of-truth helper
// (#11218): sorted unique union of recovery.UnsafeReplayFailureClasses plus
// operator_skipped, returning an isolated slice on every call.
func TestExcludedRecoveryFailureClasses(t *testing.T) {
	t.Parallel()

	unsafe := recovery.UnsafeReplayFailureClasses()
	wantSet := make(map[string]struct{}, len(unsafe)+1)
	for _, class := range unsafe {
		wantSet[class] = struct{}{}
	}
	wantSet["operator_skipped"] = struct{}{}
	want := make([]string, 0, len(wantSet))
	for class := range wantSet {
		want = append(want, class)
	}
	slices.Sort(want)

	got := ExcludedRecoveryFailureClasses()
	if !slices.Equal(got, want) {
		t.Fatalf("ExcludedRecoveryFailureClasses() = %v, want %v", got, want)
	}
	if !slices.IsSorted(got) {
		t.Fatalf("ExcludedRecoveryFailureClasses() = %v is not sorted", got)
	}

	// Mutating the returned slice must not leak into subsequent calls.
	got[0] = "mutated_class"
	again := ExcludedRecoveryFailureClasses()
	if !slices.Equal(again, want) {
		t.Fatalf("mutating returned slice leaked into subsequent call: got %v, want %v", again, want)
	}
}

// TestRecoverDeadLettersPassesExcludedClassesAsFourthArg pins the Store call
// boundary so $4::text[] always receives ExcludedRecoveryFailureClasses().
func TestRecoverDeadLettersPassesExcludedClassesAsFourthArg(t *testing.T) {
	t.Parallel()

	stub := &captureExecQueryer{}
	store := NewStore(stub)
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	_, err := store.RecoverDeadLetters(context.Background(), Policy{MaxRecoverAttempts: 2, BatchLimit: 50}, now)
	if err == nil {
		t.Fatal("expected stub QueryContext error")
	}
	if stub.query != RecoverDeadLettersQuery {
		t.Fatalf("RecoverDeadLetters executed unexpected query")
	}
	if len(stub.args) != 4 {
		t.Fatalf("len(args) = %d, want 4", len(stub.args))
	}
	classes, ok := stub.args[3].([]string)
	if !ok {
		t.Fatalf("arg $4 type = %T, want []string", stub.args[3])
	}
	if want := ExcludedRecoveryFailureClasses(); !slices.Equal(classes, want) {
		t.Fatalf("arg $4 = %v, want %v", classes, want)
	}
}

// TestRecoverDeadLettersQueryFailureClassFenceSites pins the #11218 arbiter
// ruling: the failure-class fence must appear in all three sites of
// RecoverDeadLettersQuery (poison candidate CTE, poison_locked CTE, and the
// write-time UPDATE WHERE) using COALESCE with an empty-string default against
// ANY($4::text[]), with zero hardcoded failure-class literals and no stage
// filter.
func TestRecoverDeadLettersQueryFailureClassFenceSites(t *testing.T) {
	t.Parallel()

	query := RecoverDeadLettersQuery
	lockedIdx := strings.Index(query, "poison_locked AS (")
	updateIdx := strings.Index(query, "UPDATE fact_work_items AS target")
	whereIdx := strings.Index(query, "WHERE target.work_item_id = ANY(")
	if lockedIdx < 0 || updateIdx < lockedIdx || whereIdx < updateIdx {
		t.Fatalf("unexpected RecoverDeadLettersQuery layout:\n%s", query)
	}

	poisonCTE := query[:lockedIdx]
	lockedCTE := query[lockedIdx:updateIdx]
	updateWhere := query[whereIdx:]

	cases := []struct {
		name    string
		section string
		want    string
	}{
		{
			name:    "poison CTE",
			section: poisonCTE,
			want:    "AND NOT (COALESCE(dead.failure_class, '') = ANY($4::text[]))",
		},
		{
			name:    "poison_locked CTE",
			section: lockedCTE,
			want:    "AND NOT (COALESCE(locked.failure_class, '') = ANY($4::text[]))",
		},
		{
			name:    "UPDATE WHERE",
			section: updateWhere,
			want:    "AND NOT (COALESCE(target.failure_class, '') = ANY($4::text[]))",
		},
	}
	for _, tc := range cases {
		if !strings.Contains(tc.section, tc.want) {
			t.Errorf("%s missing failure-class fence %q:\n%s", tc.name, tc.want, tc.section)
		}
	}

	for _, forbidden := range append([]string{"operator_skipped"}, recovery.UnsafeReplayFailureClasses()...) {
		if strings.Contains(query, "'"+forbidden+"'") {
			t.Errorf("RecoverDeadLettersQuery must not hardcode failure class literal %q; pass via $4::text[]", forbidden)
		}
	}

	for _, stagePred := range []string{"dead.stage =", "locked.stage =", "target.stage ="} {
		if strings.Contains(poisonCTE, stagePred) || strings.Contains(lockedCTE, stagePred) || strings.Contains(updateWhere, stagePred) {
			t.Errorf("RecoverDeadLettersQuery must stay stage-agnostic in WHERE predicates; found %q", stagePred)
		}
	}
}

// TestCountDeadLettersQueryExcludesOnlyOperatorSkipped pins the #11218 gauge
// contract: CountDeadLettersQuery excludes operator_skipped rows via COALESCE
// with an empty-string default, keeps the single-$1 signature, and never
// excludes UnsafeReplayFailureClasses so unacknowledged unsafe dead letters
// stay visible on the alert gauge.
func TestCountDeadLettersQueryExcludesOnlyOperatorSkipped(t *testing.T) {
	t.Parallel()

	query := CountDeadLettersQuery
	want := "AND COALESCE(dead.failure_class, '') <> 'operator_skipped'"
	if !strings.Contains(query, want) {
		t.Errorf("CountDeadLettersQuery missing %q:\n%s", want, query)
	}
	for _, param := range []string{"$2", "$3", "$4"} {
		if strings.Contains(query, param) {
			t.Errorf("CountDeadLettersQuery must keep the single $1 signature; found %q", param)
		}
	}
	for _, unsafeClass := range recovery.UnsafeReplayFailureClasses() {
		if strings.Contains(query, unsafeClass) {
			t.Errorf("CountDeadLettersQuery must NOT exclude unsafe replay class %q from the poison gauge", unsafeClass)
		}
	}
}
