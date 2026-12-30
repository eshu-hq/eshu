// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package maintenance

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	advisoryrollup "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/advisory/rollup"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	runtimecfg "github.com/eshu-hq/eshu/go/internal/runtime"
	pgaccess "github.com/eshu-hq/eshu/go/internal/runtime/postgres"
	runtimeprofile "github.com/eshu-hq/eshu/go/internal/runtime/profile"
	pgadvisoryrollup "github.com/eshu-hq/eshu/go/internal/storage/postgres/advisory/rollup"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	intentsstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/intents"
	supplywinners "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/winners"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"go.opentelemetry.io/otel/trace"
)

// SupplyChainImpactWinnersReadRoutingEnv is the reader routing mode env var
// honored for LSN-fenced standby routing (#11938).
const SupplyChainImpactWinnersReadRoutingEnv = "ESHU_POSTGRES_READ_ROUTING"

// winnersStaleAccessOpenBackoff paces standby-reader open retries. It matches
// the shared Postgres ping retry (postgresPingBackoff in
// internal/runtime/data_stores.go): a single dial is fragile against a
// Postgres that passed pg_isready but is still finishing startup, and a retry
// a few hundred milliseconds later clears it.
const winnersStaleAccessOpenBackoff = 250 * time.Millisecond

// winnersStaleAccessOpenBudget bounds the deferred stale-reader open
// (#11306). A replica restart observed in the field needed about 40s before
// the reader was reachable again; the budget covers that with margin while
// still failing loudly when the reader stays unreachable past it.
const winnersStaleAccessOpenBudget = 5 * time.Minute

// winnersStaleAccessOpenFunc opens the Postgres reader access. pgaccess.Open
// is the production implementation; tests inject a stub that fails with the
// reader-unavailable sentinel before succeeding.
type winnersStaleAccessOpenFunc func(context.Context, pgaccess.Config, pgaccess.Observer) (*pgaccess.Access, error)

// OpenWinnersStaleAccessWithRetry opens the reader access, retrying while the
// failure reports a reader that is not yet reachable (errors.Is(err,
// db.ErrReaderUnavailable)) until ctx expires. Any other failure returns
// immediately: a dead writer, a bad config, or a wrong topology is not a
// transient reader outage and must keep failing fast. Past the bound the last
// error returns wrapped with the stale-access prefix, so the process still
// exits loudly on the same error instead of silently falling back to the
// writer. Every wait logs its attempt and reason, so the startup wait and
// its cause are visible while the status server reports not-ready.
func OpenWinnersStaleAccessWithRetry(
	ctx context.Context,
	cfg pgaccess.Config,
	observer pgaccess.Observer,
	open winnersStaleAccessOpenFunc,
	logger *slog.Logger,
) (*pgaccess.Access, error) {
	for attempt := 1; ; attempt++ {
		access, err := open(ctx, cfg, observer)
		if err == nil {
			return access, nil
		}
		if !errors.Is(err, db.ErrReaderUnavailable) {
			return nil, fmt.Errorf("supply chain impact winners stale access: %w", err)
		}
		if ctx.Err() != nil {
			return nil, fmt.Errorf("supply chain impact winners stale access: %w", err)
		}
		if logger != nil {
			logger.Info("winners stale access waiting for reader",
				slog.Int("attempt", attempt),
				slog.Duration("retry_in", winnersStaleAccessOpenBackoff),
				slog.String("reason", pgaccess.OpenFailureSummary(err)),
			)
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("supply chain impact winners stale access: %w", err)
		case <-time.After(winnersStaleAccessOpenBackoff):
		}
	}
}

