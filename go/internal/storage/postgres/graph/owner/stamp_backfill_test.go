// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownerstore_test

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/graph/owner"
)

// TestCloudResourceStampBackfillerPagesStampsAndMarks pins the #12438
// one-time stamp backfill contract: marker probe first, uid keyset pages,
// one fact-PK-join stamp update per page, and the idempotent marker insert
// last with the stable key.
func TestCloudResourceStampBackfillerPagesStampsAndMarks(t *testing.T) {
	t.Parallel()

	database := &fake.ExecQueryer{QueryResponses: []fake.Rows{
		{Data: [][]any{{false}}},              // marker probe: incomplete
		{Data: [][]any{{"uid-a"}, {"uid-b"}}}, // first (short) page
	}}
	now := time.Date(2026, time.December, 9, 12, 0, 0, 0, time.UTC)
	backfiller := ownerstore.CloudResourceStampBackfiller{
		DB:  database,
		Now: func() time.Time { return now },
	}
	result, err := backfiller.Run(context.Background())
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if result.AlreadyComplete || result.Pages != 1 {
		t.Fatalf("result = %+v, want one fresh page", result)
	}
	if got, want := len(database.Execs), 2; got != want {
		t.Fatalf("exec calls = %d, want %d (stamp update + marker)", got, want)
	}
	stamp := database.Execs[0]
	for _, want := range []string{
		"fact.fact_id = owner.winning_row->>'source_fact_id'",
		"owner.winning_row->>'generation_id' IS NULL",
		"'source_is_tombstone', fact.is_tombstone",
		"'source_payload_appsync_key'",
	} {
		if !strings.Contains(stamp.Query, want) {
			t.Fatalf("stamp update missing %q:\n%s", want, stamp.Query)
		}
	}
	if got, want := stamp.Args[0], []string{"uid-a", "uid-b"}; len(got.([]string)) != len(want) {
		t.Fatalf("stamp page uids = %v, want %v", got, want)
	}
	mark := database.Execs[1]
	if !strings.Contains(mark.Query, "ON CONFLICT (backfill_key) DO NOTHING") {
		t.Fatalf("marker insert is not idempotent:\n%s", mark.Query)
	}
	if got, want := mark.Args[0], ownerstore.CloudResourceStampBackfillKey; got != want {
		t.Fatalf("marker key = %v, want %q", got, want)
	}
	if got, want := database.Queries[1].Args[0], ""; got != want {
		t.Fatalf("first page after-uid = %v, want empty", got)
	}
}

// TestCloudResourceStampBackfillerSkipsWhenMarkerExists pins the steady
// state with no post-marker unstamped rows: a marker-present Run still
// executes the bounded stamp pass (marker probe + one empty keyset page),
// writes nothing, and skips only the marker insert.
func TestCloudResourceStampBackfillerSkipsWhenMarkerExists(t *testing.T) {
	t.Parallel()

	database := &fake.ExecQueryer{QueryResponses: []fake.Rows{
		{Data: [][]any{{true}}}, // marker probe: complete
		{Data: [][]any{}},       // first page: no owner rows
	}}
	result, err := (ownerstore.CloudResourceStampBackfiller{DB: database}).Run(context.Background())
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if !result.AlreadyComplete || result.RowsStamped != 0 || len(database.Execs) != 0 {
		t.Fatalf("result = %+v execs = %d, want already-complete no-op", result, len(database.Execs))
	}
	if got, want := len(database.Queries), 2; got != want {
		t.Fatalf("queries = %d, want %d (probe + stamp pass page)", got, want)
	}
	if got, want := database.Queries[0].Args[0], ownerstore.CloudResourceStampBackfillKey; got != want {
		t.Fatalf("probe key = %v, want %q", got, want)
	}
}

// TestCloudResourceStampBackfillerStampsPostMarkerRows is the PROBE-P3
// regression: a winning row written without stamps after the marker (an old
// replica during rollout, or the graph seed) must be stamp-repaired by a
// later marker-present Run, which skips only the marker insert and logs the
// repaired count.
func TestCloudResourceStampBackfillerStampsPostMarkerRows(t *testing.T) {
	t.Parallel()

	database := &fake.ExecQueryer{QueryResponses: []fake.Rows{
		{Data: [][]any{{true}}},              // marker probe: complete
		{Data: [][]any{{"uid-post-marker"}}}, // post-marker unstamped row
	}}
	var logs bytes.Buffer
	backfiller := ownerstore.CloudResourceStampBackfiller{
		DB:     database,
		Logger: slog.New(slog.NewJSONHandler(&logs, nil)),
	}
	result, err := backfiller.Run(context.Background())
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if !result.AlreadyComplete || result.Pages != 1 || result.RowsStamped != 1 {
		t.Fatalf("result = %+v, want already-complete with 1 post-marker row stamped", result)
	}
	if got, want := len(database.Execs), 1; got != want {
		t.Fatalf("exec calls = %d, want %d (stamp update only, no marker insert)", got, want)
	}
	if strings.Contains(database.Execs[0].Query, "graph_node_owner_backfill_state") {
		t.Fatalf("marker-present run re-inserted the marker:\n%s", database.Execs[0].Query)
	}
	if !strings.Contains(database.Execs[0].Query, "owner.winning_row->>'generation_id' IS NULL") {
		t.Fatalf("stamp update lost its idempotent predicate:\n%s", database.Execs[0].Query)
	}
	for _, want := range []string{"post-marker", "rows_stamped", "1"} {
		if !strings.Contains(logs.String(), want) {
			t.Fatalf("post-marker repair log missing %q:\n%s", want, logs.String())
		}
	}
}
