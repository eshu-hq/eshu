// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationship

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/backstop"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill/targeted"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	pgingestion "github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func TestLoadBackstopShardWindowSQLDerivesFromCanonicalActiveRepositoryQuery(t *testing.T) {
	t.Parallel()

	if !strings.Contains(loadBackstopShardWindowSQL, backfill.ActiveRepositoryGenerationsQuery) {
		t.Fatal("loadBackstopShardWindowSQL must embed backfill.ActiveRepositoryGenerationsQuery verbatim so repo_id collision losers match BackfillAllRelationshipEvidence")
	}
}

func TestRelationshipBackstopStoreSteadyStateIssuesZeroWriteTransactions(t *testing.T) {
	t.Parallel()

	var beginCalls int
	baseTime := time.Date(2026, time.December, 6, 12, 0, 0, 0, time.UTC)
	fakeDB := &backstopProbeDB{
		onBegin: func() { beginCalls++ },
		onQuery: func(query string) db.Rows {
			switch {
			case strings.Contains(query, "identity_activity"):
				return &queueFakeRows{rows: [][]any{{sql.NullTime{Time: baseTime.Add(-time.Minute), Valid: true}}}}
			case strings.Contains(query, "shard_scopes"):
				return &queueFakeRows{rows: [][]any{{
					"git:repo-1",
					"gen-1",
					sql.NullTime{Time: baseTime, Valid: true},
					false,
					sql.NullString{String: "fp", Valid: true},
					true,
					false,
					sql.NullTime{Time: baseTime.Add(-time.Minute), Valid: true},
				}}}
			default:
				return &queueFakeRows{}
			}
		},
	}

	store := NewRelationshipBackstopStore(fakeDB, nil, nil)
	window, err := store.LoadShardWindow(context.Background(), 0, 16, "", 64)
	if err != nil {
		t.Fatalf("LoadShardWindow() error = %v", err)
	}
	if len(window.Partitions) != 1 || window.HasMore {
		t.Fatalf("window = %+v, want 1 partition with HasMore=false", window)
	}

	identityAt := baseTime
	res, err := store.RepairPartitions(
		context.Background(),
		backstop.CorpusState{LatestProducerIdentityActivation: &identityAt},
		nil,
		[]backstop.Partition{window.Partitions[0].Partition},
	)
	if err != nil {
		t.Fatalf("RepairPartitions() error = %v", err)
	}
	if beginCalls != 0 || res.RelationshipPublished != 0 || len(res.ReopenedByDomain) != 0 {
		t.Fatalf("steady state RepairPartitions began=%d txs res=%+v, want 0", beginCalls, res)
	}
}

func TestRelationshipBackstopStoreCorrelationReopenPreservesL1L2Ordering(t *testing.T) {
	t.Parallel()

	var reopenedOrder []string
	var txCommitted bool
	queries := pgingestion.TargetedProductionQueries()
	fakeDB := &backstopProbeDB{
		onQuery: func(query string) db.Rows {
			switch query {
			case queries.DeployableUnit:
				return &queueFakeRows{rows: [][]any{{"wi-du-b", true}, {"wi-du-skip", false}, {"wi-du-a", true}}}
			case queries.WorkloadMaterialization:
				return &queueFakeRows{rows: [][]any{{"wi-wm-1", true}}}
			case queries.ServiceCatalogCorrelation:
				return &queueFakeRows{}
			case queries.KubernetesCorrelationMaterialization:
				return &queueFakeRows{rows: [][]any{{"wi-k8s-2", true}, {"wi-k8s-1", true}}}
			case queries.ContainerImageIdentity:
				return &queueFakeRows{}
			case queries.AWSCloudRuntimeDrift:
				return &queueFakeRows{rows: [][]any{{"wi-aws-b", true}, {"wi-aws-a", true}}}
			default:
				return &queueFakeRows{}
			}
		},
		onExec: func(query string, args []any) (sql.Result, error) {
			if strings.Contains(query, "UPDATE fact_work_items") && len(args) > 1 {
				reopenedOrder = append(reopenedOrder, strings.TrimSpace(toStringSliceReopenArg(args[1])))
			}
			return fakeResultWithRowsAffected{rowsAffected: 1}, nil
		},
		onCommit: func() { txCommitted = true },
	}

	identityAt := time.Date(2026, time.December, 6, 12, 0, 0, 0, time.UTC)
	store := NewRelationshipBackstopStore(fakeDB, nil, nil)
	res, err := store.RepairPartitions(
		context.Background(),
		backstop.CorpusState{LatestProducerIdentityActivation: &identityAt},
		nil,
		[]backstop.Partition{{ScopeID: "scope-1", GenerationID: "gen-1"}},
	)
	if err != nil {
		t.Fatalf("RepairPartitions() error = %v", err)
	}
	if !txCommitted {
		t.Fatal("correlation reopen tx did not commit")
	}
	wantOrder := []string{
		"wi-du-a,wi-du-b",
		"wi-wm-1",
		"wi-k8s-1,wi-k8s-2",
		"wi-aws-a,wi-aws-b",
	}
	if !reflect.DeepEqual(reopenedOrder, wantOrder) {
		t.Fatalf("reopen L1/L2 batch order = %v, want %v", reopenedOrder, wantOrder)
	}
	if res.ReopenedByDomain[string(reducer.DomainDeployableUnitCorrelation)] != 1 {
		t.Fatalf("ReopenedByDomain = %v", res.ReopenedByDomain)
	}
}

