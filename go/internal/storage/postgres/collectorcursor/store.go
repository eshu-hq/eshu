// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collectorcursor

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/eshu-hq/eshu/go/internal/contract/collector"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// Store reads and CAS-updates per-scope collector cursors in PostgreSQL.
type Store struct {
	database db.ExecQueryer
}

// NewStore constructs a cursor Store over database.
func NewStore(database db.ExecQueryer) Store {
	return Store{database: database}
}

// EnsureSchema applies the collector_scope_cursors DDL.
func (s Store) EnsureSchema(ctx context.Context) error {
	if s.database == nil {
		return errors.New("collector scope cursor database is required")
	}
	if _, err := s.database.ExecContext(ctx, collectorScopeCursorSchemaSQL); err != nil {
		return fmt.Errorf("ensure collector scope cursor schema: %w", err)
	}
	return nil
}

// GetCursor loads the stored cursor for key. It returns (Cursor{}, false, nil)
// when no row exists, and returns any database or decode error without
// fabricating an empty cursor.
func (s Store) GetCursor(ctx context.Context, key Key) (Cursor, bool, error) {
	if s.database == nil {
		return Cursor{}, false, errors.New("collector scope cursor database is required")
	}
	normKey, err := normalizeKey(key)
	if err != nil {
		return Cursor{}, false, err
	}
	rows, err := s.database.QueryContext(
		ctx,
		GetCursorQuery,
		normKey.CollectorInstanceID,
		normKey.CollectorKind,
		normKey.ScopeID,
	)
	if err != nil {
		return Cursor{}, false, fmt.Errorf("get collector scope cursor: %w", err)
	}
	defer func() { _ = rows.Close() }()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return Cursor{}, false, fmt.Errorf("get collector scope cursor rows: %w", err)
		}
		return Cursor{}, false, nil
	}

	var (
		cursor          Cursor
		watermarkAt     sql.NullTime
		metadataRaw     []byte
		lastOutcome     string
		updatedAt       time.Time
		lastUnchangedAt sql.NullTime
	)
	if err := rows.Scan(
		&cursor.Key.CollectorInstanceID,
		&cursor.Key.CollectorKind,
		&cursor.Key.ScopeID,
		&cursor.CursorValue,
		&cursor.ETag,
		&cursor.Serial,
		&watermarkAt,
		&metadataRaw,
		&cursor.CASVersion,
		&cursor.LastGenerationID,
		&lastOutcome,
		&updatedAt,
		&lastUnchangedAt,
	); err != nil {
		return Cursor{}, false, fmt.Errorf("scan collector scope cursor: %w", err)
	}
	if err := rows.Err(); err != nil {
		return Cursor{}, false, fmt.Errorf("iterate collector scope cursor rows: %w", err)
	}

	if watermarkAt.Valid {
		ts := watermarkAt.Time.UTC()
		cursor.WatermarkAt = &ts
	}
	if lastUnchangedAt.Valid {
		ts := lastUnchangedAt.Time.UTC()
		cursor.LastUnchangedAt = &ts
	}
	cursor.UpdatedAt = updatedAt.UTC()
	cursor.LastOutcome = Outcome(lastOutcome)

	if len(metadataRaw) > 0 {
		var meta map[string]string
		if err := json.Unmarshal(metadataRaw, &meta); err != nil {
			return Cursor{}, false, fmt.Errorf("decode collector scope cursor metadata: %w", err)
		}
		if len(meta) > 0 {
			cursor.Metadata = meta
		}
	}
	return cursor, true, nil
}

// CompareAndAdvance executes a CAS-fenced insert or update on the store's
// database handle.
func (s Store) CompareAndAdvance(
	ctx context.Context,
	key Key,
	expectedVersion int64,
	update Update,
) (int64, error) {
	if s.database == nil {
		return 0, errors.New("collector scope cursor database is required")
	}
	return CompareAndAdvance(ctx, s.database, key, expectedVersion, update)
}

