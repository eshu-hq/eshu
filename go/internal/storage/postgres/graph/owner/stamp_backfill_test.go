// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownerstore_test

import (
	"context"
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
// state: once the marker is recorded, Run is a single primary-key probe and
// writes nothing.
func TestCloudResourceStampBackfillerSkipsWhenMarkerExists(t *testing.T) {
	t.Parallel()

	database := &fake.ExecQueryer{QueryResponses: []fake.Rows{
		{Data: [][]any{{true}}},
	}}
	result, err := (ownerstore.CloudResourceStampBackfiller{DB: database}).Run(context.Background())
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if !result.AlreadyComplete || result.RowsStamped != 0 || len(database.Execs) != 0 {
		t.Fatalf("result = %+v execs = %d, want already-complete no-op", result, len(database.Execs))
	}
	if got, want := database.Queries[0].Args[0], ownerstore.CloudResourceStampBackfillKey; got != want {
		t.Fatalf("probe key = %v, want %q", got, want)
	}
}