// TestRelationshipBackstopStoreReopensOnlyChangedKubernetesTopologyItems proves
// the backstop lists kubernetes_topology_materialization through the
// bridge-epoch-gated partition listing (never errors as an unsupported domain)
// and re-opens only the items whose epoch verdict is changed (#12231).
func TestRelationshipBackstopStoreReopensOnlyChangedKubernetesTopologyItems(t *testing.T) {
	t.Parallel()

	var reopenedOrder []string
	queries := pgingestion.TargetedProductionQueries()
	fakeDB := &backstopProbeDB{
		onQuery: func(query string) db.Rows {
			if query == queries.KubernetesTopologyMaterialization {
				return &queueFakeRows{rows: [][]any{{"wi-topo-b", true}, {"wi-topo-quiet", false}, {"wi-topo-a", true}}}
			}
			return &queueFakeRows{}
		},
		onExec: func(query string, args []any) (sql.Result, error) {
			if strings.Contains(query, "UPDATE fact_work_items") && len(args) > 1 {
				reopenedOrder = append(reopenedOrder, strings.TrimSpace(toStringSliceReopenArg(args[1])))
			}
			return fakeResultWithRowsAffected{rowsAffected: 2}, nil
		},
	}
	identityAt := time.Date(2026, time.December, 6, 12, 0, 0, 0, time.UTC)
	store := NewRelationshipBackstopStore(fakeDB, nil, nil)
	res, err := store.RepairPartitions(
		context.Background(),
		backstop.CorpusState{LatestProducerIdentityActivation: &identityAt},
		nil,
		[]backstop.Partition{{ScopeID: "scope-1", GenerationID: "gen-1"}},
	)
	if err != nil {
		t.Fatalf("RepairPartitions() error = %v", err)
	}
	if want := []string{"wi-topo-a,wi-topo-b"}; !reflect.DeepEqual(reopenedOrder, want) {
		t.Fatalf("reopen batches = %v, want %v (the quiet item stays succeeded)", reopenedOrder, want)
	}
	if got := res.ReopenedByDomain[string(reducer.DomainKubernetesTopologyMaterialization)]; got != 2 {
		t.Fatalf("ReopenedByDomain = %v, want kubernetes_topology_materialization=2", res.ReopenedByDomain)
	}
}

// TestRelationshipBackstopStoreReopensOnlyChangedKubernetesCorrelationItems
// proves the backstop lists kubernetes_correlation_materialization through
// the OCI-epoch-gated partition listing, like the maintenance reopen, so an
// unchanged item stays succeeded and only changed items re-open. The legacy
// updated_at-before-identity-activation listing re-opened every item older
// than the newest activation, whether or not its epoch moved (#12231).
func TestRelationshipBackstopStoreReopensOnlyChangedKubernetesCorrelationItems(t *testing.T) {
	t.Parallel()

	var reopenedOrder []string
	queries := pgingestion.TargetedProductionQueries()
	fakeDB := &backstopProbeDB{
		onQuery: func(query string) db.Rows {
			if query == queries.KubernetesCorrelationMaterialization {
				return &queueFakeRows{rows: [][]any{{"wi-k8s-b", true}, {"wi-k8s-quiet", false}, {"wi-k8s-a", true}}}
			}
			return &queueFakeRows{}
		},
		onExec: func(query string, args []any) (sql.Result, error) {
			if strings.Contains(query, "UPDATE fact_work_items") && len(args) > 1 {
				reopenedOrder = append(reopenedOrder, strings.TrimSpace(toStringSliceReopenArg(args[1])))
			}
			return fakeResultWithRowsAffected{rowsAffected: 2}, nil
		},
	}
	store := NewRelationshipBackstopStore(fakeDB, nil, nil)
	// No identity activation recorded: the epoch gate, not the activation
	// timestamp, decides whether an item re-opens.
	res, err := store.RepairPartitions(
		context.Background(),
		backstop.CorpusState{},
		nil,
		[]backstop.Partition{{ScopeID: "scope-1", GenerationID: "gen-1"}},
	)
	if err != nil {
		t.Fatalf("RepairPartitions() error = %v", err)
	}
	if want := []string{"wi-k8s-a,wi-k8s-b"}; !reflect.DeepEqual(reopenedOrder, want) {
		t.Fatalf("reopen batches = %v, want %v (the quiet item stays succeeded)", reopenedOrder, want)
	}
	if got := res.ReopenedByDomain[string(reducer.DomainKubernetesCorrelationMaterialization)]; got != 2 {
		t.Fatalf("ReopenedByDomain = %v, want kubernetes_correlation_materialization=2", res.ReopenedByDomain)
	}
}

