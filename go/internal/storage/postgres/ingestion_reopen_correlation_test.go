// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
)

// TestReopenSucceededReducerWorkItemsReplaysListedItems proves the generic
// correlation reopen lists succeeded work items per domain and calls
// ReopenSucceeded (one guarded UPDATE) for each, skipping blank IDs. This is the
// rc-1 keystone: deployable_unit_correlation must be replayed after the resolved
// DEPLOYS_FROM relationships it consumes exist.
func TestReopenSucceededReducerWorkItemsReplaysListedItems(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.June, 26, 12, 0, 0, 0, time.UTC)
	db := &fakeExecQueryer{
		// One gated list query (#8283) returns two changed ids, a blank that
		// must be skipped, and one unchanged id the gate leaves succeeded.
		queryResponses: []queueFakeRows{
			{rows: [][]any{{"work-item-1", true}, {"", true}, {"work-item-2", true}, {"work-item-3", false}}},
		},
		execResults: []sql.Result{
			rowsAffectedResult{rowsAffected: 2},
		},
	}
	store := IngestionStore{database: db, Now: func() time.Time { return now }}

	_, err := store.ReopenSucceededReducerWorkItems(
		context.Background(), nil, nil, []string{"deployable_unit_correlation"},
	)
	if err != nil {
		t.Fatalf("ReopenSucceededReducerWorkItems() error = %v, want nil", err)
	}
	if got, want := len(db.queries), 1; got != want {
		t.Fatalf("list query count = %d, want %d", got, want)
	}
	if got := db.queries[0]; !strings.Contains(got.query, "domain = $1") ||
		!strings.Contains(got.query, "status = 'succeeded'") {
		t.Fatalf("list query = %q, want domain-parameterized succeeded selection", got.query)
	}
	if got, want := got0Arg(db.queries[0].args), "deployable_unit_correlation"; got != want {
		t.Fatalf("list query domain arg = %v, want %v", got, want)
	}
	if got := db.queries[0].query; got != backfill.ListDeployableUnitReopenCandidatesQuery {
		t.Fatalf("deployable_unit_correlation list query is not the changed-evidence listing:\n%s", got)
	}
	// Two changed non-blank ids => ONE ordered set-based batch reopen UPDATE +
	// ONE pg_notify wake; the blank id and the unchanged id are skipped.
	reopenCount, notifyCount := 0, 0
	for _, exec := range db.execs {
		switch {
		case strings.Contains(exec.query, "UPDATE fact_work_items"):
			reopenCount++
			if !strings.Contains(exec.query, `ORDER BY work_item_id COLLATE "C" ASC`) ||
				!strings.Contains(exec.query, "FOR NO KEY UPDATE") {
				t.Fatalf("batch reopen query missing L1 lock ordering:\n%s", exec.query)
			}
			ids, ok := exec.args[1].(array.StringArray)
			if !ok || !reflect.DeepEqual([]string(ids), []string{"work-item-1", "work-item-2"}) {
				t.Fatalf("batch reopen ids = %T (%v), want [work-item-1 work-item-2]", exec.args[1], exec.args[1])
			}
		case strings.Contains(exec.query, "pg_notify"):
			notifyCount++
		default:
			t.Fatalf("unexpected reopen exec query: %s", exec.query)
		}
	}
	if got, want := reopenCount, 1; got != want {
		t.Fatalf("reopen UPDATE count = %d, want %d (single set-based batch)", got, want)
	}
	if got, want := notifyCount, 1; got != want {
		t.Fatalf("reopen pg_notify count = %d, want %d", got, want)
	}
}

// TestReopenSucceededReducerWorkItemsSkipsBlankDomains proves whitespace-only or
// empty domains never reach the database.
func TestReopenSucceededReducerWorkItemsSkipsBlankDomains(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{}
	store := IngestionStore{database: db, Now: time.Now}

	_, err := store.ReopenSucceededReducerWorkItems(
		context.Background(), nil, nil, []string{"", "   "},
	)
	if err != nil {
		t.Fatalf("ReopenSucceededReducerWorkItems() error = %v, want nil", err)
	}
	if got := len(db.queries); got != 0 {
		t.Fatalf("blank domains issued %d queries, want 0", got)
	}
	if got := len(db.execs); got != 0 {
		t.Fatalf("blank domains issued %d execs, want 0", got)
	}
}

// TestReopenSucceededReducerWorkItemsRequiresDB proves a nil db is a hard error
// rather than a silent no-op.
func TestReopenSucceededReducerWorkItemsRequiresDB(t *testing.T) {
	t.Parallel()

	store := IngestionStore{}
	_, err := store.ReopenSucceededReducerWorkItems(
		context.Background(), nil, nil, []string{"deployable_unit_correlation"},
	)
	if err == nil {
		t.Fatal("ReopenSucceededReducerWorkItems() error = nil, want db-required error")
	}
	if !strings.Contains(err.Error(), "db is required") {
		t.Fatalf("error = %v, want db-required context", err)
	}
}

