// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package maintenance

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/maintgate"
	runtimecfg "github.com/eshu-hq/eshu/go/internal/runtime"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	postgresdb "github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

const (
	packageManifestBackfillAdvisoryLockClass = 5318
	packageManifestBackfillAdvisoryLockID    = 7088
	argoCDScopeIndexAdvisoryLockClass        = 5318
	argoCDScopeIndexAdvisoryLockID           = 11942
	packageManifestBackfillFastPollInterval  = time.Second
	packageManifestBackfillIdlePollInterval  = 30 * time.Second
	packageManifestBackfillUnlockTimeout     = 5 * time.Second
	// defaultLockSessionStatementTimeout bounds server-side query and COMMIT
	// execution inside every lock-session transaction opened through
	// packageManifestBackfillConn.Begin (#12922).
	defaultLockSessionStatementTimeout = 60 * time.Second
	maxMaintGatePausePoll              = time.Minute
)

// StartPackageManifestConsumptionKeyBackfill starts the reducer-owned repair
// loop and returns a wait function for shutdown before the database closes.
func StartPackageManifestConsumptionKeyBackfill(
	ctx context.Context,
	run func(context.Context) error,
	logger *slog.Logger,
) func() {
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := run(ctx); err != nil && ctx.Err() == nil && logger != nil {
			logger.Error("package manifest consumption key backfill stopped", "error", err)
		}
	}()
	return func() { <-done }
}

// runPackageManifestConsumptionKeyBackfill periodically repairs old-writer
// dirty scopes. Each pass has one elected reducer owner across replicas.
func runPackageManifestConsumptionKeyBackfill(ctx context.Context, database *sql.DB, instruments *telemetry.Instruments, logger *slog.Logger) error {
	return RunPackageManifestConsumptionKeyBackfillWithGate(ctx, database, instruments, logger, nil)
}

