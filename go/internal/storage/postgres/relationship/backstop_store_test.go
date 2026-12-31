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

	"github.com/jackc/pgx/v5/pgconn"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	sdkmetricdata "go.opentelemetry.io/otel/sdk/metric/metricdata"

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

type orphanErrRows struct {
	nextCalls int
	scanErr   error
	iterErr   error
}

func (r *orphanErrRows) Next() bool {
	if r.scanErr != nil && r.nextCalls == 0 {
		r.nextCalls++
		return true
	}
	return false
}
func (r *orphanErrRows) Scan(...any) error { return r.scanErr }
func (r *orphanErrRows) Err() error        { return r.iterErr }
func (r *orphanErrRows) Close() error      { return nil }

type orphanQueryErrDB struct {
	queryErr error
	rows     db.Rows
}

func (d orphanQueryErrDB) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	if d.queryErr != nil {
		return nil, d.queryErr
	}
	return d.rows, nil
}

func (d orphanQueryErrDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return fakeResultWithRowsAffected{}, nil
}

type orphanBeginErrDB struct {
	rows     db.Rows
	beginErr error
}

func (d orphanBeginErrDB) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return d.rows, nil
}

func (d orphanBeginErrDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return fakeResultWithRowsAffected{}, nil
}

func (d orphanBeginErrDB) Begin(context.Context) (db.Transaction, error) {
	return nil, d.beginErr
}