// WinnersStaleAccessRoutingError rejects a bogus routing mode at build time:
// only off (or unset) and lsn-fenced are valid (#11938, #12921).
func WinnersStaleAccessRoutingError(getenv func(string) string) error {
	switch raw := strings.TrimSpace(getenv(SupplyChainImpactWinnersReadRoutingEnv)); raw {
	case "", string(pgaccess.ReadRoutingOff), string(pgaccess.ReadRoutingLSNFenced):
		return nil
	default:
		return fmt.Errorf("supply chain impact winners stale access: ESHU_POSTGRES_READ_ROUTING must be off or lsn-fenced, got %q", raw)
	}
}

// winnersRunner is the long-running behavior the stale-access gate wraps:
// the same Run contract the hosted application serves.
type winnersRunner interface {
	Run(context.Context) error
}

// WinnersStaleAccessDeferred is the stale-reader open moved out of the
// buildObservedReducerService fail-fast path (#11306). The build returns
// quickly with the writer-backed Auditor it always built; the open, with its
// bounded retry, runs in the Runner below after the status server starts, so
// /readyz reports not-ready while the reducer waits for the reader instead
// of the process exiting before the status server listens. Past the bound
// the Runner returns the same wrapped error, so a persistently unreachable
// reader still exits loudly, never falling back to the primary.
type WinnersStaleAccessDeferred struct {
	admitted bool
	ready    atomic.Bool
	open     func(ctx context.Context) (*pgaccess.Access, func(), error)
	attach   func(access *pgaccess.Access) error
}

// NewWinnersStaleAccessDeferred builds the deferred stale-reader gate. When
// routing does not admit stale audits there is nothing to wait for, so the
// gate starts ready and the Runner passes straight through.
func NewWinnersStaleAccessDeferred(
	admitted bool,
	open func(ctx context.Context) (*pgaccess.Access, func(), error),
	attach func(access *pgaccess.Access) error,
) *WinnersStaleAccessDeferred {
	gate := &WinnersStaleAccessDeferred{admitted: admitted, open: open, attach: attach}
	if !admitted {
		gate.ready.Store(true)
	}
	return gate
}

// ReadinessProbe reports the stale-reader gate to /readyz: not-ready while
// the deferred open is still waiting for the reader, ready once the access
// is attached (or when routing never admitted the stale scans).
func (gate *WinnersStaleAccessDeferred) ReadinessProbe() runtimecfg.ReadinessProbe {
	return runtimecfg.ReadinessProbe{
		Name: "winners_stale_access",
		Check: func(context.Context) error {
			if !gate.admitted || gate.ready.Load() {
				return nil
			}
			return errors.New("winners stale reader access not yet established")
		},
	}
}

// WrapRunner returns a Runner that establishes the stale access before the
// inner service runs. Routing off passes straight through with no I/O; a
// nil access (only possible when off) skips the attach; any open or attach
// failure returns the loud wrapped error so the process exits instead of
// serving winners it cannot prove current.
func (gate *WinnersStaleAccessDeferred) WrapRunner(inner winnersRunner, logger *slog.Logger) winnersRunner {
	return &winnersStaleAccessRunner{gate: gate, inner: inner, logger: logger}
}

// winnersStaleAccessRunner establishes the deferred stale access, then runs
// the inner service. The status server is already listening while it waits,
// so the wait surfaces as not-ready; the access closes when the inner run
// returns, matching the previous shutdown order.
type winnersStaleAccessRunner struct {
	gate   *WinnersStaleAccessDeferred
	inner  winnersRunner
	logger *slog.Logger
}

// Run establishes the stale reader access with a bounded retry and then runs
// the inner service.
func (r *winnersStaleAccessRunner) Run(ctx context.Context) error {
	if !r.gate.admitted {
		return r.inner.Run(ctx)
	}
	openCtx, cancel := context.WithTimeout(ctx, winnersStaleAccessOpenBudget)
	defer cancel()
	access, cleanup, err := r.gate.open(openCtx)
	if err != nil {
		if ctx.Err() != nil {
			if r.logger != nil {
				r.logger.Info("winners stale access wait canceled by shutdown",
					slog.String("reason", pgaccess.OpenFailureSummary(err)),
				)
			}
			return nil
		}
		return err
	}
	defer cleanup()
	if access != nil {
		if err := r.gate.attach(access); err != nil {
			return err
		}
		if r.logger != nil {
			r.logger.Info("winners stale access established")
		}
	}
	r.gate.ready.Store(true)
	return r.inner.Run(ctx)
}