// RunPackageManifestConsumptionKeyBackfillWithGate runs the leader-elected
// package manifest consumption-key backfill loop under gate.
func RunPackageManifestConsumptionKeyBackfillWithGate(ctx context.Context, database *sql.DB, instruments *telemetry.Instruments, logger *slog.Logger, gate *maintgate.Gate) error {
	for {
		release, paused, gateErr := acquireMaintenanceGate(
			ctx, gate, "package_manifest_backfill",
			packageManifestBackfillFastPollInterval, packageManifestBackfillIdlePollInterval,
		)
		if gateErr != nil {
			return gateErr
		}
		if paused {
			continue
		}
		var ready bool
		var dirtyScopes, cursorUpdated int64
		var sampleErr error
		started := time.Now()
		var ran bool
		var err error
		func() {
			defer release()
			ran, err = withPackageManifestBackfillLeadership(ctx, database, func(passCtx context.Context, conn *sql.Conn) error {
				bound := packageManifestBackfillConn{conn: conn}
				if err := (postgres.PackageManifestConsumptionKeyBackfill{Instruments: instruments}).Run(passCtx, bound); err != nil {
					return err
				}
				var readyErr error
				ready, readyErr = postgres.PackageManifestConsumptionKeysReady(passCtx, bound)
				if readyErr != nil {
					return readyErr
				}
				if err := conn.QueryRowContext(passCtx, `SELECT count(*) FROM (
    SELECT 1 FROM package_manifest_consumption_key_dirty_scopes LIMIT 26
) AS bounded`).Scan(&dirtyScopes); err != nil {
					sampleErr = fmt.Errorf("sample package manifest dirty scopes: %w", err)
					return nil
				}
				if err := conn.QueryRowContext(passCtx, `SELECT COALESCE((
    SELECT EXTRACT(EPOCH FROM updated_at)::bigint
    FROM package_manifest_consumption_key_backfill_progress
    WHERE marker_name = $1
), 0)`, postgres.PackageManifestConsumptionKeyBackfillMarker).Scan(&cursorUpdated); err != nil {
					sampleErr = fmt.Errorf("sample package manifest backfill cursor: %w", err)
				}
				return nil
			})
		}()
		if ctx.Err() == nil {
			recordPackageManifestBackfillPass(ctx, instruments, ran, ready, err, time.Since(started))
			if ran && err == nil && sampleErr == nil && instruments != nil {
				instruments.PackageManifestBackfillDirtyScopes.Record(ctx, dirtyScopes)
				instruments.PackageManifestBackfillCursorUpdated.Record(ctx, cursorUpdated)
			}
			if logger != nil {
				if err != nil {
					logger.Error("package manifest consumption key backfill pass failed", "error", err, "duration_seconds", time.Since(started).Seconds())
				} else if !ran {
					logger.Info("package manifest consumption key backfill contended", "duration_seconds", time.Since(started).Seconds())
				} else if sampleErr != nil {
					logger.Warn("package manifest consumption key backfill progress sample failed", "error", sampleErr, "ready", ready, "duration_seconds", time.Since(started).Seconds())
				} else {
					logger.Info("package manifest consumption key backfill pass", "ready", ready, "dirty_scopes_capped", dirtyScopes, "cursor_updated_unixtime", cursorUpdated, "duration_seconds", time.Since(started).Seconds())
				}
			}
		}
		timer := time.NewTimer(packageManifestBackfillPollInterval(ran, ready, err))
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

// recordPackageManifestBackfillPass reports every election, including contention
// and failures, with a closed outcome vocabulary.
func recordPackageManifestBackfillPass(
	ctx context.Context,
	instruments *telemetry.Instruments,
	ran, ready bool,
	passErr error,
	duration time.Duration,
) {
	if instruments == nil {
		return
	}
	outcome := "contended"
	if passErr != nil {
		outcome = "failed"
	} else if ran && ready {
		outcome = "ready"
	} else if ran {
		outcome = "incomplete"
	}
	attrs := metric.WithAttributes(attribute.String(telemetry.MetricDimensionOutcome, outcome))
	instruments.PackageManifestBackfillPasses.Add(ctx, 1, attrs)
	instruments.PackageManifestBackfillDuration.Record(ctx, duration.Seconds(), attrs)
	if ran && passErr == nil {
		instruments.PackageManifestBackfillLastSuccess.Record(ctx, time.Now().Unix())
		var readyValue int64
		if ready {
			readyValue = 1
		}
		instruments.PackageManifestBackfillReady.Record(ctx, readyValue)
	}
}

// packageManifestBackfillPollInterval advances the initial backfill and unready
// dirty-scope repair promptly while limiting idle, contended, and failed passes
// to the normal repair cadence.
func packageManifestBackfillPollInterval(ran, ready bool, err error) time.Duration {
	if ran && !ready && err == nil {
		return packageManifestBackfillFastPollInterval
	}
	return packageManifestBackfillIdlePollInterval
}

// withPackageManifestBackfillLeadership holds a session advisory lock on a
// dedicated connection while the repair pass runs its transactions on that session.
// A contending reducer skips this pass and retries on the next poll.
func withPackageManifestBackfillLeadership(
	ctx context.Context,
	database *sql.DB,
	backfill func(context.Context, *sql.Conn) error,
) (ran bool, err error) {
	return withSessionAdvisoryLeadership(
		ctx,
		database,
		packageManifestBackfillAdvisoryLockClass,
		packageManifestBackfillAdvisoryLockID,
		"package manifest backfill",
		backfill,
	)
}

// withSessionAdvisoryLeadership holds a session advisory lock on a dedicated
// connection while fn runs its statements and transactions on that same
// session. A contending replica skips this pass (ran=false, err=nil). fn must
// open transactions with packageManifestBackfillConn.Begin, not conn.BeginTx,
// so that nothing closes conn while the unlock below uses it.
func withSessionAdvisoryLeadership(
	ctx context.Context,
	database *sql.DB,
	lockClass, lockID int,
	name string,
	fn func(context.Context, *sql.Conn) error,
) (ran bool, err error) {
	conn, err := database.Conn(ctx)
	if err != nil {
		return false, fmt.Errorf("open %s lock connection: %w", name, err)
	}
	defer func() { err = errors.Join(err, conn.Close()) }()

	var locked bool
	if err := conn.QueryRowContext(ctx, "SELECT pg_try_advisory_lock($1, $2)",
		lockClass, lockID).Scan(&locked); err != nil {
		// The server may have granted the lock before the response failed.
		// Discard this session rather than return an uncertain lock to the pool.
		_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		return false, fmt.Errorf("acquire %s lock: %w", name, err)
	}
	if !locked {
		return false, nil
	}
	defer func() {
		unlockCtx, cancel := context.WithTimeout(context.Background(), packageManifestBackfillUnlockTimeout)
		defer cancel()
		var unlocked bool
		unlockErr := conn.QueryRowContext(unlockCtx, "SELECT pg_advisory_unlock($1, $2)",
			lockClass, lockID).Scan(&unlocked)
		if unlockErr != nil || !unlocked {
			// The session must not return to the pool while it may still hold
			// the lock; a later try on that session would be reentrant.
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
			if unlockErr != nil {
				err = errors.Join(err, fmt.Errorf("release %s lock: %w", name, unlockErr))
			} else {
				err = errors.Join(err, fmt.Errorf("release %s lock: session did not hold lock", name))
			}
		}
	}()
	return true, fn(ctx, conn)
}

// packageManifestBackfillConn keeps the backfill's transactions on the same
// session as its advisory lock, including when the pool permits one connection.
// Every transaction opened through Begin applies SET LOCAL statement_timeout so
// a slow server query cannot hold an advisory lock and stall shutdown
// indefinitely (#12922). A zero statementTimeout defaults to
// defaultLockSessionStatementTimeout (60s); a negative value disables the
// transaction-local timeout.
type packageManifestBackfillConn struct {
	conn             *sql.Conn
	statementTimeout time.Duration
}

func (c packageManifestBackfillConn) effectiveStatementTimeout() time.Duration {
	if c.statementTimeout < 0 {
		return 0
	}
	if c.statementTimeout == 0 {
		return defaultLockSessionStatementTimeout
	}
	return c.statementTimeout
}

func (c packageManifestBackfillConn) QueryContext(ctx context.Context, query string, args ...any) (postgresdb.Rows, error) {
	return c.conn.QueryContext(ctx, query, args...)
}

func (c packageManifestBackfillConn) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return c.conn.ExecContext(ctx, query, args...)
}

// Begin opens a transaction on the lock session that only the caller's
// goroutine can end. When a BeginTx context is cancelled, database/sql rolls the
// Tx back from its own goroutine. pgx has no driver.Validator, so that rollback
// discards and closes the *sql.Conn, and a deferred pg_advisory_unlock entering
// the Conn during the close gets a nil driver connection and panics (#12525).
// The Tx therefore does not inherit cancellation. Immediately after BEGIN,
// Begin executes SET LOCAL statement_timeout (default 60s) so PostgreSQL bounds
// server-side statement and COMMIT execution (#12922), rolling back cleanly on
// the caller's goroutine if SET LOCAL fails. Commit rolls back by itself when
// ctx is done; otherwise the caller ends the Tx with Commit or Rollback, on
// every path. Statements still take ctx. A done ctx refuses Begin and turns
// Commit into a rollback that returns the context error. An in-flight BEGIN,
// COMMIT or ROLLBACK is not interrupted by ctx.
func (c packageManifestBackfillConn) Begin(ctx context.Context) (postgresdb.Transaction, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	tx, err := c.conn.BeginTx(context.WithoutCancel(ctx), nil)
	if err != nil {
		return nil, err
	}
	if timeout := c.effectiveStatementTimeout(); timeout > 0 {
		ms := max(int64(1), timeout.Milliseconds())
		if _, err := tx.ExecContext(context.WithoutCancel(ctx), fmt.Sprintf("SET LOCAL statement_timeout = '%dms'", ms)); err != nil {
			return nil, errors.Join(fmt.Errorf("set lock-session statement_timeout: %w", err), tx.Rollback())
		}
	}
	return packageManifestBackfillTx{SQLTx: postgres.SQLTx{Tx: tx}, passCtx: ctx}, nil
}

// NewGeneralMaintenanceGate constructs the one shared maintenance gate used by
// the general backfill loops started in startGeneralMaintenanceLoops (#12922).
func NewGeneralMaintenanceGate(database *sql.DB, instruments *telemetry.Instruments, logger *slog.Logger) *maintgate.Gate {
	var queryer postgresdb.Queryer
	if database != nil {
		queryer = postgres.SQLDB{DB: database}
	}
	return maintgate.New(maintgate.Config{
		DB:          queryer,
		Logger:      logger,
		Instruments: instruments,
	})
}

// acquireMaintenanceGate checks the shared maintenance gate before a backfill
// loop opens an advisory-lock session. When paused, it sleeps for the
// appropriate backoff and reports paused=true so the loop skips this tick.
func acquireMaintenanceGate(
	ctx context.Context,
	gate *maintgate.Gate,
	loopName string,
	fastPoll, idlePoll time.Duration,
) (release func(), paused bool, err error) {
	if gate == nil {
		return func() {}, false, nil
	}
	release, reason, gateErr := gate.Acquire(ctx, loopName)
	if ctx.Err() != nil {
		if release != nil {
			release()
		}
		return nil, false, ctx.Err()
	}
	if reason != "" || gateErr != nil {
		if release != nil {
			release()
		}
		if sleepErr := sleepWithContext(ctx, maintGatePausePollInterval(reason, fastPoll, idlePoll)); sleepErr != nil {
			return nil, false, sleepErr
		}
		return nil, true, nil
	}
	return release, false, nil
}

func maintGatePausePollInterval(reason string, fastPoll, idlePoll time.Duration) time.Duration {
	if reason == maintgate.PauseReasonConcurrencyLimit {
		return fastPoll
	}
	if idlePoll > maxMaintGatePausePoll {
		return maxMaintGatePausePoll
	}
	return idlePoll
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	select {
	case <-ctx.Done():
		timer.Stop()
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// packageManifestBackfillTx is a lock-session transaction. passCtx is held
// because Commit takes no context.
type packageManifestBackfillTx struct {
	postgres.SQLTx
	passCtx context.Context
}

// Commit commits unless the pass context is done, in which case it rolls back
// and returns the context error. The rollback happens here because not every
// backfill rolls back after a failed Commit, and an unfinished Tx would block
// the session's Close forever.
func (t packageManifestBackfillTx) Commit() error {
	if err := t.passCtx.Err(); err != nil {
		return errors.Join(err, t.Rollback())
	}
	return t.SQLTx.Commit()
}

// OpenDedicatedAdvisoryLockPool opens a single-connection, zero-idle Postgres
// pool for session advisory locks so pinning a lock connection never starves
// reads on the shared runtime pool when ESHU_POSTGRES_MAX_OPEN_CONNS=1.
func OpenDedicatedAdvisoryLockPool(ctx context.Context, getenv func(string) string) (*sql.DB, error) {
	pool, err := runtimecfg.OpenPostgresForWorkload(ctx, getenv, runtimecfg.PostgresWorkloadRuntime)
	if err != nil {
		return nil, err
	}
	pool.SetMaxOpenConns(1)
	pool.SetMaxIdleConns(0)
	return pool, nil
}

// OpenArgoCDScopeIndexLockPool opens the dedicated MaxOpenConns=1 lock pool
// for StartArgoCDManifestScopeIndexMaintenance when general maintenance is
// enabled (#11942), returning nil when disabled.
func OpenArgoCDScopeIndexLockPool(ctx context.Context, enabled bool, getenv func(string) string) (*sql.DB, error) {
	if !enabled {
		return nil, nil
	}
	return OpenDedicatedAdvisoryLockPool(ctx, getenv)
}

// CloseArgoCDScopeIndexLockPool closes the pool opened by
// OpenArgoCDScopeIndexLockPool; a nil pool is a no-op.
func CloseArgoCDScopeIndexLockPool(pool *sql.DB) {
	if pool != nil {
		_ = pool.Close()
	}
}

// OpenIaCReachabilityLockPool opens the dedicated MaxOpenConns=1 lock pool
// for StartIaCReachabilityRefresh when general maintenance is enabled
// (#13460), returning nil when disabled. The refresh pins its
// advisory-lock session for a whole corpus-wide pass while the
// materializer queries through the shared pool, so the lock must never
// come from that pool.
func OpenIaCReachabilityLockPool(ctx context.Context, enabled bool, getenv func(string) string) (*sql.DB, error) {
	if !enabled {
		return nil, nil
	}
	return OpenDedicatedAdvisoryLockPool(ctx, getenv)
}

// CloseIaCReachabilityLockPool closes the pool opened by
// OpenIaCReachabilityLockPool; a nil pool is a no-op.
func CloseIaCReachabilityLockPool(pool *sql.DB) {
	if pool != nil {
		_ = pool.Close()
	}
}

// StartArgoCDManifestScopeIndexMaintenance launches the bounded periodic
// argocd_manifest_scope_index backfill and parity audit loop (#11942) under a
// single-replica Postgres advisory lock acquired on lockPool (distinct from
// database so ESHU_POSTGRES_MAX_OPEN_CONNS=1 never self-deadlocks) and returns
// a wait function for shutdown before the pools close.
func StartArgoCDManifestScopeIndexMaintenance(
	ctx context.Context,
	database *sql.DB,
	lockPool *sql.DB,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
	gate backfill.MaintenanceGate,
) func() {
	if database == nil || lockPool == nil || lockPool == database {
		if database != nil && logger != nil {
			logger.Error("argocd manifest scope index maintenance skipped: requires a dedicated lock pool distinct from shared database")
		}
		return func() {}
	}
	maintainer := &backfill.ArgoCDManifestScopeIndexMaintainer{
		DB:          postgres.SQLDB{DB: database},
		Instruments: instruments,
		Logger:      logger,
		Gate:        gate,
	}
	maintainer.TryLeadership = func(passCtx context.Context, fn func(context.Context, postgresdb.ExecQueryer) error) (bool, error) {
		return withSessionAdvisoryLeadership(
			passCtx,
			lockPool,
			argoCDScopeIndexAdvisoryLockClass,
			argoCDScopeIndexAdvisoryLockID,
			"argocd manifest scope index maintenance",
			func(leaderCtx context.Context, conn *sql.Conn) error {
				return fn(leaderCtx, packageManifestBackfillConn{conn: conn})
			},
		)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := maintainer.Run(ctx); err != nil && ctx.Err() == nil && logger != nil {
			logger.Error("argocd manifest scope index maintenance stopped", "error", err)
		}
	}()
	return func() { <-done }
}
