// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fanout_test

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	pgshared "github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	supplyfanout "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/fanout"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/winners"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type assetDirtyTriggerStubDB struct {
	lastQuery  string
	lastArgs   []any
	rows       db.Rows
	execResult sql.Result
	err        error
}

func (s *assetDirtyTriggerStubDB) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	s.lastQuery = query
	s.lastArgs = args
	if s.err != nil {
		return nil, s.err
	}
	return s.rows, nil
}

func (s *assetDirtyTriggerStubDB) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	s.lastQuery = query
	s.lastArgs = args
	if s.err != nil {
		return nil, s.err
	}
	return s.execResult, nil
}

type stubRowsAffected int64

func (stubRowsAffected) LastInsertId() (int64, error) { return 0, nil }
func (r stubRowsAffected) RowsAffected() (int64, error) {
	return int64(r), nil
}

type enqueueStubRows struct {
	items []struct {
		scopeID  string
		inserted bool
	}
	idx int
}

func (r *enqueueStubRows) Next() bool {
	r.idx++
	return r.idx <= len(r.items)
}

func (r *enqueueStubRows) Scan(dest ...any) error {
	it := r.items[r.idx-1]
	*dest[0].(*string) = it.scopeID
	*dest[1].(*bool) = it.inserted
	return nil
}

func (*enqueueStubRows) Err() error   { return nil }
func (*enqueueStubRows) Close() error { return nil }

type listTriggerStubRows struct {
	items []supplychaincore.AssetDirtyTriggerRow
	idx   int
}

func (r *listTriggerStubRows) Next() bool {
	r.idx++
	return r.idx <= len(r.items)
}

func (r *listTriggerStubRows) Scan(dest ...any) error {
	it := r.items[r.idx-1]
	*dest[0].(*string) = it.AssetScopeID
	*dest[1].(*int64) = it.DirtyVersion
	*dest[2].(*string) = it.TriggerReason
	*dest[3].(*string) = it.SourceScopeID
	*dest[4].(*time.Time) = it.EnqueuedAt
	*dest[5].(*time.Time) = it.UpdatedAt
	*dest[6].(*int64) = it.CoalescedCount
	return nil
}

func (*listTriggerStubRows) Err() error   { return nil }
func (*listTriggerStubRows) Close() error { return nil }

func TestSupplyChainImpactOwnerScopeIDSQLAttributionShape(t *testing.T) {
	t.Parallel()

	if !slices.Contains(winners.SupplyChainImpactWinnerDataColumns, "owner_scope_id") {
		t.Fatal("supplyChainImpactWinnerDataColumns missing owner_scope_id")
	}
	for name, sqlText := range map[string]string{
		"supports fact upsert": supplyfanout.UpsertSupplyChainImpactSupportsSQL,
		"supports rows upsert": supplyfanout.UpsertSupplyChainImpactSupportRowsSQL,
		"winner select":        winners.SupplyChainImpactWinnerSelectSQL,
		"winners keyed apply":  winners.ApplyWinnersKeyedSQL,
		"winners top1 apply":   winners.ApplyWinnersKeyedTop1SQL,
	} {
		if !strings.Contains(sqlText, "owner_scope_id") {
			t.Errorf("%s SQL does not project or write owner_scope_id", name)
		}
	}
	expr := pgshared.SupplyChainImpactOwnerScopeIDExpr("fact.scope_id", "fact.repository_id")
	if strings.Contains(expr, "LIKE 'oci_registry") || strings.Contains(expr, "LIKE 'package_registry") || strings.Contains(expr, "LIKE 'security_alert") {
		t.Fatalf("owner_scope_id SQL expression uses unescaped LIKE '_' wildcard: %s", expr)
	}
	if !strings.Contains(expr, "BTRIM(fact.scope_id)") || !strings.Contains(expr, "BTRIM(fact.repository_id)") {
		t.Fatalf("owner_scope_id SQL expression must BTRIM scope and repository inputs: %s", expr)
	}
	if !strings.Contains(expr, "LEFT(BTRIM(fact.scope_id), 12) = 'oci_registry'") {
		t.Fatalf("owner_scope_id SQL expression missing literal LEFT prefix match: %s", expr)
	}
	for _, want := range []string{
		"LEFT(BTRIM(fact.scope_id), 17) = 'sbom_attestation:'",
		"LEFT(BTRIM(fact.scope_id), 17) = 'sbom-attestation:'",
		"LEFT(BTRIM(fact.scope_id), 15) = 'scanner-worker:'",
		"LEFT(BTRIM(fact.scope_id), 15) = 'scanner_worker:'",
		"LEFT(BTRIM(fact.scope_id), 10) = 'aws-ssm://'",
		"LEFT(BTRIM(fact.scope_id), 6) = 'image:'",
		"LEFT(BTRIM(fact.scope_id), 16) <> 'image://derived/'",
	} {
		if !strings.Contains(expr, want) {
			t.Fatalf("owner_scope_id SQL expression missing %q: %s", want, expr)
		}
	}
}