func TestRelationshipBackstopStoreChunksDriftedPartitionsIntoBoundedBatches(t *testing.T) {
	t.Parallel()

	fakeDB := &backstopProbeDB{
		onQuery: func(string) db.Rows { return &queueFakeRows{} },
	}
	store := NewRelationshipBackstopStore(fakeDB, nil, nil)
	var batchSizes []int
	var seenOrder []string
	store.runTargeted = func(_ context.Context, owed []targeted.OwedPartition) (targeted.TargetedMaintenanceResult, error) {
		batchSizes = append(batchSizes, len(owed))
		affected := make([]targeted.OwedPartition, 0, len(owed))
		for _, p := range owed {
			seenOrder = append(seenOrder, p.ScopeID)
			affected = append(affected, p)
		}
		return targeted.TargetedMaintenanceResult{
			Published: len(owed),
			Affected:  affected,
		}, nil
	}

	drifted := make([]backstop.Partition, 0, 20)
	for i := 0; i < 20; i++ {
		drifted = append(drifted, backstop.Partition{
			ScopeID:      fmt.Sprintf("git:repo-%02d", i),
			GenerationID: fmt.Sprintf("gen-%02d", i),
		})
	}
	res, err := store.RepairPartitions(context.Background(), backstop.CorpusState{}, drifted, drifted)
	if err != nil {
		t.Fatalf("RepairPartitions() error = %v", err)
	}
	if want := []int{8, 8, 4}; !reflect.DeepEqual(batchSizes, want) {
		t.Fatalf("targeted maintenance batch sizes = %v, want %v", batchSizes, want)
	}
	if res.RelationshipPublished != 20 {
		t.Fatalf("RelationshipPublished = %d, want 20", res.RelationshipPublished)
	}
	if len(seenOrder) != 20 || seenOrder[0] != "git:repo-00" || seenOrder[19] != "git:repo-19" {
		t.Fatalf("seenOrder = %v, want deterministic 20-partition sequence", seenOrder)
	}

	// Failure in batch 2 stops immediately and returns the wrapped error.
	sentinel := errors.New("chunk-2-boom")
	calls := 0
	store.runTargeted = func(_ context.Context, _ []targeted.OwedPartition) (targeted.TargetedMaintenanceResult, error) {
		calls++
		if calls == 2 {
			return targeted.TargetedMaintenanceResult{}, sentinel
		}
		return targeted.TargetedMaintenanceResult{Published: 1}, nil
	}
	if _, err := store.RepairPartitions(context.Background(), backstop.CorpusState{}, drifted, drifted); !errors.Is(err, sentinel) {
		t.Fatalf("RepairPartitions(batch 2 err) = %v, want %v", err, sentinel)
	}
	if calls != 2 {
		t.Fatalf("targeted calls after batch 2 failure = %d, want 2", calls)
	}
}

func toStringSliceReopenArg(v any) string {
	switch typed := v.(type) {
	case array.StringArray:
		return strings.Join(typed, ",")
	case []string:
		return strings.Join(typed, ",")
	}
	return ""
}

type backstopProbeDB struct {
	onBegin  func()
	onQuery  func(query string) db.Rows
	onExec   func(query string, args []any) (sql.Result, error)
	onCommit func()
}

func (b *backstopProbeDB) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	return b.onQuery(query), nil
}

func (b *backstopProbeDB) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	if b.onExec != nil {
		return b.onExec(query, args)
	}
	return fakeResultWithRowsAffected{}, nil
}

func (b *backstopProbeDB) Begin(context.Context) (db.Transaction, error) {
	if b.onBegin != nil {
		b.onBegin()
	}
	return &backstopProbeTx{db: b}, nil
}

type backstopProbeTx struct{ db *backstopProbeDB }

func (t *backstopProbeTx) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return t.db.QueryContext(ctx, query, args...)
}

func (t *backstopProbeTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return t.db.ExecContext(ctx, query, args...)
}

func (t *backstopProbeTx) Commit() error {
	if t.db.onCommit != nil {
		t.db.onCommit()
	}
	return nil
}

func (t *backstopProbeTx) Rollback() error { return nil }

// TestNewRelationshipBackstopStoreWiresReducerCaller proves the reducer
// targeted-maintenance construction site carries the reducer caller (and
// the sweep instruments) onto its ingestion store, so the backfill seam
// emits caller=reducer instead of unknown.
func TestNewRelationshipBackstopStoreWiresReducerCaller(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments(): %v", err)
	}
	store := NewRelationshipBackstopStore(&fakeExecQueryer{}, nil, inst)
	if store.ingestion.TerraformBackendCaller != tfstate.TerraformBackendCallerReducer {
		t.Fatalf("ingestion caller = %q, want %q", store.ingestion.TerraformBackendCaller, tfstate.TerraformBackendCallerReducer)
	}
	if store.ingestion.Instruments != inst {
		t.Fatal("ingestion instruments not wired, want the sweep instruments")
	}
}
