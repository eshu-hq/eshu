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

// TestCloudResourceOriginMaterializerPagesAndMarks pins the #12444
// materializer contract: marker probe first, active scopes listed once,
// per-(scope, generation, kind) fact_id keyset pages along the 229
// index prefix, one five-leg upsert+reconcile per page, split prune,
// then the marker write last.
func TestCloudResourceOriginMaterializerPagesAndMarks(t *testing.T) {
	t.Parallel()

	database := &fake.ExecQueryer{QueryResponses: []fake.Rows{
		{Data: [][]any{{false}}},                // marker probe
		{Data: [][]any{{"scope-a", "gen-a"}}},   // active scopes
		{Data: [][]any{{"fact-a"}, {"fact-b"}}}, // identity page
		{Data: [][]any{{int64(3), int64(1)}}},   // upsert counts
		{Data: [][]any{}},                       // tfstate page (empty)
		{Data: [][]any{}},                       // prune keys (empty)
	}}
	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	materializer := ownerstore.CloudResourceOriginMaterializer{
		DB:  database,
		Now: func() time.Time { return now },
	}
	result, err := materializer.Run(context.Background())
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if result.AlreadyComplete || result.Pages != 1 || result.RowsUpserted != 3 {
		t.Fatalf("result = %+v, want one fresh page with 3 upserts", result)
	}
	// generation prune + marker (the upsert is a returning query now)
	if got, want := len(database.Execs), 2; got != want {
		t.Fatalf("exec calls = %d, want %d (%+v)", got, want, database.Execs)
	}
	upsert := database.Queries[3].Query
	for _, want := range []string{
		"'identity_uid'", "'identity_raw'", "'tfstate_scan'", "'tfstate_arn'", "'tfstate_mc'",
		"ON CONFLICT (leg, fact_id) DO UPDATE",
		"IS DISTINCT FROM",
		"emitted AS MATERIALIZED",
		"DELETE FROM cloud_resource_origin_inputs AS existing",
		"NOT EXISTS",
	} {
		if !strings.Contains(upsert, want) {
			t.Fatalf("upsert missing %q:\n%s", want, upsert)
		}
	}
	genPrune := database.Execs[0].Query
	if !strings.Contains(genPrune, "DELETE FROM cloud_resource_origin_inputs") || strings.Contains(genPrune, "fact_records") {
		t.Fatalf("first exec is not the fact-free generation prune:\n%s", genPrune)
	}
	mark := database.Execs[1]
	if got, want := mark.Args[0], ownerstore.CloudResourceOriginInputsKey; got != want {
		t.Fatalf("marker key = %v, want %q", got, want)
	}
	if !strings.Contains(mark.Query, "DO UPDATE SET completed_at") {
		t.Fatalf("marker write does not refresh completed_at:\n%s", mark.Query)
	}
	scopes := database.Queries[1].Query
	if !strings.Contains(scopes, "generation.status = 'active'") {
		t.Fatalf("active-scope query missing status fence:\n%s", scopes)
	}
	page := database.Queries[2].Query
	for _, want := range []string{"f.fact_kind = $1", "f.scope_id = $2", "f.generation_id = $3", "ORDER BY f.fact_id"} {
		if !strings.Contains(page, want) {
			t.Fatalf("page query missing %q (scope-generation index prefix):\n%s", want, page)
		}
	}
	if strings.Contains(page, "ingestion_scopes") {
		t.Fatalf("page query re-probes scope/generation joins per fact:\n%s", page)
	}
}

// TestCloudResourceOriginMaterializerRefreshesMarkerWhenPresent pins
// the freshness contract: a marker-present repair pass still refreshes
// completed_at, so the marker row is the last-success signal.
func TestCloudResourceOriginMaterializerRefreshesMarkerWhenPresent(t *testing.T) {
	t.Parallel()

	database := &fake.ExecQueryer{QueryResponses: []fake.Rows{
		{Data: [][]any{{true}}},
		{Data: [][]any{}},
		{Data: [][]any{}},
	}}
	result, err := (ownerstore.CloudResourceOriginMaterializer{DB: database}).Run(context.Background())
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if !result.AlreadyComplete {
		t.Fatalf("result = %+v, want already complete", result)
	}
	found := false
	for _, exec := range database.Execs {
		if strings.Contains(exec.Query, "graph_node_owner_backfill_state") {
			found = true
			if !strings.Contains(exec.Query, "DO UPDATE SET completed_at") {
				t.Fatalf("marker-present refresh is not an upsert:\n%s", exec.Query)
			}
		}
	}
	if !found {
		t.Fatal("marker-present run did not refresh the marker timestamp")
	}
}
