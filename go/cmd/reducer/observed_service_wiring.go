// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/eshu-hq/eshu/go/internal/clock"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/canonical/node"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/maintgate"
	stagedaudit "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/staged/audit"
	pgaccess "github.com/eshu-hq/eshu/go/internal/runtime/postgres"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	pgdb "github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/telemetry/snapshot"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
)

// requireAtomicParkDatabase fails reducer startup when the work-queue
// database cannot open transactions. Since #12617 a parking Fail commits
// its retry UPDATE and wait-row INSERTs in one db.Beginner transaction,
// and failIntent can only discover a non-Beginner database at the first
// deferral; this check moves that discovery to service construction. It
// lives on the reducer service's startup path, not in
// postgres.NewReducerQueue, because the enqueue-only constructors in
// cmd/ifa, cmd/projector, cmd/bootstrap-index, and the waiting auditor
// share NewReducerQueue and never park.
func requireAtomicParkDatabase(database pgdb.ExecQueryer) error {
	if _, ok := database.(pgdb.Beginner); !ok {
		return fmt.Errorf("reducer work queue database %T does not implement db.Beginner: waiting deferrals park atomically since #12617", database)
	}
	return nil
}

func buildObservedReducerService(
	ctx context.Context,
	db *sql.DB,
	neo4jExecutor sourcecypher.Executor,
	cypherExecutor reducer.CypherExecutor,
	neo4jReader node.CypherReader,
	graphReader querycontract.GraphQuery,
	getenv func(string) string,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
	meter metric.Meter,
	logger *slog.Logger,
	gate *maintgate.Gate,
) (reducer.Service, *snapshot.Refresher, *snapshot.Refresher, *winnersStaleAccessDeferred, error) {
	activeWorkers := new(atomic.Int64)
	instrumentedDB := &postgres.InstrumentedDB{
		Inner:       postgres.SQLDB{DB: db},
		Tracer:      tracer,
		Instruments: instruments,
		StoreName:   "reducer",
	}
	if err := requireAtomicParkDatabase(instrumentedDB); err != nil {
		return reducer.Service{}, nil, nil, nil, err
	}
	instrumentedNeo4j := &sourcecypher.InstrumentedExecutor{
		Inner:       neo4jExecutor,
		Tracer:      tracer,
		Instruments: instruments,
	}
	intentStore := postgres.NewSharedIntentStore(instrumentedDB)
	identityCache, err := postgres.NewIdentityEpochCache(
		instruments,
		identityCacheMaxBytes(getenv),
		postgres.WithHeartbeatInterval(reducerHeartbeatInterval),
	)
	if err != nil {
		return reducer.Service{}, nil, nil, nil, fmt.Errorf("identity epoch cache: %w", err)
	}
	lsnFencedEnabled := lsnFencedRoutingAdmitted(getenv)
	var lsnSlot *lsnFencedReaderSlot
	var lsnReader pgdb.LSNFencedReader
	if lsnFencedEnabled {
		lsnSlot = newLSNFencedReaderSlot(instrumentedDB)
		lsnReader = lsnSlot
	}
	serviceRunner, err := buildReducerServiceWithLSNReader(
		ctx,
		instrumentedDB,
		instrumentedNeo4j,
		cypherExecutor,
		intentStore,
		neo4jReader,
		graphReader,
		getenv,
		tracer,
		instruments,
		logger,
		identityCache,
		lsnReader,
		gate,
	)
	if err != nil {
		return reducer.Service{}, nil, nil, nil, err
	}
	// The winners-audit split scan (#10416 slice 1) and LSN-fenced standby
	// routing (#11938) open a standby reader access only when routing admits
	// one — and run the open after the status server starts (see run.go and
	// winners_wiring.go), so a reader that is not yet reachable reports
	// not-ready instead of exiting before the status server listens (#11306).
	if err := winnersStaleAccessRoutingError(getenv); err != nil {
		return reducer.Service{}, nil, nil, nil, err
	}
	staleGate := newWinnersStaleAccessDeferred(
		(winnersStaleAccessAdmitted(getenv) && serviceRunner.SupplyChainImpactWinnersMaintainer != nil) || lsnFencedEnabled,
		func(openCtx context.Context) (*pgaccess.Access, func(), error) {
			if lsnFencedEnabled {
				return openLSNFencedAccessIfEnabled(openCtx, getenv, meter, tracer, logger)
			}
			return openWinnersStaleAccessIfEnabled(openCtx, getenv, meter, tracer, logger)
		},
		func(standbyAccess *pgaccess.Access) error {
			if lsnFencedEnabled {
				// Attach LSN-fenced standby routing to FactStore, authorized
				// impact loader, and fan-out holder reads only (#11938). Multi-
				// minute maintenance sweeps (including winners audit) stay on
				// primary.
				lsnSlot.Set(standbyAccess)
				return nil
			}
			// Thread the stale reader to the Auditor only: verify, repair
			// queueing, and commit stay on the writer transaction either way.
			// The maintainer field is a shared pointer, so this survives the
			// service copies below.
			if maintainer := serviceRunner.SupplyChainImpactWinnersMaintainer; maintainer != nil {
				if winnersStagedAuditRouting(getenv) {
					// staged-audits runs the staged standby scan: per-scope
					// batches on one pinned member, compacted client-side. The
					// telemetry instance is shared across ticks so deferral
					// splits, gauges, and the verify discard rate accumulate
					// instead of recording into a per-tick recorder.
					stagedTelemetry := pgaccess.NewStagedAuditTelemetry()
					// #11117: export the recorder as OTEL instruments so a deferred
					// or slow staged audit is visible, not only logged.
					if err := telemetry.RegisterSupplyChainImpactWinnersStagedAuditInstruments(meter, stagedTelemetry); err != nil {
						return fmt.Errorf("register staged audit instruments: %w", err)
					}
					// #11131: the staged audit is a sweep of identifier ranges
					// with a persisted cursor; the maintainer runs ranges back
					// to back within its tick budget.
					maintainer.Auditor = &stagedaudit.StagedAuditor{
						Fleet:       pgaccess.NewStagedAuditAccessFleet(standbyAccess),
						Store:       postgres.NewSupplyChainImpactWinnersStore(instrumentedDB),
						Telemetry:   stagedTelemetry,
						RangeBudget: loadSupplyChainImpactWinnersAuditRangeBudget(getenv),
						// The keyed yield waits at most one keyed interval.
						KeyedInterval: maintainer.Interval,
						Logger:        logger,
					}
				} else {
					maintainer.Auditor = postgres.NewSupplyChainImpactWinnersStore(instrumentedDB).
						WithStaleCandidates(standbyAccess.StaleReader())
				}
			}
			return nil
		},
	)
	serviceRunner, err = withStatusSummaryWriter(serviceRunner, getenv, instrumentedDB, tracer, instruments, logger)
	if err != nil {
		return reducer.Service{}, nil, nil, nil, err
	}
	graphRefresher, postgresRefresher, err := registerReducerObservableGauges(ctx, instruments, meter, db, activeWorkers, graphOrphanObserver(serviceRunner), graphReader, getenv, logger)
	if err != nil {
		return reducer.Service{}, nil, nil, nil, err
	}
	if err := registerBatchClaimFunnelSampler(postgresRefresher, batchClaimFunnelSamplerFrom(serviceRunner.WorkSource)); err != nil {
		closePostgresGaugeResources(postgresRefresher)
		return reducer.Service{}, nil, nil, nil, err
	}
	// Size the batch-claim occupancy tracker before the run copies the
	// Service, so the gauge observer and the worker loop share one tracker
	// (#10480). Telemetry only: no claim, lock, or scheduling change.
	serviceRunner.InitBatchWorkerOccupancy()
	if err := telemetry.RegisterReducerBatchWorkerOccupancyGauge(instruments, meter, serviceRunner); err != nil {
		closePostgresGaugeResources(postgresRefresher)
		return reducer.Service{}, nil, nil, nil, fmt.Errorf("register batch worker occupancy gauge: %w", err)
	}
	// Export the configured per-domain handler bounds (0 = unbounded) so the
	// hosted alert can compare live execution age against the bound that
	// applies to it (#10866). The snapshot is taken by value: the bounds are
	// operator configuration fixed at startup.
	if err := telemetry.RegisterReducerHandlerTimeoutGauge(instruments, meter, reducerHandlerTimeoutBounds{service: serviceRunner}); err != nil {
		closePostgresGaugeResources(postgresRefresher)
		return reducer.Service{}, nil, nil, nil, fmt.Errorf("register handler timeout gauge: %w", err)
	}
	serviceRunner.Executor = newActiveWorkerExecutor(serviceRunner.Executor, activeWorkers)
	return serviceRunner, graphRefresher, postgresRefresher, staleGate, nil
}