// TouchUnchanged records an unchanged check against expectedVersion on the
// store's database handle without incrementing cas_version.
func (s Store) TouchUnchanged(
	ctx context.Context,
	key Key,
	expectedVersion int64,
	generationID string,
	observedAt time.Time,
) (int64, error) {
	if s.database == nil {
		return 0, errors.New("collector scope cursor database is required")
	}
	return TouchUnchanged(ctx, s.database, key, expectedVersion, generationID, observedAt)
}

// CompareAndAdvance inserts cas_version = 1 when expectedVersion == 0
// (ON CONFLICT DO NOTHING) or updates cas_version = cas_version + 1 when
// expectedVersion > 0 (WHERE cas_version = expectedVersion). Uses only
// ExecContext + RowsAffected() so it runs directly on collector.CommitExecutor.
func CompareAndAdvance(
	ctx context.Context,
	exec db.Executor,
	key Key,
	expectedVersion int64,
	update Update,
) (int64, error) {
	if exec == nil {
		return 0, errors.New("collector scope cursor executor is required")
	}
	if expectedVersion < 0 {
		return 0, fmt.Errorf("collector scope cursor expected_version %d must be non-negative", expectedVersion)
	}
	normKey, err := normalizeKey(key)
	if err != nil {
		return 0, err
	}
	metadataJSON, err := validateAndEncodeUpdate(update)
	if err != nil {
		return 0, err
	}

	observedAt := update.ObservedAt
	if observedAt.IsZero() {
		observedAt = time.Now().UTC()
	} else {
		observedAt = observedAt.UTC()
	}

	var watermarkArg any
	if update.WatermarkAt != nil {
		watermarkArg = update.WatermarkAt.UTC()
	}

	var lastUnchangedArg any
	if update.Outcome == OutcomeUnchanged {
		lastUnchangedArg = observedAt
	}

	var res sql.Result
	if expectedVersion == 0 {
		res, err = exec.ExecContext(
			ctx,
			InsertInitialCursorQuery,
			normKey.CollectorInstanceID,
			normKey.CollectorKind,
			normKey.ScopeID,
			update.CursorValue,
			update.ETag,
			update.Serial,
			watermarkArg,
			metadataJSON,
			update.GenerationID,
			string(update.Outcome),
			observedAt,
			lastUnchangedArg,
		)
	} else {
		res, err = exec.ExecContext(
			ctx,
			CompareAndAdvanceCursorQuery,
			normKey.CollectorInstanceID,
			normKey.CollectorKind,
			normKey.ScopeID,
			update.CursorValue,
			update.ETag,
			update.Serial,
			watermarkArg,
			metadataJSON,
			update.GenerationID,
			string(update.Outcome),
			observedAt,
			lastUnchangedArg,
			expectedVersion,
		)
	}
	if err != nil {
		return 0, fmt.Errorf("compare and advance collector scope cursor: %w", err)
	}
	if res == nil {
		return 0, errors.New("compare and advance collector scope cursor returned nil sql.Result")
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("compare and advance collector scope cursor rows affected: %w", err)
	}
	if affected == 0 {
		return 0, &CASConflictError{
			Key:             normKey,
			ExpectedVersion: expectedVersion,
			Operation:       "compare_and_advance",
		}
	}
	return expectedVersion + 1, nil
}