func TestRetractOrphanedSupersededCrossRepoDependenciesUnit(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	now := time.Date(2026, time.December, 31, 16, 0, 0, 0, time.UTC)

	// Nil DB or empty scopeIDs returns (0, nil) without querying.
	if n, err := RetractOrphanedSupersededCrossRepoDependencies(ctx, nil, []string{"git:a"}, nil, now); err != nil || n != 0 {
		t.Fatalf("nil db = (%d, %v), want (0, nil)", n, err)
	}
	qErr := errors.New("must not query")
	if n, err := RetractOrphanedSupersededCrossRepoDependencies(ctx, orphanQueryErrDB{queryErr: qErr}, nil, nil, now); err != nil || n != 0 {
		t.Fatalf("empty scopes = (%d, %v), want (0, nil)", n, err)
	}
	// RepairPartitions with empty allWindow must not query orphan SQL.
	emptyStore := NewRelationshipBackstopStore(orphanQueryErrDB{queryErr: qErr}, nil, nil)
	if _, err := emptyStore.RepairPartitions(ctx, backstop.CorpusState{}, nil, nil); err != nil {
		t.Fatalf("RepairPartitions(empty allWindow) error = %v", err)
	}

	// Query error wrapped.
	if _, err := RetractOrphanedSupersededCrossRepoDependencies(ctx, orphanQueryErrDB{queryErr: qErr}, []string{"git:a"}, nil, now); !errors.Is(err, qErr) {
		t.Fatalf("query error = %v, want wrapped %v", err, qErr)
	}

	// Scan error wrapped.
	scanErr := errors.New("scan boom")
	if _, err := RetractOrphanedSupersededCrossRepoDependencies(ctx, orphanQueryErrDB{rows: &orphanErrRows{scanErr: scanErr}}, []string{"git:a"}, nil, now); !errors.Is(err, scanErr) {
		t.Fatalf("scan error = %v, want wrapped %v", err, scanErr)
	}

	// Rows.Err wrapped.
	iterErr := errors.New("iter boom")
	if _, err := RetractOrphanedSupersededCrossRepoDependencies(ctx, orphanQueryErrDB{rows: &orphanErrRows{iterErr: iterErr}}, []string{"git:a"}, nil, now); !errors.Is(err, iterErr) {
		t.Fatalf("iter error = %v, want wrapped %v", err, iterErr)
	}

	// Rows with any blank identity field are skipped and never begin a tx.
	blankRows := &queueFakeRows{rows: [][]any{
		{" ", "repo-a", "gen-1", "gen-0"},
		{"git:a", " ", "gen-1", "gen-0"},
		{"git:a", "repo-a", " ", "gen-0"},
		{"git:a", "repo-a", "gen-1", " "},
	}}
	beginErr := errors.New("begin boom")
	if n, err := RetractOrphanedSupersededCrossRepoDependencies(ctx, orphanBeginErrDB{rows: blankRows, beginErr: beginErr}, []string{"git:a"}, nil, now); err != nil || n != 0 {
		t.Fatalf("blank rows = (%d, %v), want (0, nil)", n, err)
	}

	// Writer transaction error is wrapped.
	validRow := &queueFakeRows{rows: [][]any{{"git:a", "repo-a", "gen-2", "gen-1"}}}
	if _, err := RetractOrphanedSupersededCrossRepoDependencies(ctx, orphanBeginErrDB{rows: validRow, beginErr: beginErr}, []string{"git:a"}, nil, now); !errors.Is(err, beginErr) {
		t.Fatalf("replace error = %v, want wrapped %v", err, beginErr)
	}

	// Happy path replaces intents AND activates the target relationship
	// generation (through activateWithConsumerWake with active-generation
	// fence) so GateOnActive admits repo_dependency_projection; records counter
	// with non-nil instruments and tolerates nil instruments.
	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments(): %v", err)
	}
	var activatedCount int
	var replaceTxCount int
	probe := &backstopProbeDB{
		onBegin: func() { replaceTxCount++ },
		onQuery: func(query string) db.Rows {
			switch {
			case query == listOrphanedSupersededCrossRepoSQL:
				return &queueFakeRows{rows: [][]any{{"git:a", "repo-a", "gen-2", "gen-1"}}}
			case strings.Contains(query, "reducer_waiting_items"):
				return &queueFakeRows{rows: [][]any{{int64(0), int64(0)}}}
			default:
				return &queueFakeRows{}
			}
		},
		onExec: func(query string, _ []any) (sql.Result, error) {
			if query == activateOrphanedRetractionGenerationSQL {
				activatedCount++
				return fakeResultWithRowsAffected{rowsAffected: 1}, nil
			}
			return fakeResultWithRowsAffected{rowsAffected: 1}, nil
		},
	}
	n, err := RetractOrphanedSupersededCrossRepoDependencies(ctx, probe, []string{"git:a"}, inst, now)
	if err != nil || n != 1 {
		t.Fatalf("happy path = (%d, %v), want (1, nil)", n, err)
	}
	if activatedCount != 1 {
		t.Fatalf("activateOrphanedRetractionGenerationSQL execs = %d, want 1", activatedCount)
	}
	if replaceTxCount != 2 {
		t.Fatalf("happy path tx count = %d, want 2 (replace + activate)", replaceTxCount)
	}

	// Crash-recovery / activation-only row (acceptedGenerationID ==
	// activeGenerationID) skips redundant ReplaceRepoDependencyGenerationIntents,
	// activates the relationship generation, and does NOT over-report the
	// retraction counter.
	var recoveryTxCount, recoveryActivated int
	recoveryProbe := &backstopProbeDB{
		onBegin: func() { recoveryTxCount++ },
		onQuery: func(query string) db.Rows {
			switch {
			case query == listOrphanedSupersededCrossRepoSQL:
				return &queueFakeRows{rows: [][]any{{"git:a", "repo-a", "gen-2", "gen-2"}}}
			case strings.Contains(query, "reducer_waiting_items"):
				return &queueFakeRows{rows: [][]any{{int64(0), int64(0)}}}
			default:
				return &queueFakeRows{}
			}
		},
		onExec: func(query string, _ []any) (sql.Result, error) {
			if query == activateOrphanedRetractionGenerationSQL {
				recoveryActivated++
			}
			return fakeResultWithRowsAffected{rowsAffected: 1}, nil
		},
	}
	if nRec, err := RetractOrphanedSupersededCrossRepoDependencies(ctx, recoveryProbe, []string{"git:a"}, inst, now); err != nil || nRec != 1 {
		t.Fatalf("activation-only recovery = (%d, %v), want (1, nil)", nRec, err)
	}
	if recoveryTxCount != 1 || recoveryActivated != 1 {
		t.Fatalf("activation-only recovery txs=%d activated=%d, want (1, 1)", recoveryTxCount, recoveryActivated)
	}

	// Stale fence: when activateOrphanedRetractionGenerationSQL affects 0 rows
	// (scope moved on or deployment_mapping enqueued), skip cleanly without
	// incrementing count or counter.
	staleFenceProbe := &backstopProbeDB{
		onQuery: func(query string) db.Rows {
			if query == listOrphanedSupersededCrossRepoSQL {
				return &queueFakeRows{rows: [][]any{{"git:a", "repo-a", "gen-2", "gen-1"}}}
			}
			return &queueFakeRows{}
		},
		onExec: func(query string, _ []any) (sql.Result, error) {
			if query == activateOrphanedRetractionGenerationSQL {
				return fakeResultWithRowsAffected{rowsAffected: 0}, nil
			}
			return fakeResultWithRowsAffected{rowsAffected: 1}, nil
		},
	}
	if nStale, err := RetractOrphanedSupersededCrossRepoDependencies(ctx, staleFenceProbe, []string{"git:a"}, inst, now); err != nil || nStale != 0 {
		t.Fatalf("stale fence = (%d, %v), want (0, nil)", nStale, err)
	}

	// Contention isolation: lock_timeout (55P03 -> ActivationWakeContentionError)
	// on one scope skips that scope and still processes the next target instead
	// of aborting the batch and downstream correlation reopen waves.
	contendCalls := 0
	contentionProbe := &backstopProbeDB{
		onQuery: func(query string) db.Rows {
			switch {
			case query == listOrphanedSupersededCrossRepoSQL:
				return &queueFakeRows{rows: [][]any{
					{"git:contended", "repo-c", "gen-2", "gen-2"},
					{"git:ok", "repo-ok", "gen-3", "gen-3"},
				}}
			case strings.Contains(query, "reducer_waiting_items"):
				return &queueFakeRows{rows: [][]any{{int64(0), int64(0)}}}
			default:
				return &queueFakeRows{}
			}
		},
		onExec: func(query string, _ []any) (sql.Result, error) {
			if query == activateOrphanedRetractionGenerationSQL {
				contendCalls++
				if contendCalls == 1 {
					return nil, &pgconn.PgError{Code: "55P03", Message: "lock timeout"}
				}
			}
			return fakeResultWithRowsAffected{rowsAffected: 1}, nil
		},
	}
	if nContend, err := RetractOrphanedSupersededCrossRepoDependencies(ctx, contentionProbe, []string{"git:contended", "git:ok"}, nil, now); err != nil || nContend != 1 {
		t.Fatalf("contention batch = (%d, %v), want (1, nil)", nContend, err)
	}
	if contendCalls != 2 {
		t.Fatalf("contention batch activate attempts = %d, want 2", contendCalls)
	}

	// Non-contention activation error is wrapped and returned.
	actErr := errors.New("activate boom")
	actErrProbe := &backstopProbeDB{
		onQuery: func(query string) db.Rows {
			if query == listOrphanedSupersededCrossRepoSQL {
				return &queueFakeRows{rows: [][]any{{"git:a", "repo-a", "gen-2", "gen-1"}}}
			}
			return &queueFakeRows{}
		},
		onExec: func(query string, _ []any) (sql.Result, error) {
			if query == activateOrphanedRetractionGenerationSQL {
				return nil, actErr
			}
			return fakeResultWithRowsAffected{rowsAffected: 1}, nil
		},
	}
	if _, err := RetractOrphanedSupersededCrossRepoDependencies(ctx, actErrProbe, []string{"git:a"}, nil, now); !errors.Is(err, actErr) {
		t.Fatalf("activation error = %v, want wrapped %v", err, actErr)
	}
	if activated, err := NewRelationshipStore(actErrProbe).ActivateOrphanedRetractionGeneration(ctx, "gen-2", "git:a"); activated || !errors.Is(err, actErr) {
		t.Fatalf("ActivateOrphanedRetractionGeneration(err) = (%v, %v), want (false, wrapped %v)", activated, err, actErr)
	}

	// Nil instruments and Instruments with nil RelationshipGenerationRetractions must not panic.
	noRetractInst := *inst
	noRetractInst.RelationshipGenerationRetractions = nil
	if n2, err := RetractOrphanedSupersededCrossRepoDependencies(ctx, probe, []string{"git:a"}, &noRetractInst, time.Time{}); err != nil || n2 != 1 {
		t.Fatalf("nil counter instruments = (%d, %v), want (1, nil)", n2, err)
	}
	if n3, err := RetractOrphanedSupersededCrossRepoDependencies(ctx, probe, []string{"git:a"}, nil, now); err != nil || n3 != 1 {
		t.Fatalf("nil instruments = (%d, %v), want (1, nil)", n3, err)
	}
	var rm sdkmetricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect(): %v", err)
	}
	var gotCount int64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name == "eshu_dp_relationship_generation_retractions_total" {
				if sum, ok := m.Data.(sdkmetricdata.Sum[int64]); ok {
					for _, dp := range sum.DataPoints {
						if k, ok := dp.Attributes.Value("kind"); ok && k.AsString() == RetractionKindOrphanedSupersededCrossRepo {
							gotCount += dp.Value
						}
					}
				}
			}
		}
	}
	if gotCount != 1 {
		t.Fatalf("orphaned_superseded_cross_repo_retracted counter = %d, want 1", gotCount)
	}
}
