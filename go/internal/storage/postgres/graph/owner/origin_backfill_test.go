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
		{Data: [][]any{}},                       // generation prune keys (empty)
		{Data: [][]any{}},                       // fact prune keys (empty)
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
	// marker only (the upsert and both prunes are returning queries now;
	// the fact prune is not reached with empty prune keys)
	if got, want := len(database.Execs), 1; got != want {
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
		// Raw store: identity keys/origins are the untrimmed jsonb values
		// the 118/468/470 reader predicates equality-match.
		"f.payload->>'cloud_resource_uid' AS match_key",
		"f.payload->>'management_origin' AS management_origin",
		// Leading primary-key column pins the reconciled delete to the
		// (leg, fact_id) PK even before the first ANALYZE.
		"existing.leg = ANY(ARRAY['identity_uid', 'identity_raw', 'tfstate_scan', 'tfstate_arn', 'tfstate_mc'])",
	} {
		if !strings.Contains(upsert, want) {
			t.Fatalf("upsert missing %q:\n%s", want, upsert)
		}
	}
	pruneKeys := database.Queries[5].Query
	for _, want := range []string{
		"(leg, fact_id) > ($1, $2)",
		"ORDER BY leg, fact_id",
	} {
		if !strings.Contains(pruneKeys, want) {
			t.Fatalf("generation prune key page missing %q:\n%s", want, pruneKeys)
		}
	}
	if strings.Contains(pruneKeys, "fact_records") {
		t.Fatalf("prune key page probes fact_records:\n%s", pruneKeys)
	}
	mark := database.Execs[0]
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

// TestCloudResourceOriginFactPruneKeysOnPrimaryKey pins the round-2
// fact-prune shape: the delete joins parallel (leg, fact_id) unnest
// arrays on both primary-key columns, so it probes the PK directly
// instead of filtering on fact_id alone before the first ANALYZE.
func TestCloudResourceOriginFactPruneKeysOnPrimaryKey(t *testing.T) {
	t.Parallel()

	database := &fake.ExecQueryer{QueryResponses: []fake.Rows{
		{Data: [][]any{{true}}},                     // marker probe
		{Data: [][]any{}},                           // active scopes (none)
		{Data: [][]any{}},                           // generation prune keys (empty)
		{Data: [][]any{{"identity_uid", "fact-x"}}}, // fact prune keys
	}}
	if _, err := (ownerstore.CloudResourceOriginMaterializer{DB: database}).Run(context.Background()); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if len(database.Execs) < 1 {
		t.Fatalf("exec calls = %+v, want fact prune then marker", database.Execs)
	}
	prune := database.Execs[0]
	for _, want := range []string{
		"unnest($1::text[], $2::text[]) AS k(leg, fact_id)",
		"i.leg = keys.leg",
		"i.fact_id = keys.fact_id",
	} {
		if !strings.Contains(prune.Query, want) {
			t.Fatalf("fact prune missing %q:\n%s", want, prune.Query)
		}
	}
	legs, ok := prune.Args[0].([]string)
	if !ok || len(legs) != 1 || legs[0] != "identity_uid" {
		t.Fatalf("fact prune legs arg = %#v, want [identity_uid]", prune.Args[0])
	}
	factIDs, ok := prune.Args[1].([]string)
	if !ok || len(factIDs) != 1 || factIDs[0] != "fact-x" {
		t.Fatalf("fact prune fact ids arg = %#v, want [fact-x]", prune.Args[1])
	}
}

// TestCloudResourceOriginGenerationPruneKeysOnPrimaryKey pins the
// generation prune twin: same keyed (leg, fact_id) delete shape, but
// the existence probe checks live scope generations and never reads
// fact_records, so each 500-key statement decides staleness in its
// own snapshot.
func TestCloudResourceOriginGenerationPruneKeysOnPrimaryKey(t *testing.T) {
	t.Parallel()

	database := &fake.ExecQueryer{QueryResponses: []fake.Rows{
		{Data: [][]any{{true}}},                      // marker probe
		{Data: [][]any{}},                            // active scopes (none)
		{Data: [][]any{{"tfstate_scan", "stale-1"}}}, // generation prune keys
		{Data: [][]any{}},                            // fact prune keys (empty)
	}}
	if _, err := (ownerstore.CloudResourceOriginMaterializer{DB: database}).Run(context.Background()); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if len(database.Execs) < 1 {
		t.Fatalf("exec calls = %+v, want generation prune then marker", database.Execs)
	}
	prune := database.Execs[0]
	for _, want := range []string{
		"unnest($1::text[], $2::text[]) AS k(leg, fact_id)",
		"i.leg = keys.leg",
		"i.fact_id = keys.fact_id",
		"ingestion_scopes",
		"generation.status = 'active'",
	} {
		if !strings.Contains(prune.Query, want) {
			t.Fatalf("generation prune missing %q:\n%s", want, prune.Query)
		}
	}
	if strings.Contains(prune.Query, "fact_records") {
		t.Fatalf("generation prune probes fact_records:\n%s", prune.Query)
	}
	legs, ok := prune.Args[0].([]string)
	if !ok || len(legs) != 1 || legs[0] != "tfstate_scan" {
		t.Fatalf("generation prune legs arg = %#v, want [tfstate_scan]", prune.Args[0])
	}
	factIDs, ok := prune.Args[1].([]string)
	if !ok || len(factIDs) != 1 || factIDs[0] != "stale-1" {
		t.Fatalf("generation prune fact ids arg = %#v, want [stale-1]", prune.Args[1])
	}
}