// TouchUnchanged verifies cas_version = expectedVersion (>= 1) and updates only
// last_unchanged_at, last_generation_id, and last_outcome = 'unchanged',
// leaving cas_version and all token columns unchanged. Uses only ExecContext +
// RowsAffected() so it runs directly on collector.CommitExecutor.
func TouchUnchanged(
	ctx context.Context,
	exec db.Executor,
	key Key,
	expectedVersion int64,
	generationID string,
	observedAt time.Time,
) (int64, error) {
	if exec == nil {
		return 0, errors.New("collector scope cursor executor is required")
	}
	if expectedVersion < 1 {
		return 0, fmt.Errorf("collector scope cursor touch_unchanged requires expected_version >= 1, got %d", expectedVersion)
	}
	normKey, err := normalizeKey(key)
	if err != nil {
		return 0, err
	}
	if err := validateGenerationID(generationID); err != nil {
		return 0, err
	}
	if observedAt.IsZero() {
		observedAt = time.Now().UTC()
	} else {
		observedAt = observedAt.UTC()
	}

	res, err := exec.ExecContext(
		ctx,
		TouchUnchangedCursorQuery,
		normKey.CollectorInstanceID,
		normKey.CollectorKind,
		normKey.ScopeID,
		observedAt,
		generationID,
		expectedVersion,
	)
	if err != nil {
		return 0, fmt.Errorf("touch unchanged collector scope cursor: %w", err)
	}
	if res == nil {
		return 0, errors.New("touch unchanged collector scope cursor returned nil sql.Result")
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("touch unchanged collector scope cursor rows affected: %w", err)
	}
	if affected == 0 {
		return 0, &CASConflictError{
			Key:             normKey,
			ExpectedVersion: expectedVersion,
			Operation:       "touch_unchanged",
		}
	}
	return expectedVersion, nil
}

// WriterOption configures CompareAndAdvanceWriter and TouchUnchangedWriter.
type WriterOption func(*writerConfig)

type writerConfig struct {
	ignoreCASConflict bool
	onCASConflict     func()
	onSuccess         func(newVersion int64)
}

func applyWriterOptions(opts []WriterOption) writerConfig {
	var cfg writerConfig
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return cfg
}

// WithIgnoreCASConflict swallows ErrCASConflict inside a GenerationStateWriter
// so unchanged or freshness-skip paths hold a concurrently advanced cursor
// untouched without failing the transaction. Non-CAS database errors still
// fail the transaction.
func WithIgnoreCASConflict() WriterOption {
	return func(c *writerConfig) {
		c.ignoreCASConflict = true
	}
}

// WithOnCASConflict invokes fn whenever the writer encounters ErrCASConflict
// (whether returned or ignored), allowing callers to record telemetry.
func WithOnCASConflict(fn func()) WriterOption {
	return func(c *writerConfig) {
		c.onCASConflict = fn
	}
}

// WithOnSuccess invokes fn with the resulting cas_version after the cursor
// statement succeeds.
func WithOnSuccess(fn func(newVersion int64)) WriterOption {
	return func(c *writerConfig) {
		c.onSuccess = fn
	}
}

// CompareAndAdvanceWriter builds a collector.GenerationStateWriter that runs
// CompareAndAdvance inside the caller's open commit transaction.
func CompareAndAdvanceWriter(
	key Key,
	expectedVersion int64,
	update Update,
	opts ...WriterOption,
) collector.GenerationStateWriter {
	cfg := applyWriterOptions(opts)
	return func(ctx context.Context, exec collector.CommitExecutor) error {
		nextVersion, err := CompareAndAdvance(ctx, exec, key, expectedVersion, update)
		if err != nil {
			if errors.Is(err, ErrCASConflict) {
				if cfg.onCASConflict != nil {
					cfg.onCASConflict()
				}
				if cfg.ignoreCASConflict {
					return nil
				}
			}
			return err
		}
		if cfg.onSuccess != nil {
			cfg.onSuccess(nextVersion)
		}
		return nil
	}
}

// TouchUnchangedWriter builds a collector.GenerationStateWriter that runs
// TouchUnchanged inside the caller's open unchanged-state transaction.
func TouchUnchangedWriter(
	key Key,
	expectedVersion int64,
	generationID string,
	observedAt time.Time,
	opts ...WriterOption,
) collector.GenerationStateWriter {
	cfg := applyWriterOptions(opts)
	return func(ctx context.Context, exec collector.CommitExecutor) error {
		version, err := TouchUnchanged(ctx, exec, key, expectedVersion, generationID, observedAt)
		if err != nil {
			if errors.Is(err, ErrCASConflict) {
				if cfg.onCASConflict != nil {
					cfg.onCASConflict()
				}
				if cfg.ignoreCASConflict {
					return nil
				}
			}
			return err
		}
		if cfg.onSuccess != nil {
			cfg.onSuccess(version)
		}
		return nil
	}
}
