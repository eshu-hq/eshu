// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rollup

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

const (
	// DefaultBatchSize is the number of sorted advisory_keys committed per
	// short write transaction during dirty-scope drains and full sweeps.
	DefaultBatchSize = 1000
	// MaxBatchSize caps per-transaction key batches to keep locks and WAL bounded.
	MaxBatchSize = 2000
	// DefaultDirtyMarkLimit caps dirty queue rows consumed in a single drain pass.
	DefaultDirtyMarkLimit = 5000
	// DefaultStatementTimeout bounds each batch write transaction.
	DefaultStatementTimeout = 30 * time.Second
	// DefaultFullSweepReadTimeout bounds the single-pass read query of a full
	// sweep.
	DefaultFullSweepReadTimeout = 5 * time.Minute
	// DefaultFullSweepInterval is the periodic backstop cadence for full
	// resweeps once initial backfill has completed.
	DefaultFullSweepInterval = 6 * time.Hour

	pgUndefinedTableSQLState = "42P01"
)

// State mirrors the singleton row in advisory_catalog_rollup_state.
type State struct {
	ContractVersion  int64
	BackfillComplete bool
	LastFullSweepAt  *time.Time
	SweepCursor      string
	SweepID          int64
	UpdatedAt        time.Time
}

// DrainResult reports what one dirty-scope drain pass did.
type DrainResult struct {
	MaxSeq             int64
	DirtyRowsDrained   int64
	DirtyScopesDrained int64
	RemainingDirtyRows int64
	KeysRecomputed     int64
	BatchesCommitted   int64
	Upserted           int64
	Deleted            int64
	SkippedLockBusy    bool
}

// SweepResult reports what one full sweep pass did.
type SweepResult struct {
	SweepID                 int64
	StartedFromCursor       string
	KeysScanned             int64
	BatchesCommitted        int64
	Upserted                int64
	Deleted                 int64
	CatchupDirtyRowsDrained int64
	Completed               bool
	StoodDown               bool
	SkippedLockBusy         bool
}

// MaterializedRow holds one recomputed advisory catalog row plus its derived
// lowercase package/purl tokens and contributing active scope_ids.
type MaterializedRow struct {
	AdvisoryKey   string
	CVSSScore     string
	SeverityLabel *string
	CVEID         *string
	GHSAID        *string
	PublishedAt   *string
	Sources       []string
	Ecosystems    []string
	PackageIDs    []string
	KEV           bool
	PackageTokens []string
	ScopeIDs      []string
}

type rollupUpsertPayload struct {
	AdvisoryKey   string   `json:"advisory_key"`
	CVSSScore     string   `json:"cvss_score"`
	SeverityLabel *string  `json:"severity_label"`
	CVEID         *string  `json:"cve_id"`
	GHSAID        *string  `json:"ghsa_id"`
	PublishedAt   *string  `json:"published_at"`
	Sources       []string `json:"sources"`
	Ecosystems    []string `json:"ecosystems"`
	PackageIDs    []string `json:"package_ids"`
	KEV           bool     `json:"kev"`
}

// sqlDBAdapter adapts a raw *sql.DB to db.ExecQueryer and db.Beginner.
type sqlDBAdapter struct {
	db *sql.DB
}

func (a sqlDBAdapter) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return a.db.QueryContext(ctx, query, args...)
}

func (a sqlDBAdapter) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return a.db.ExecContext(ctx, query, args...)
}

func (a sqlDBAdapter) Begin(ctx context.Context) (db.Transaction, error) {
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	return sqlTxAdapter{tx: tx}, nil
}

func (a sqlDBAdapter) Conn(ctx context.Context) (*sql.Conn, error) {
	return a.db.Conn(ctx)
}

type sqlTxAdapter struct {
	tx *sql.Tx
}

func (t sqlTxAdapter) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return t.tx.QueryContext(ctx, query, args...)
}

func (t sqlTxAdapter) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return t.tx.ExecContext(ctx, query, args...)
}

func (t sqlTxAdapter) Commit() error   { return t.tx.Commit() }
func (t sqlTxAdapter) Rollback() error { return t.tx.Rollback() }

// Store maintains advisory_catalog_rollup and its supporting tables in Postgres.
// DB must implement db.ExecQueryer, db.Beginner, and Conn(context.Context)
// (*sql.Conn, error) (satisfied by postgres.SQLDB, *postgres.InstrumentedDB
// over SQLDB, and NewStore over *sql.DB).
type Store struct {
	DB                         db.ExecQueryer
	Logger                     *slog.Logger
	BatchSize                  int
	StatementTimeout           time.Duration
	FullSweepReadTimeout       time.Duration
	FullSweepInterval          time.Duration
	SweepLockKeepAliveInterval time.Duration
}

