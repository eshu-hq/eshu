// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownerstore_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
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
		"EXCEPT",
		// Raw store: identity keys/origins are the untrimmed jsonb values
		// the 118/468/470 reader predicates equality-match.
		"f.payload->>'cloud_resource_uid' AS match_key",
		"f.payload->>'management_origin' AS management_origin",
		// The reconciled delete joins only the exact per-kind
		// candidate (leg, fact_id) keys on the PK. A paired ANY on
		// leg/fact_id instead tricks the pre-ANALYZE planner into
		// cloud_resource_origin_inputs_match_idx.
		"unnest($3::text[], $4::text[]) AS k(leg, fact_id)",
		"existing.leg = keys.leg",
		"existing.fact_id = keys.fact_id",
	} {
		if !strings.Contains(upsert, want) {
			t.Fatalf("upsert missing %q:\n%s", want, upsert)
		}
	}
	for _, banned := range []string{"existing.leg = ANY", "existing.fact_id = ANY"} {
		if strings.Contains(upsert, banned) {
			t.Fatalf("upsert contains banned paired ANY predicate %q:\n%s", banned, upsert)
		}
	}
	// The page is identity facts, so candidates are its 2 legs x ids.
	candLegs, ok := database.Queries[3].Args[2].([]string)
	if !ok || strings.Join(candLegs, ",") != "identity_uid,identity_raw,identity_uid,identity_raw" {
		t.Fatalf("upsert candidate legs arg = %#v, want 2 identity legs per fact", database.Queries[3].Args[2])
	}
	if cap(candLegs) != 4 {
		t.Fatalf("cap(candLegs) = %d, want exact pre-allocation 4", cap(candLegs))
	}
	candIDs, ok := database.Queries[3].Args[3].([]string)
	if !ok || strings.Join(candIDs, ",") != "fact-a,fact-a,fact-b,fact-b" {
		t.Fatalf("upsert candidate fact ids arg = %#v, want each fact repeated per leg", database.Queries[3].Args[3])
	}
	if cap(candIDs) != 4 {
		t.Fatalf("cap(candFactIDs) = %d, want exact pre-allocation 4", cap(candIDs))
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
		"f.scope_id IS NOT DISTINCT FROM i.scope_id",
		"f.generation_id IS NOT DISTINCT FROM i.generation_id",
	} {
		if !strings.Contains(prune.Query, want) {
			t.Fatalf("fact prune missing %q:\n%s", want, prune.Query)
		}
	}
	for _, banned := range []string{"i.leg = ANY", "i.fact_id = ANY"} {
		if strings.Contains(prune.Query, banned) {
			t.Fatalf("fact prune contains banned paired ANY predicate %q:\n%s", banned, prune.Query)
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
	for _, banned := range []string{"i.leg = ANY", "i.fact_id = ANY"} {
		if strings.Contains(prune.Query, banned) {
			t.Fatalf("generation prune contains banned paired ANY predicate %q:\n%s", banned, prune.Query)
		}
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

type originErrRows struct {
	data    [][]any
	idx     int
	scanErr error
	rowsErr error
}

func (r *originErrRows) Next() bool {
	if r.idx < len(r.data) {
		r.idx++
		return true
	}
	return false
}

func (r *originErrRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	row := r.data[r.idx-1]
	for i := range dest {
		switch d := dest[i].(type) {
		case *bool:
			*d = row[i].(bool)
		case *string:
			*d = row[i].(string)
		case *int64:
			*d = row[i].(int64)
		}
	}
	return nil
}

func (r *originErrRows) Err() error   { return r.rowsErr }
func (r *originErrRows) Close() error { return nil }

type scriptedOriginDB struct {
	queries []func() (db.Rows, error)
	qIdx    int
	execErr error
}

func (s *scriptedOriginDB) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	fn := s.queries[s.qIdx]
	s.qIdx++
	return fn()
}

func (s *scriptedOriginDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return fake.Result{}, s.execErr
}

// TestCloudResourceOriginInputsCompleteErrorsAndRepairLogs pins the
// fail-closed marker probe, wrapped error propagation across every
// materializer query/exec step, exact pre-allocation sizing, and
// post-marker repair log gating.
func TestCloudResourceOriginInputsCompleteErrorsAndRepairLogs(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	boom := errors.New("sentinel failure")

	if ok, err := ownerstore.CloudResourceOriginInputsComplete(ctx, nil); ok || err == nil {
		t.Fatalf("nil queryer: got (%v, %v), want (false, error)", ok, err)
	}
	if ok, err := ownerstore.CloudResourceOriginInputsComplete(ctx, &scriptedOriginDB{
		queries: []func() (db.Rows, error){func() (db.Rows, error) { return nil, boom }},
	}); ok || !errors.Is(err, boom) {
		t.Fatalf("query error: got (%v, %v), want (false, wrapped boom)", ok, err)
	}
	if ok, err := ownerstore.CloudResourceOriginInputsComplete(ctx, &scriptedOriginDB{
		queries: []func() (db.Rows, error){func() (db.Rows, error) { return &originErrRows{}, nil }},
	}); ok || err != nil {
		t.Fatalf("empty rows: got (%v, %v), want (false, nil)", ok, err)
	}
	if ok, err := ownerstore.CloudResourceOriginInputsComplete(ctx, &scriptedOriginDB{
		queries: []func() (db.Rows, error){func() (db.Rows, error) { return &originErrRows{data: [][]any{{true}}, scanErr: boom}, nil }},
	}); ok || !errors.Is(err, boom) {
		t.Fatalf("scan error: got (%v, %v), want (false, wrapped boom)", ok, err)
	}

	okRows := func(data ...[]any) func() (db.Rows, error) {
		return func() (db.Rows, error) { return &originErrRows{data: data}, nil }
	}
	errQuery := func() (db.Rows, error) { return nil, boom }
	scanFail := func(data ...[]any) func() (db.Rows, error) {
		return func() (db.Rows, error) { return &originErrRows{data: data, scanErr: boom}, nil }
	}
	iterFail := func() (db.Rows, error) { return &originErrRows{rowsErr: boom}, nil }

	errCases := []struct {
		name string
		db   *scriptedOriginDB
	}{
		{"activeScopes query", &scriptedOriginDB{queries: []func() (db.Rows, error){okRows([]any{false}), errQuery}}},
		{"activeScopes scan", &scriptedOriginDB{queries: []func() (db.Rows, error){okRows([]any{false}), scanFail([]any{"s", "g"})}}},
		{"activeScopes iter", &scriptedOriginDB{queries: []func() (db.Rows, error){okRows([]any{false}), iterFail}}},
		{"scopeFactIDs query", &scriptedOriginDB{queries: []func() (db.Rows, error){okRows([]any{false}), okRows([]any{"s", "g"}), errQuery}}},
		{"scopeFactIDs scan", &scriptedOriginDB{queries: []func() (db.Rows, error){okRows([]any{false}), okRows([]any{"s", "g"}), scanFail([]any{"f1"})}}},
		{"scopeFactIDs iter", &scriptedOriginDB{queries: []func() (db.Rows, error){okRows([]any{false}), okRows([]any{"s", "g"}), iterFail}}},
		{"upsertPage query", &scriptedOriginDB{queries: []func() (db.Rows, error){okRows([]any{false}), okRows([]any{"s", "g"}), okRows([]any{"f1"}), errQuery}}},
		{"mark complete exec", &scriptedOriginDB{queries: []func() (db.Rows, error){okRows([]any{false}), okRows(), okRows(), okRows()}, execErr: boom}},
	}
	for _, tc := range errCases {
		if _, err := (ownerstore.CloudResourceOriginMaterializer{DB: tc.db}).Run(ctx); !errors.Is(err, boom) {
			t.Fatalf("%s: Run() error = %v, want wrapped boom", tc.name, err)
		}
	}

	// Post-marker repair logs only when upserted > 0 or pruned > 0.
	runRepair := func(upserted, pruned int64) string {
		var buf bytes.Buffer
		database := &fake.ExecQueryer{QueryResponses: []fake.Rows{
			{Data: [][]any{{true}}},
			{Data: [][]any{{"s1", "g1"}}},
			{Data: [][]any{{"f1"}, {"f2"}, {"f3"}}}, // 3 identity facts -> cap == 6 (kills * -> + / - / %)
			{Data: [][]any{{upserted, pruned}}},
			{Data: [][]any{}},
			{Data: [][]any{}},
			{Data: [][]any{}},
		}}
		if _, err := (ownerstore.CloudResourceOriginMaterializer{
			DB:     database,
			Logger: slog.New(slog.NewTextHandler(&buf, nil)),
		}).Run(ctx); err != nil {
			t.Fatalf("repair(%d,%d) error = %v", upserted, pruned, err)
		}
		if candLegs := database.Queries[3].Args[2].([]string); cap(candLegs) != 6 {
			t.Fatalf("cap(candLegs) = %d, want 6", cap(candLegs))
		}
		if candIDs := database.Queries[3].Args[3].([]string); cap(candIDs) != 6 {
			t.Fatalf("cap(candIDs) = %d, want 6", cap(candIDs))
		}
		return buf.String()
	}
	if out := runRepair(0, 0); out != "" {
		t.Fatalf("no-op repair logged unexpectedly:\n%s", out)
	}
	if out := runRepair(1, 0); !strings.Contains(out, "post_marker_repair") {
		t.Fatalf("upserted repair missing log:\n%s", out)
	}
	if out := runRepair(0, 1); !strings.Contains(out, "post_marker_repair") {
		t.Fatalf("pruned repair missing log:\n%s", out)
	}
}
