// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/workflow"
)

func TestRepairCollectorInstanceProjectionsRepairsAndCountsRaces(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: [][]any{
				{"a", `{"scan_interval": "2h"}`, sql.NullString{String: `"2h"`, Valid: true}},
				{"b", `{"runtime": "x"}`, sql.NullString{}},
			}},
			// The recount after a pass that saw rows: b is still not current.
			{rows: [][]any{{int64(1)}}},
		},
		execResults: []sql.Result{fakeRowsAffected{n: 1}, fakeRowsAffected{n: 0}},
	}
	store := NewWorkflowControlStore(db)

	got, err := store.RepairCollectorInstanceProjections(context.Background())
	if err != nil {
		t.Fatalf("RepairCollectorInstanceProjections() error = %v", err)
	}
	if want := (workflow.CollectorInstanceProjectionRepair{Repaired: 1, Raced: 1, NotCurrent: 1}); got != want {
		t.Fatalf("repair = %+v, want %+v", got, want)
	}
	if db.queries[0].query != listNotCurrentCollectorInstancesQuery || db.queries[0].args[0] != "" || db.queries[0].args[1] != collectorInstanceProjectionRepairPageSize {
		t.Fatalf("first read = %q %v, want the not-current page from the start", db.queries[0].query, db.queries[0].args)
	}
	if len(db.execs) != 2 {
		t.Fatalf("exec count = %d, want one compare-and-set per row", len(db.execs))
	}
	first := db.execs[0]
	if first.query != repairCollectorInstanceProjectionQuery {
		t.Fatalf("write = %q, want the compare-and-set repair", first.query)
	}
	if first.args[0] != "a" || first.args[1] != false ||
		first.args[2] != (sql.NullInt64{Int64: int64(2 * time.Hour), Valid: true}) ||
		first.args[3] != CollectorInstanceProjectionVersion {
		t.Fatalf("repair args = %v, want a's version-1 projection", first.args)
	}
	if digest, ok := first.args[4].([]byte); !ok || string(digest) != string(collectorInstanceConfigurationSHA256(`{"scan_interval": "2h"}`)) {
		t.Fatalf("repair digest = %x, want the digest of the text the pass read", first.args[4])
	}
	if db.execs[1].args[0] != "b" || db.execs[1].args[1] != true {
		t.Fatalf("second repair args = %v, want b as extension hosted", db.execs[1].args)
	}
}

func TestRepairCollectorInstanceProjectionsSkipsTheRecountWhenNothingIsStale(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{queryResponses: []queueFakeRows{{}}}
	store := NewWorkflowControlStore(db)
	got, err := store.RepairCollectorInstanceProjections(context.Background())
	if err != nil {
		t.Fatalf("RepairCollectorInstanceProjections() error = %v", err)
	}
	if got != (workflow.CollectorInstanceProjectionRepair{}) || len(db.queries) != 1 || len(db.execs) != 0 {
		t.Fatalf("repair = %+v after %d reads and %d writes, want one empty read and nothing else", got, len(db.queries), len(db.execs))
	}
}

func TestRepairCollectorInstanceProjectionsPagesByInstanceID(t *testing.T) {
	t.Parallel()

	full := make([][]any, 0, collectorInstanceProjectionRepairPageSize)
	for i := range collectorInstanceProjectionRepairPageSize {
		full = append(full, []any{fmt.Sprintf("i%04d", i), `{}`, sql.NullString{}})
	}
	db := &fakeExecQueryer{queryResponses: []queueFakeRows{
		{rows: full},
		{rows: [][]any{{"z", `{}`, sql.NullString{}}}},
		{rows: [][]any{{int64(0)}}},
	}}
	store := NewWorkflowControlStore(db)
	got, err := store.RepairCollectorInstanceProjections(context.Background())
	if err != nil {
		t.Fatalf("RepairCollectorInstanceProjections() error = %v", err)
	}
	if got.Repaired != collectorInstanceProjectionRepairPageSize+1 {
		t.Fatalf("repaired = %d, want both pages repaired", got.Repaired)
	}
	if cursor := db.queries[1].args[0]; cursor != full[len(full)-1][0] {
		t.Fatalf("second page cursor = %v, want the last instance id of the first page", cursor)
	}
}

func TestRepairCollectorInstanceProjectionsReturnsWriteErrors(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{{rows: [][]any{{"a", `{}`, sql.NullString{}}}}},
		execErrors:     []error{errors.New("boom")},
	}
	store := NewWorkflowControlStore(db)
	if _, err := store.RepairCollectorInstanceProjections(context.Background()); err == nil {
		t.Fatal("RepairCollectorInstanceProjections() error = nil, want the write error")
	}
}
