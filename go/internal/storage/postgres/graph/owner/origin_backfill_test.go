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
// materializer contract: marker probe first, active-generation fact_id
// keyset pages, one five-leg idempotent upsert per page, prune, then the
// marker insert last.
func TestCloudResourceOriginMaterializerPagesAndMarks(t *testing.T) {
	t.Parallel()

	database := &fake.ExecQueryer{QueryResponses: []fake.Rows{
		{Data: [][]any{{false}}},
		{Data: [][]any{{"fact-a"}, {"fact-b"}}},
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
	if result.AlreadyComplete || result.Pages != 1 {
		t.Fatalf("result = %+v, want one fresh page", result)
	}
	// upsert + prune + marker
	if got, want := len(database.Execs), 3; got != want {
		t.Fatalf("exec calls = %d, want %d", got, want)
	}
	upsert := database.Execs[0].Query
	for _, want := range []string{
		"'identity_uid'", "'identity_raw'", "'tfstate_scan'", "'tfstate_arn'", "'tfstate_mc'",
		"ON CONFLICT (leg, fact_id) DO UPDATE",
		"IS DISTINCT FROM",
		"cloud_resource_origin_inputs",
	} {
		if !strings.Contains(upsert, want) {
			t.Fatalf("upsert missing %q:\n%s", want, upsert)
		}
	}
	if !strings.Contains(database.Execs[1].Query, "DELETE FROM cloud_resource_origin_inputs") {
		t.Fatalf("second exec is not the prune:\n%s", database.Execs[1].Query)
	}
	mark := database.Execs[2]
	if got, want := mark.Args[0], ownerstore.CloudResourceOriginInputsKey; got != want {
		t.Fatalf("marker key = %v, want %q", got, want)
	}
	page := database.Queries[1].Query
	if !strings.Contains(page, "generation.status = 'active'") || !strings.Contains(page, "f.fact_id > $1") {
		t.Fatalf("page query is not active-generation keyset:\n%s", page)
	}
}

// TestOriginBackfillRunnerContract pins the maintenance runner lifetime.
func TestCloudResourceOriginMaterializerSkipsMarkerWhenPresent(t *testing.T) {
	t.Parallel()

	database := &fake.ExecQueryer{QueryResponses: []fake.Rows{
		{Data: [][]any{{true}}},
		{Data: [][]any{}},
	}}
	result, err := (ownerstore.CloudResourceOriginMaterializer{DB: database}).Run(context.Background())
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if !result.AlreadyComplete {
		t.Fatalf("result = %+v, want already complete", result)
	}
	for _, exec := range database.Execs {
		if strings.Contains(exec.Query, "graph_node_owner_backfill_state") {
			t.Fatalf("marker-present run re-inserted marker:\n%s", exec.Query)
		}
	}
}