// Split-lane side-runner controls (#10792): all default true so single-lane
// deployments behave unchanged.
const (
	reducerMaintenanceEnabledEnv              = "ESHU_REDUCER_MAINTENANCE_ENABLED"
	supplyChainImpactWinnersEnabledEnv        = "ESHU_SUPPLY_CHAIN_IMPACT_WINNERS_ENABLED"
	advisoryCatalogRollupEnabledEnv           = "ESHU_ADVISORY_CATALOG_ROLLUP_ENABLED"
	advisoryCatalogRollupMaintainerEnabledEnv = "ESHU_ADVISORY_CATALOG_ROLLUP_MAINTAINER_ENABLED"
)

// LoadReducerMaintenanceEnabled parses ESHU_REDUCER_MAINTENANCE_ENABLED (default true).
func LoadReducerMaintenanceEnabled(getenv func(string) string) (bool, error) {
	if getenv == nil {
		return true, nil
	}
	raw := strings.TrimSpace(getenv(reducerMaintenanceEnabledEnv))
	if raw == "" {
		return true, nil
	}
	enabled, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("%s=%q: want a boolean (true/false)", reducerMaintenanceEnabledEnv, raw)
	}
	return enabled, nil
}

// ValidateReducerMaintenanceConfig fails closed on invalid maintenance and
// worker-count combinations (#10792, #11939):
//   - ESHU_REDUCER_WORKERS=0 requires ESHU_REDUCER_MAINTENANCE_ENABLED=true
//     (refuses a silent idle pod) and rejects claim domain filters.
//   - Disabling maintenance with workers > 0 requires claim domains or a local
//     ESHU_QUERY_PROFILE.
func ValidateReducerMaintenanceConfig(
	getenv func(string) string,
	enabled bool,
	claimDomains []reducercontract.Domain,
	workers int,
) error {
	if workers == 0 {
		if !enabled {
			return fmt.Errorf("%s=0 (maintenance-only mode) requires %s=true; disabling both workers and maintenance would run an idle pod", ReducerWorkersEnv, reducerMaintenanceEnabledEnv)
		}
		if len(claimDomains) > 0 {
			return fmt.Errorf("%s=0 (maintenance-only mode) cannot be combined with %s or %s", ReducerWorkersEnv, ReducerClaimDomainEnv, ReducerClaimDomainsEnv)
		}
		return nil
	}
	if enabled || len(claimDomains) > 0 {
		return nil
	}
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	profile, err := runtimeprofile.ParseQueryProfile(getenv(QueryProfileEnv))
	if err != nil {
		return err
	}
	switch profile {
	case runtimeprofile.ProfileLocalLightweight, runtimeprofile.ProfileLocalAuthoritative, runtimeprofile.ProfileLocalFullStack:
		return nil
	default:
		return fmt.Errorf("%s=false requires %s to be set or an explicit local %s profile; unrestricted production reducers must run maintenance",
			reducerMaintenanceEnabledEnv, ReducerClaimDomainsEnv, QueryProfileEnv)
	}
}

// LoadSupplyChainImpactWinnersEnabled parses ESHU_SUPPLY_CHAIN_IMPACT_WINNERS_ENABLED
// (default true). Setting false skips SupplyChainImpactWinnersMaintainer so a
// general lane does not compete with a dedicated vulnerability lane (#10792).
func LoadSupplyChainImpactWinnersEnabled(getenv func(string) string) bool {
	if getenv == nil {
		return true
	}
	return LoadBoolOrDefault(getenv, supplyChainImpactWinnersEnabledEnv, true)
}