func TestSupplyChainImpactAssetDirtyTriggerStoreEnqueueSortsAndFolds(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := telemetry.NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}

	stub := &assetDirtyTriggerStubDB{
		rows: &enqueueStubRows{items: []struct {
			scopeID  string
			inserted bool
		}{
			{scopeID: "git-repository-scope:repository:a", inserted: true},  // asset-a: 1 inserted + 1 in-batch coalesced
			{scopeID: "git-repository-scope:repository:b", inserted: false}, // asset-b: conflict update -> 1 coalesced
		}},
	}
	store := supplyfanout.NewSupplyChainImpactAssetDirtyTriggerStore(stub).WithInstruments(inst)

	inserted, coalesced, err := store.EnqueueAssetDirtyTriggers(context.Background(), []supplychaincore.AssetDirtyTrigger{
		{AssetScopeID: "git-repository-scope:repository:b", TriggerReason: "epss", SourceScopeID: "vuln-intel://first/epss"},
		{AssetScopeID: "   ", TriggerReason: "ignored", SourceScopeID: "vuln-intel://nvd/cve"},
		{AssetScopeID: "git-repository-scope:repository:a", TriggerReason: "advisory", SourceScopeID: "vuln-intel://nvd/cve"},
		{AssetScopeID: "git-repository-scope:repository:a", TriggerReason: "kev", SourceScopeID: "vuln-intel://cisa/kev"},
	})
	if err != nil {
		t.Fatalf("EnqueueAssetDirtyTriggers: %v", err)
	}
	if inserted != 1 || coalesced != 2 {
		t.Fatalf("got (inserted=%d, coalesced=%d), want (1, 2)", inserted, coalesced)
	}
	if !strings.Contains(stub.lastQuery, "ON CONFLICT (asset_scope_id) DO UPDATE") {
		t.Fatalf("query missing ON CONFLICT DO UPDATE:\n%s", stub.lastQuery)
	}
	if !strings.Contains(stub.lastQuery, "ORDER BY asset_scope_id ASC") {
		t.Fatalf("query missing ORDER BY asset_scope_id ASC:\n%s", stub.lastQuery)
	}
	gotScopes := upsertArgStrings(t, stub.lastArgs[0])
	wantScopes := []string{"git-repository-scope:repository:a", "git-repository-scope:repository:b"}
	if !slices.Equal(gotScopes, wantScopes) {
		t.Fatalf("sorted scopes = %v, want %v", gotScopes, wantScopes)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	seenEnqueued := false
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name == "eshu_dp_supply_chain_impact_asset_dirty_triggers_enqueued_total" {
				seenEnqueued = true
			}
		}
	}
	if !seenEnqueued {
		t.Fatal("expected eshu_dp_supply_chain_impact_asset_dirty_triggers_enqueued_total metric")
	}
}