// TestReopenSucceededReducerWorkItemsPropagatesReopenError proves a failed
// reopen surfaces with the domain in the wrapped error rather than being
// swallowed.
func TestReopenSucceededReducerWorkItemsPropagatesReopenError(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.June, 26, 12, 0, 0, 0, time.UTC)
	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: [][]any{{"work-item-1", true}}},
		},
		execErrors: []error{errors.New("boom")},
	}
	store := IngestionStore{database: db, Now: func() time.Time { return now }}

	_, err := store.ReopenSucceededReducerWorkItems(
		context.Background(), nil, nil, []string{"deployable_unit_correlation"},
	)
	if err == nil {
		t.Fatal("ReopenSucceededReducerWorkItems() error = nil, want reopen failure")
	}
	if !strings.Contains(err.Error(), "reopen deployable_unit_correlation work items") {
		t.Fatalf("error = %v, want domain-tagged reopen context", err)
	}
}

func got0Arg(args []any) any {
	if len(args) == 0 {
		return nil
	}
	return args[0]
}

// TestReopenCorrelationDomainLocksInWorkItemIDOrder pins lock-order rule L1
// (#11728) on the whole pass's reopenCorrelationDomain for both ungated and
// changed-evidence-gated correlation domains: when a listing returns rows in
// reverse work_item_id order (updated_at order), ReopenSucceeded UPDATEs must
// still execute in canonical ascending work_item_id order so concurrent
// maintenance reopen transactions cannot form a two-row lock cycle (40P01).
func TestReopenCorrelationDomainLocksInWorkItemIDOrder(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.June, 26, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name   string
		domain string
		rows   [][]any
	}{
		{
			name:   "ungated kubernetes_correlation_materialization",
			domain: "kubernetes_correlation_materialization",
			rows:   [][]any{{"work-item-c"}, {"work-item-b"}, {"work-item-a"}},
		},
		{
			name:   "gated deployable_unit_correlation",
			domain: "deployable_unit_correlation",
			rows:   [][]any{{"work-item-c", true}, {"work-item-skip", false}, {"work-item-b", true}, {"work-item-a", true}},
		},
		{
			name:   "gated aws_cloud_runtime_drift",
			domain: "aws_cloud_runtime_drift",
			rows:   [][]any{{"work-item-c", true}, {"work-item-skip", false}, {"work-item-b", true}, {"work-item-a", true}},
		},
		{
			name:   "gated container_image_identity",
			domain: "container_image_identity",
			rows:   [][]any{{"work-item-c", true}, {"work-item-skip", false}, {"work-item-b", true}, {"work-item-a", true}},
		},
	}

	want := []string{"work-item-a", "work-item-b", "work-item-c"}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db := &fakeExecQueryer{
				queryResponses: []queueFakeRows{{rows: tc.rows}},
				execResults: []sql.Result{
					rowsAffectedResult{rowsAffected: int64(len(want))},
				},
			}
			store := IngestionStore{database: db, Now: func() time.Time { return now }}
			gotTransitioned, err := store.ReopenSucceededReducerWorkItems(
				context.Background(), nil, nil, []string{tc.domain},
			)
			if err != nil {
				t.Fatalf("ReopenSucceededReducerWorkItems(%s) error = %v, want nil", tc.domain, err)
			}
			if gotTransitioned != int64(len(want)) {
				t.Fatalf("transitioned = %d, want %d", gotTransitioned, len(want))
			}
			var gotOrder []string
			reopenExecs, notifyCount := 0, 0
			for _, exec := range db.execs {
				if strings.Contains(exec.query, "pg_notify") {
					notifyCount++
					continue
				}
				reopenExecs++
				if !strings.Contains(exec.query, `ORDER BY work_item_id COLLATE "C" ASC`) ||
					!strings.Contains(exec.query, "FOR NO KEY UPDATE") {
					t.Fatalf("%s batch reopen query missing L1 lock ordering:\n%s", tc.domain, exec.query)
				}
				if len(exec.args) < 2 {
					t.Fatalf("reopen exec args = %v, want [now, workItemIDs]", exec.args)
				}
				ids, ok := exec.args[1].(array.StringArray)
				if !ok {
					t.Fatalf("reopen exec arg[1] = %T (%v), want array.StringArray", exec.args[1], exec.args[1])
				}
				gotOrder = append(gotOrder, ids...)
			}
			if reopenExecs != 1 {
				t.Fatalf("%s reopen UPDATE count = %d, want 1 set-based batch", tc.domain, reopenExecs)
			}
			if !reflect.DeepEqual(gotOrder, want) {
				t.Fatalf("%s reopen UPDATE order = %v, want %v", tc.domain, gotOrder, want)
			}
			if notifyCount != 1 {
				t.Fatalf("%s pg_notify count = %d, want 1", tc.domain, notifyCount)
			}
		})
	}
}