// loadAdvisoryCatalogRollupMaintainerEnabled parses both
// ESHU_ADVISORY_CATALOG_ROLLUP_ENABLED (#10792) and the existing
// ESHU_ADVISORY_CATALOG_ROLLUP_MAINTAINER_ENABLED (#11492), defaulting true.
// Setting either to false disables AdvisoryCatalogRollupMaintainer.
func loadAdvisoryCatalogRollupMaintainerEnabled(getenv func(string) string) bool {
	if getenv == nil {
		return true
	}
	return LoadBoolOrDefault(getenv, advisoryCatalogRollupEnabledEnv, true) &&
		LoadBoolOrDefault(getenv, advisoryCatalogRollupMaintainerEnabledEnv, true)
}

// SupplyChainImpactWinnersMaintainerFor constructs the sharded supply-chain
// impact winners maintainer when enabled, or returns nil when disabled.
func SupplyChainImpactWinnersMaintainerFor(
	database db.ExecQueryer,
	leaseManager *intentsstore.SharedIntentStore,
	getenv func(string) string,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) (*supplychaincore.SupplyChainImpactWinnersMaintainer, error) {
	if !LoadSupplyChainImpactWinnersEnabled(getenv) {
		if logger != nil {
			logger.Warn(
				"supply-chain impact winners maintainer disabled (ESHU_SUPPLY_CHAIN_IMPACT_WINNERS_ENABLED=false); supply-chain impact winners reconciliation and stale-access rebuild are stopped on this lane; at least one production reducer lane must keep ESHU_SUPPLY_CHAIN_IMPACT_WINNERS_ENABLED=true",
			)
		}
		return nil, nil
	}
	shards, err := LoadSupplyChainImpactWinnersShards(getenv)
	if err != nil {
		return nil, err
	}
	store := supplywinners.NewSupplyChainImpactWinnersStore(database).WithShardCount(shards)
	return &supplychaincore.SupplyChainImpactWinnersMaintainer{
		Rebuilder:       store,
		WatermarkReader: store,
		KeyedRebuilder:  store.WithInstruments(instruments),
		DirtyLogReader:  store,
		Contract:        store.WithInstruments(instruments).WithLogger(logger),
		SupportsGate:    store,
		LeaseManager:    leaseManager,
		LeaseOwner:      defaultSupplyChainImpactWinnersLeaseOwner(),
		ShardCount:      shards,
		Logger:          logger,
		Instruments:     instruments,
		Tracer:          tracer,
	}, nil
}

// AdvisoryCatalogRollupMaintainerFor constructs the advisory catalog rollup
// maintainer when enabled, or returns nil when disabled.
func AdvisoryCatalogRollupMaintainerFor(
	database db.ExecQueryer,
	leaseManager *intentsstore.SharedIntentStore,
	getenv func(string) string,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) *advisoryrollup.Maintainer {
	if !loadAdvisoryCatalogRollupMaintainerEnabled(getenv) {
		if logger != nil {
			disabledBy := advisoryCatalogRollupEnabledEnv + "=false"
			if getenv != nil && LoadBoolOrDefault(getenv, advisoryCatalogRollupEnabledEnv, true) {
				disabledBy = advisoryCatalogRollupMaintainerEnabledEnv + "=false"
			}
			logger.Warn(
				"advisory catalog rollup maintainer disabled (" + disabledBy + "); advisory catalog rollup reconciliation is stopped on this lane; at least one production reducer lane must keep ESHU_ADVISORY_CATALOG_ROLLUP_ENABLED=true",
			)
		}
		return nil
	}
	return &advisoryrollup.Maintainer{
		Store:        pgadvisoryrollup.NewStoreWithExecQueryer(database),
		LeaseManager: leaseManager,
		LeaseOwner:   defaultAdvisoryCatalogRollupLeaseOwner(),
		Logger:       logger,
		Instruments:  instruments,
		Tracer:       tracer,
	}
}
