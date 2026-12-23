// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// retirementFakeTx lets the fence marker run on the canned fake: the marker
// only queries, so commit and rollback are no-ops.
type retirementFakeTx struct {
	*retirementFakeDB
}

func (retirementFakeTx) Commit() error   { return nil }
func (retirementFakeTx) Rollback() error { return nil }

// TestMarkRetirementClassifiesConflicts pins how both mark callers resolve an
// insert that wrote nothing (#7766): one follow-up read of the open row
// decides between resume, already-open, and unresolved. Neither caller maps a
// driver error by its text any more.
func TestMarkRetirementClassifiesConflicts(t *testing.T) {
	t.Parallel()

	open := func(id, key string) []any {
		return []any{id, "git-repo-scope:test", "git-repo-scope:test@main", "pending", "fenced", key}
	}
	cases := []struct {
		name    string
		results [][][]any
		wantID  string
		wantErr error
		queries int
	}{
		{
			name:    "inserted",
			results: [][][]any{{{"rr_test01", "git-repo-scope:test", "git-repo-scope:test@main", "pending", "fenced"}}},
			wantID:  "rr_test01",
			queries: 1,
		},
		{
			name:    "same key resumes",
			results: [][][]any{nil, {open("rr_winner", "key-hash")}, nil},
			wantID:  "rr_winner",
			queries: 3,
		},
		{
			name: "same key failed resets to pending",
			results: [][][]any{
				nil,
				{{"rr_failed", "git-repo-scope:test", "git-repo-scope:test@main", "failed", "fenced", "key-hash"}},
				{{"rr_failed", "git-repo-scope:test", "git-repo-scope:test@main", "pending", "fenced"}},
			},
			wantID:  "rr_failed",
			queries: 3,
		},
		{
			name:    "different key refused",
			results: [][][]any{nil, {open("rr_winner", "other-key")}},
			wantErr: ErrRetirementAlreadyOpen,
			queries: 2,
		},
		{
			name:    "no open row unresolved",
			results: [][][]any{nil, nil},
			wantErr: ErrRetirementMarkUnresolved,
			queries: 2,
		},
	}
	callers := map[string]func(context.Context, *retirementFakeDB) (RetirementRecord, error){
		"InsertPending": func(ctx context.Context, fake *retirementFakeDB) (RetirementRecord, error) {
			return NewRetirementStore(fake).InsertPending(ctx, retirementTestRequest())
		},
		"insertRetirementMarker": func(ctx context.Context, fake *retirementFakeDB) (RetirementRecord, error) {
			return insertRetirementMarker(ctx, retirementFakeTx{fake}, retirementTestRequest())
		},
	}
	for callerName, call := range callers {
		for _, tc := range cases {
			t.Run(callerName+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				fake := &retirementFakeDB{queryResults: tc.results}
				rec, err := call(context.Background(), fake)
				if tc.wantErr != nil {
					if !errors.Is(err, tc.wantErr) {
						t.Fatalf("err = %v, want %v", err, tc.wantErr)
					}
				} else if err != nil {
					t.Fatalf("err = %v, want nil", err)
				}
				if rec.RetirementID != tc.wantID {
					t.Fatalf("record id = %q, want %q", rec.RetirementID, tc.wantID)
				}
				if len(fake.queryQueries) != tc.queries {
					t.Fatalf("queries = %d, want %d", len(fake.queryQueries), tc.queries)
				}
				if tc.queries >= 2 && !strings.Contains(fake.queryQueries[1], "readmitted_at IS NULL") {
					t.Fatalf("follow-up read is not the open-row read:\n%s", fake.queryQueries[1])
				}
				if tc.queries == 3 {
					resetSQL := fake.queryQueries[2]
					if !strings.Contains(resetSQL, "state = 'failed'") {
						t.Fatalf("third statement is not the failed reset:\n%s", resetSQL)
					}
					for _, requiredSet := range []string{
						"state = 'pending'",
						"failure_class = ''",
						"failure_details = '{}'::jsonb",
						"blocked_reason = ''",
						"lease_owner = NULL",
						"claim_until = NULL",
						"next_attempt_at = NOW()",
						"updated_at = NOW()",
					} {
						if !strings.Contains(resetSQL, requiredSet) {
							t.Fatalf("failed reset SQL missing %q:\n%s", requiredSet, resetSQL)
						}
					}
					for _, preserved := range []string{
						"fenced_at =",
						"graph_repo_root =",
						"graph_scope_ids =",
						"phase =",
						"graph_step_cursor =",
						"attempt_count =",
					} {
						if strings.Contains(resetSQL, preserved) {
							t.Fatalf("failed reset SQL must preserve %q:\n%s", preserved, resetSQL)
						}
					}
				}
				if tc.name == "same key failed resets to pending" && rec.State != "pending" {
					t.Fatalf("record state = %q, want pending after reset", rec.State)
				}
			})
		}
	}
}

// TestMarkRetirementDoesNotMapUniqueViolationText proves a driver error that
// names the open-row index is surfaced as a failure, not turned into a
// different-key refusal: after #7766 the insert cannot raise 23505 on a
// unique index, so one that does is an anomaly the operator must see.
func TestMarkRetirementDoesNotMapUniqueViolationText(t *testing.T) {
	t.Parallel()

	fake := &retirementFakeDB{queryErr: errors.New(
		`ERROR: duplicate key value violates unique constraint "repository_retirements_open_repo_idx" (SQLSTATE 23505)`)}
	_, err := NewRetirementStore(fake).InsertPending(context.Background(), retirementTestRequest())
	if err == nil || errors.Is(err, ErrRetirementAlreadyOpen) {
		t.Fatalf("err = %v, want an unmapped failure", err)
	}
}