// NewStore creates a Store over a pooled *sql.DB.
func NewStore(database *sql.DB) *Store {
	var eq db.ExecQueryer
	if database != nil {
		eq = sqlDBAdapter{db: database}
	}
	return NewStoreWithExecQueryer(eq)
}

// NewStoreWithExecQueryer creates a Store over a db.ExecQueryer (such as
// postgres.SQLDB in cmd/reducer).
func NewStoreWithExecQueryer(database db.ExecQueryer) *Store {
	return &Store{
		DB:                   database,
		BatchSize:            DefaultBatchSize,
		StatementTimeout:     DefaultStatementTimeout,
		FullSweepReadTimeout: DefaultFullSweepReadTimeout,
		FullSweepInterval:    DefaultFullSweepInterval,
	}
}

func (s *Store) batchSize() int {
	if s.BatchSize <= 0 {
		return DefaultBatchSize
	}
	if s.BatchSize > MaxBatchSize {
		return MaxBatchSize
	}
	return s.BatchSize
}

func (s *Store) statementTimeout() time.Duration {
	if s.StatementTimeout <= 0 {
		return DefaultStatementTimeout
	}
	return s.StatementTimeout
}

func (s *Store) fullSweepReadTimeout() time.Duration {
	if s.FullSweepReadTimeout <= 0 {
		return DefaultFullSweepReadTimeout
	}
	return s.FullSweepReadTimeout
}

func (s *Store) fullSweepInterval() time.Duration {
	if s.FullSweepInterval <= 0 {
		return DefaultFullSweepInterval
	}
	return s.FullSweepInterval
}

func (s *Store) sweepLockKeepAliveInterval() time.Duration {
	if s.SweepLockKeepAliveInterval <= 0 {
		return sweepLockKeepAliveInterval
	}
	return s.SweepLockKeepAliveInterval
}

func (s *Store) logger() *slog.Logger {
	if s.Logger != nil {
		return s.Logger
	}
	return slog.Default()
}

// IsReady checks whether advisory_catalog_rollup is ready for reads at
// ContractVersion over any query-only reader port. SQLSTATE 42P01
// (undefined_table) is treated as unready without error so callers fall back
// cleanly before migration 375 applies.
func IsReady(ctx context.Context, reader db.Queryer) (bool, error) {
	if reader == nil {
		return false, fmt.Errorf("advisory catalog rollup reader is required")
	}
	rows, err := reader.QueryContext(ctx, StateReadyCheckSQL, ContractVersion)
	if err != nil {
		if IsUndefinedTableError(err) {
			return false, nil
		}
		return false, fmt.Errorf("check advisory catalog rollup readiness: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			if IsUndefinedTableError(err) {
				return false, nil
			}
			return false, fmt.Errorf("check advisory catalog rollup readiness: %w", err)
		}
		return false, nil
	}
	var ready bool
	if err := rows.Scan(&ready); err != nil {
		return false, fmt.Errorf("scan advisory catalog rollup readiness: %w", err)
	}
	if err := rows.Err(); err != nil {
		return false, fmt.Errorf("check advisory catalog rollup readiness: %w", err)
	}
	return ready, nil
}

// IsUndefinedTableError reports whether err carries Postgres SQLSTATE 42P01.
func IsUndefinedTableError(err error) bool {
	if err == nil {
		return false
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code == pgUndefinedTableSQLState
	}
	return strings.Contains(err.Error(), "SQLSTATE "+pgUndefinedTableSQLState)
}

// EnsureState guarantees the singleton advisory_catalog_rollup_state row exists
// and returns its current values.
func (s *Store) EnsureState(ctx context.Context) (State, error) {
	if s.DB == nil {
		return State{}, fmt.Errorf("advisory catalog rollup database is required")
	}
	if _, err := s.DB.ExecContext(ctx, StateEnsureSQL, ContractVersion); err != nil {
		return State{}, fmt.Errorf("ensure advisory catalog rollup state: %w", err)
	}
	return s.ReadState(ctx)
}

// ReadState reads the singleton advisory_catalog_rollup_state row.
func (s *Store) ReadState(ctx context.Context) (State, error) {
	if s.DB == nil {
		return State{}, fmt.Errorf("advisory catalog rollup database is required")
	}
	rows, err := s.DB.QueryContext(ctx, StateReadSQL)
	if err != nil {
		return State{}, fmt.Errorf("read advisory catalog rollup state: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return State{}, fmt.Errorf("read advisory catalog rollup state: %w", err)
		}
		return State{}, sql.ErrNoRows
	}
	var (
		state     State
		lastSweep sql.NullTime
	)
	if err := rows.Scan(
		&state.ContractVersion,
		&state.BackfillComplete,
		&lastSweep,
		&state.SweepCursor,
		&state.SweepID,
		&state.UpdatedAt,
	); err != nil {
		return State{}, fmt.Errorf("scan advisory catalog rollup state: %w", err)
	}
	if err := rows.Err(); err != nil {
		return State{}, fmt.Errorf("read advisory catalog rollup state: %w", err)
	}
	if lastSweep.Valid {
		t := lastSweep.Time
		state.LastFullSweepAt = &t
	}
	return state, nil
}