// reducerHandlerTimeoutBounds adapts a built reducer.Service to
// telemetry.HandlerTimeoutBounds for the timeout gauge (#10866). It holds
// the Service by value: the bounds are operator configuration fixed at
// startup, so the gauge snapshots the same values the run enforces.
type reducerHandlerTimeoutBounds struct {
	service reducer.Service
}

func (b reducerHandlerTimeoutBounds) HandlerTimeoutBounds(_ context.Context) (map[string]float64, error) {
	domains := reducercontract.KnownDomains()
	configured := make(map[string]float64, len(domains))
	for _, domain := range domains {
		configured[string(domain)] = b.service.HandlerTimeoutFor(domain).Seconds()
	}
	return configured, nil
}

// lsnFencedRoutingAdmitted reports whether ESHU_POSTGRES_READ_ROUTING enables
// LSN-fenced standby routing for bounded heavy supply-chain reads (#11938).
func lsnFencedRoutingAdmitted(getenv func(string) string) bool {
	if getenv == nil {
		return false
	}
	return strings.TrimSpace(getenv(supplyChainImpactWinnersReadRoutingEnv)) == string(pgaccess.ReadRoutingLSNFenced)
}

// openLSNFencedAccessIfEnabled opens the Postgres reader access and wires the
// OTel observer and pool metrics when ESHU_POSTGRES_READ_ROUTING=lsn-fenced (#11938).
func openLSNFencedAccessIfEnabled(
	ctx context.Context,
	getenv func(string) string,
	meter metric.Meter,
	tracer trace.Tracer,
	logger *slog.Logger,
) (access *pgaccess.Access, cleanup func(), err error) {
	noop := func() {}
	if !lsnFencedRoutingAdmitted(getenv) {
		return nil, noop, nil
	}
	poolCfg, err := pgaccess.LoadConfig(getenv)
	if err != nil {
		return nil, nil, fmt.Errorf("supply chain impact lsn-fenced access: %w", err)
	}
	poolCfg.Logger = logger
	observer, err := pgaccess.NewObserver(meter, tracer)
	if err != nil {
		return nil, nil, fmt.Errorf("supply chain impact lsn-fenced access: %w", err)
	}
	access, err = openWinnersStaleAccessWithRetry(ctx, poolCfg, observer, pgaccess.Open, logger)
	if err != nil {
		return nil, nil, err
	}
	var poolMetricsReg metric.Registration
	if meter != nil {
		poolMetricsReg, err = pgaccess.RegisterPoolMetrics(meter, access)
		if err != nil {
			_ = access.Close()
			return nil, nil, fmt.Errorf("supply chain impact lsn-fenced access pool metrics: %w", err)
		}
	}
	return access, func() {
		if poolMetricsReg != nil {
			if unregErr := poolMetricsReg.Unregister(); unregErr != nil && logger != nil {
				logger.Warn("lsn-fenced access pool metrics unregister failed", "error", unregErr)
			}
		}
		if closeErr := access.Close(); closeErr != nil && logger != nil {
			logger.Warn("lsn-fenced access close failed", "error", closeErr)
		}
	}, nil
}