func TestSupplyChainImpactAssetDirtyTriggerStoreListAndCompleteCAS(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC().Truncate(time.Second)
	stub := &assetDirtyTriggerStubDB{
		rows: &listTriggerStubRows{items: []supplychaincore.AssetDirtyTriggerRow{
			{
				AssetScopeID:   "git-repository-scope:repository:a",
				DirtyVersion:   3,
				TriggerReason:  "advisory",
				SourceScopeID:  "vuln-intel://nvd/cve",
				EnqueuedAt:     now.Add(-time.Minute),
				UpdatedAt:      now,
				CoalescedCount: 3,
			},
		}},
	}
	store := supplyfanout.NewSupplyChainImpactAssetDirtyTriggerStore(stub)

	listed, err := store.ListAssetDirtyTriggers(context.Background(), 10)
	if err != nil {
		t.Fatalf("ListAssetDirtyTriggers: %v", err)
	}
	if len(listed) != 1 || listed[0].AssetScopeID != "git-repository-scope:repository:a" || listed[0].DirtyVersion != 3 {
		t.Fatalf("listed = %+v", listed)
	}
	if !strings.Contains(stub.lastQuery, "ORDER BY updated_at ASC, asset_scope_id ASC") {
		t.Fatalf("list query missing oldest-first ordering:\n%s", stub.lastQuery)
	}

	stub.execResult = stubRowsAffected(1)
	deleted, err := store.CompleteAssetDirtyTrigger(context.Background(), "git-repository-scope:repository:a", 3)
	if err != nil || !deleted {
		t.Fatalf("CompleteAssetDirtyTrigger (match) = (%v, %v), want (true, nil)", deleted, err)
	}
	if !strings.Contains(stub.lastQuery, "WHERE asset_scope_id = $1") || !strings.Contains(stub.lastQuery, "dirty_version = $2") {
		t.Fatalf("complete query missing CAS predicate:\n%s", stub.lastQuery)
	}

	stub.execResult = stubRowsAffected(0)
	deleted, err = store.CompleteAssetDirtyTrigger(context.Background(), "git-repository-scope:repository:a", 3)
	if err != nil || deleted {
		t.Fatalf("CompleteAssetDirtyTrigger (stale) = (%v, %v), want (false, nil)", deleted, err)
	}

	if _, err := store.CompleteAssetDirtyTrigger(context.Background(), "", 1); err == nil {
		t.Fatal("expected error for blank asset_scope_id")
	}
	if _, err := store.CompleteAssetDirtyTrigger(context.Background(), "git-repository-scope:repository:a", 0); err == nil {
		t.Fatal("expected error for non-positive observedVersion")
	}
}

func TestCompleteClaimedAssetDirtyTriggerRecordsCompletedOnlyOnHitAndNotRequeuedOnMiss(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := telemetry.NewInstruments(provider.Meter("test-claimed-complete"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	stub := &assetDirtyTriggerStubDB{}
	store := supplyfanout.NewSupplyChainImpactAssetDirtyTriggerStore(stub).WithInstruments(inst)
	ctx := context.Background()

	// CAS miss (0 rows affected) must NOT record requeued or lease_lost: the
	// consumer classifies the miss after ReleaseAssetDirtyTriggerClaim runs.
	stub.execResult = stubRowsAffected(0)
	if deleted, err := store.CompleteClaimedAssetDirtyTrigger(ctx, "git-repository-scope:repository:a", "worker-1", 2); err != nil || deleted {
		t.Fatalf("CompleteClaimedAssetDirtyTrigger (miss) = (%v, %v), want (false, nil)", deleted, err)
	}
	// CAS hit (1 row affected) records completed.
	stub.execResult = stubRowsAffected(1)
	if deleted, err := store.CompleteClaimedAssetDirtyTrigger(ctx, "git-repository-scope:repository:a", "worker-1", 2); err != nil || !deleted {
		t.Fatalf("CompleteClaimedAssetDirtyTrigger (hit) = (%v, %v), want (true, nil)", deleted, err)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	outcomes := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_supply_chain_impact_asset_dirty_triggers_completed_total" {
				continue
			}
			if sum, ok := m.Data.(metricdata.Sum[int64]); ok {
				for _, dp := range sum.DataPoints {
					if v, ok := dp.Attributes.Value("outcome"); ok {
						outcomes[v.AsString()] = dp.Value
					}
				}
			}
		}
	}
	if outcomes[telemetry.SupplyChainImpactAssetDirtyTriggerCompleteOutcomeCompleted] != 1 {
		t.Fatalf("completed outcome = %d, want 1 (all=%v)", outcomes[telemetry.SupplyChainImpactAssetDirtyTriggerCompleteOutcomeCompleted], outcomes)
	}
	if outcomes[telemetry.SupplyChainImpactAssetDirtyTriggerCompleteOutcomeRequeued] != 0 ||
		outcomes[telemetry.SupplyChainImpactAssetDirtyTriggerCompleteOutcomeLeaseLost] != 0 {
		t.Fatalf("CAS miss inside CompleteClaimedAssetDirtyTrigger must not record requeued/lease_lost; got %v", outcomes)
	}
}

func upsertArgStrings(t *testing.T, arg any) []string {
	switch values := arg.(type) {
	case array.StringArray:
		return []string(values)
	case *array.StringArray:
		return []string(*values)
	}
	if t != nil {
		t.Helper()
		t.Fatalf("argument %#v is not an array.StringArray", arg)
	}
	panic(fmt.Sprintf("argument %#v is not an array.StringArray", arg))
}