// DirtyQueueDepth returns the current pending row count and max seq in
// advisory_catalog_dirty_scopes.
func (s *Store) DirtyQueueDepth(ctx context.Context) (maxSeq int64, count int64, err error) {
	if s.DB == nil {
		return 0, 0, fmt.Errorf("advisory catalog rollup database is required")
	}
	rows, err := s.DB.QueryContext(ctx, DirtyQueueSnapshotSQL)
	if err != nil {
		return 0, 0, fmt.Errorf("read advisory catalog dirty queue snapshot: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return 0, 0, fmt.Errorf("read advisory catalog dirty queue snapshot: %w", err)
		}
		return 0, 0, nil
	}
	if err := rows.Scan(&maxSeq, &count); err != nil {
		return 0, 0, fmt.Errorf("scan advisory catalog dirty queue snapshot: %w", err)
	}
	if err := rows.Err(); err != nil {
		return 0, 0, fmt.Errorf("read advisory catalog dirty queue snapshot: %w", err)
	}
	return maxSeq, count, nil
}

func (s *Store) beginWriteTx(ctx context.Context, requireNoSweep bool) (db.Transaction, bool, error) {
	beginner, ok := s.DB.(db.Beginner)
	if !ok {
		return nil, false, fmt.Errorf("advisory catalog rollup database does not support transactions")
	}
	tx, err := beginner.Begin(ctx)
	if err != nil {
		return nil, false, fmt.Errorf("begin rollup write tx: %w", err)
	}
	timeoutMS := s.statementTimeout().Milliseconds()
	if timeoutMS < 1 {
		timeoutMS = 1
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf("SET LOCAL statement_timeout = '%dms'", timeoutMS)); err != nil {
		_ = tx.Rollback()
		return nil, false, fmt.Errorf("set rollup statement_timeout: %w", err)
	}
	var (
		lockRows db.Rows
		lockErr  error
	)
	if requireNoSweep {
		lockRows, lockErr = tx.QueryContext(
			ctx,
			`SELECT pg_try_advisory_xact_lock_shared(hashtext($1)) AND pg_try_advisory_xact_lock(hashtext($2))`,
			RollupSweepFlightLockKey,
			RollupWriteAdvisoryLockKey,
		)
	} else {
		lockRows, lockErr = tx.QueryContext(
			ctx,
			`SELECT pg_try_advisory_xact_lock(hashtext($1))`,
			RollupWriteAdvisoryLockKey,
		)
	}
	if lockErr != nil {
		_ = tx.Rollback()
		return nil, false, fmt.Errorf("acquire rollup write advisory lock: %w", lockErr)
	}
	var locked bool
	if lockRows.Next() {
		if scanErr := lockRows.Scan(&locked); scanErr != nil {
			_ = lockRows.Close()
			_ = tx.Rollback()
			return nil, false, fmt.Errorf("scan rollup write advisory lock: %w", scanErr)
		}
	}
	if rowsErr := lockRows.Err(); rowsErr != nil {
		_ = lockRows.Close()
		_ = tx.Rollback()
		return nil, false, fmt.Errorf("read rollup write advisory lock: %w", rowsErr)
	}
	_ = lockRows.Close()
	if !locked {
		_ = tx.Rollback()
		return nil, false, nil
	}
	return tx, true, nil
}

// isSweepInFlight probes RollupSweepFlightLockKey via a non-blocking shared
// xact try-lock so external DrainDirtyScopes calls bail out before scanning
// dirty rows whenever a full sweep owns the exclusive session lock.
func (s *Store) isSweepInFlight(ctx context.Context) (bool, error) {
	rows, err := s.DB.QueryContext(
		ctx,
		`SELECT pg_try_advisory_xact_lock_shared(hashtext($1))`,
		RollupSweepFlightLockKey,
	)
	if err != nil {
		return false, fmt.Errorf("probe rollup sweep-flight lock: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var free bool
	if rows.Next() {
		if err := rows.Scan(&free); err != nil {
			return false, fmt.Errorf("scan rollup sweep-flight lock probe: %w", err)
		}
	}
	if err := rows.Err(); err != nil {
		return false, fmt.Errorf("read rollup sweep-flight lock probe: %w", err)
	}
	return !free, nil
}