// lsnFencedReaderSlot publishes the deferred standby Access into value-copied
// stores (FactStore, AuthorizedSupplyChainImpactEvidenceLoader, and
// SupplyChainImpactFanOutStore) before worker loops start (#11938).
type lsnFencedReaderSlot struct {
	reader   atomic.Pointer[pgdb.LSNFencedReader]
	fallback pgdb.ExecQueryer
}

func newLSNFencedReaderSlot(fallback pgdb.ExecQueryer) *lsnFencedReaderSlot {
	return &lsnFencedReaderSlot{fallback: fallback}
}

func (s *lsnFencedReaderSlot) Set(reader pgdb.LSNFencedReader) {
	if s == nil {
		return
	}
	if reader == nil {
		s.reader.Store(nil)
		return
	}
	r := reader
	s.reader.Store(&r)
}

func (s *lsnFencedReaderSlot) ReadAtOrAfterLSN(
	ctx context.Context,
	minLSN string,
	fn func(context.Context, pgdb.Queryer) error,
) error {
	if s == nil {
		return errors.New("LSN-fenced reader slot is nil")
	}
	if ptr := s.reader.Load(); ptr != nil && *ptr != nil {
		return (*ptr).ReadAtOrAfterLSN(ctx, minLSN, fn)
	}
	beginner, ok := s.fallback.(pgdb.ReadOnlyRepeatableReadBeginner)
	if !ok {
		return errors.New("primary fallback does not support read-only repeatable-read transactions")
	}
	tx, err := beginner.BeginReadOnlyRepeatableRead(ctx)
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	if err := fn(ctx, tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	committed = true
	return nil
}

var postgresGaugeClosers sync.Map

// openReducerQueueObserver opens the reducer's Family 16 QueueObserverStore
// gauge reader against the configured read-only standby pool when
// ESHU_POSTGRES_READ_DSN names a distinct physical standby, falling back to
// primary database otherwise (#11233).
func openReducerQueueObserver(
	ctx context.Context,
	getenv func(string) string,
	database *sql.DB,
	logger *slog.Logger,
) (*postgres.QueueObserverStore, *sql.DB, func() error, error) {
	gaugeDB, closeFn, err := pgaccess.OpenStandbyGaugeReaderOrPrimary(ctx, getenv, database, logger)
	if err != nil {
		return nil, nil, nil, err
	}
	queueObserver := postgres.NewQueueObserverStore(postgres.SQLQueryer{DB: gaugeDB})
	queueObserver.Now = clock.System().Now // explicit seam (#4121); == time.Now()
	return queueObserver, gaugeDB, closeFn, nil
}

func attachPostgresGaugeCloser(refresher *snapshot.Refresher, closeFn func() error) {
	if refresher == nil || closeFn == nil {
		return
	}
	postgresGaugeClosers.Store(refresher, closeFn)
}

func closePostgresGaugeResources(refresher *snapshot.Refresher) {
	if refresher == nil {
		return
	}
	if val, ok := postgresGaugeClosers.LoadAndDelete(refresher); ok {
		if closeFn, ok := val.(func() error); ok && closeFn != nil {
			_ = closeFn()
		}
	}
}
