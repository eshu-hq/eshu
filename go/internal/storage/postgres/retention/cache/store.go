// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cache

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/statements"
)

// cacheFillTimeout bounds pool checkout and outer wait for the standalone
// best-effort cache-fill transaction. It stays well above the server-side
// lock_timeout (100ms) and statement_timeout (200ms) set inside fillTx so
// Postgres aborts slow or contended fills synchronously and defer Rollback()
// releases FOR KEY SHARE on scope_generations before CountRows returns to
// relockRetentionSelection (preventing async context-cancel lock leaks into
// FOR UPDATE SKIP LOCKED).
const cacheFillTimeout = 2 * time.Second

// Invalidate atomically increments generationID's cache epoch and removes all
// cached table counts for that generation inside tx. Mutating pre-delete
// batches (chunk predrain and search-index drain) call this before Commit
// whenever they delete rows.
func Invalidate(ctx context.Context, exec db.Executor, generationID string) error {
	if generationID == "" {
		return nil
	}
	if _, err := exec.ExecContext(ctx, statements.InvalidateRowCountCacheQuery, generationID); err != nil {
		return fmt.Errorf("invalidate retention row count cache for %s: %w", generationID, err)
	}
	return nil
}

type cachedGeneration struct {
	epoch           int64
	complete        bool
	liveFileFacts   int64
	liveEntityFacts int64
	tables          map[string]int64
}

// CountRows returns exact per-table totals and per-generation table counts for
// generationIDs (excluding the changed-since ledger, which the caller adds).
//
// Terminal generations with complete cache entries matching
// queries.SchemaVersion in generation_retention_row_count_cache serve their
// cacheable closed-mutator tables via primary-key lookup in < 1 ms, while
// volatile externally-mutated tables always run live via queries.VolatileQuery
// on tx. Cache misses fall back to queries.FullQuery (on 100% miss) or
// queries.OwnedQuery (on partial miss) on tx and populate the cache
// out-of-band on cacheFillDB in a short, self-committing transaction bounded
// by lock_timeout = 100ms, so tx never holds cache write locks across the
// outer retention transaction. If cacheFillDB is nil or hits lock contention
// (55P03 / 40P01), cache fill is skipped cleanly and the freshly computed
// exact counts are still returned.
//
// The five batch-dependent content tables run only when at least one candidate
// in generationIDs has live file or content_entity facts.
func CountRows(
	ctx context.Context,
	tx db.Queryer,
	cacheFillDB db.Beginner,
	queries Queries,
	generationIDs []string,
	now time.Time,
) (map[string]int64, map[string]map[string]int64, int64, error) {
	if len(generationIDs) == 0 {
		return map[string]int64{}, map[string]map[string]int64{}, 0, nil
	}

	cached, err := readCache(ctx, tx, generationIDs, queries.SchemaVersion)
	if err != nil {
		return nil, nil, 0, err
	}

	var hits, misses []string
	for _, genID := range generationIDs {
		if entry := cached[genID]; entry != nil && entry.complete {
			hits = append(hits, genID)
		} else {
			misses = append(misses, genID)
		}
	}

	perGen := make(map[string]map[string]int64, len(generationIDs))

	if len(hits) == 0 {
		// 100% cache miss: execute the shipped full oracle once on tx, then
		// populate cacheable owned counts out-of-band with epoch fencing.
		if err := scanRowCountsInto(ctx, tx, queries.FullQuery, generationIDs, perGen); err != nil {
			return nil, nil, 0, err
		}
		if _, _, err := populateMissesWithFlags(ctx, tx, cacheFillDB, queries, misses, cached, perGen, now); err != nil {
			return nil, nil, 0, err
		}
		return finalizeTotals(perGen)
	}

	// Hydrate cache hits for cacheable closed-mutator tables only, filtering
	// out any stale table names from older schema versions.
	hasLiveFileFacts := false
	hasLiveEntityFacts := false
	tableCapacity := len(queries.OwnedTables) + len(queries.VolatileTables) + 5
	for _, genID := range hits {
		entry := cached[genID]
		tables := make(map[string]int64, tableCapacity)
		for _, tbl := range queries.OwnedTables {
			tables[tbl] = 0
		}
		for tbl, count := range entry.tables {
			if queries.IsOwnedTable(tbl) {
				tables[tbl] = count
			}
		}
		for _, tbl := range queries.VolatileTables {
			tables[tbl] = 0
		}
		for _, tbl := range ContentTables() {
			tables[tbl] = 0
		}
		perGen[genID] = tables
		if entry.liveFileFacts > 0 {
			hasLiveFileFacts = true
		}
		if entry.liveEntityFacts > 0 {
			hasLiveEntityFacts = true
		}
	}

	// Partial miss: compute cacheable owned counts for missed generations only,
	// populate the cache out-of-band, and merge their live content fact flags.
	if len(misses) > 0 {
		if err := scanRowCountsInto(ctx, tx, queries.OwnedQuery, misses, perGen); err != nil {
			return nil, nil, 0, err
		}
		for _, genID := range misses {
			tables := perGen[genID]
			if tables == nil {
				tables = make(map[string]int64, tableCapacity)
				perGen[genID] = tables
			}
			for _, tbl := range queries.VolatileTables {
				tables[tbl] = 0
			}
			for _, tbl := range ContentTables() {
				tables[tbl] = 0
			}
		}
		missFiles, missEntities, err := populateMissesWithFlags(ctx, tx, cacheFillDB, queries, misses, cached, perGen, now)
		if err != nil {
			return nil, nil, 0, err
		}
		if missFiles {
			hasLiveFileFacts = true
		}
		if missEntities {
			hasLiveEntityFacts = true
		}
	}

	// Always query volatile externally-mutated tables live in tx's snapshot.
	if err := scanRowCountsInto(ctx, tx, queries.VolatileQuery, generationIDs, perGen); err != nil {
		return nil, nil, 0, err
	}

	// Batch-dependent content attribution: skip completely when zero live file
	// or entity facts exist across the entire batch (the post-predrain steady
	// state); otherwise run the exact derived query over the full ordered batch.
	if hasLiveFileFacts {
		if err := scanRowCountsInto(ctx, tx, queries.DoomedFilesQuery, generationIDs, perGen); err != nil {
			return nil, nil, 0, err
		}
	}
	if hasLiveEntityFacts {
		if err := scanRowCountsInto(ctx, tx, queries.DoomedEntitiesQuery, generationIDs, perGen); err != nil {
			return nil, nil, 0, err
		}
	}

	return finalizeTotals(perGen)
}

func readCache(
	ctx context.Context,
	tx db.Queryer,
	generationIDs []string,
	schemaVersion int64,
) (map[string]*cachedGeneration, error) {
	rows, err := tx.QueryContext(ctx, statements.ReadRowCountCacheQuery, generationIDs)
	if err != nil {
		return nil, fmt.Errorf("generation retention: read row count cache: %w", err)
	}
	defer func() { _ = rows.Close() }()

	cached := make(map[string]*cachedGeneration, len(generationIDs))
	for rows.Next() {
		var genID, tableName string
		var rowCount int64
		if err := rows.Scan(&genID, &tableName, &rowCount); err != nil {
			return nil, fmt.Errorf("generation retention: scan row count cache: %w", err)
		}
		entry := cached[genID]
		if entry == nil {
			entry = &cachedGeneration{tables: make(map[string]int64)}
			cached[genID] = entry
		}
		switch tableName {
		case statements.RowCountCacheEpochKey:
			entry.epoch = rowCount
		case statements.RowCountCacheCompleteKey:
			entry.complete = rowCount == schemaVersion
		case statements.RowCountCacheLiveFileFactsKey:
			entry.liveFileFacts = rowCount
		case statements.RowCountCacheLiveEntityFactsKey:
			entry.liveEntityFacts = rowCount
		default:
			entry.tables[tableName] = rowCount
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("generation retention: read row count cache: %w", err)
	}
	return cached, nil
}

func scanRowCountsInto(
	ctx context.Context,
	tx db.Queryer,
	query string,
	generationIDs []string,
	perGen map[string]map[string]int64,
) error {
	rows, err := tx.QueryContext(ctx, query, generationIDs)
	if err != nil {
		return fmt.Errorf("generation retention: count rows: %w", err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var genID, tableName string
		var rowCount int64
		if err := rows.Scan(&genID, &tableName, &rowCount); err != nil {
			return fmt.Errorf("generation retention: scan row count: %w", err)
		}
		tables := perGen[genID]
		if tables == nil {
			tables = make(map[string]int64)
			perGen[genID] = tables
		}
		tables[tableName] = rowCount
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("generation retention: count rows: %w", err)
	}
	return nil
}

func populateMissesWithFlags(
	ctx context.Context,
	tx db.Queryer,
	cacheFillDB db.Beginner,
	queries Queries,
	misses []string,
	cached map[string]*cachedGeneration,
	perGen map[string]map[string]int64,
	now time.Time,
) (bool, bool, error) {
	if len(misses) == 0 {
		return false, false, nil
	}

	// Probe live file/entity fact counts in tx's snapshot only for missed
	// generations that still hold fact_records rows (0 fact_records implies 0
	// live content facts).
	var withFacts []string
	for _, genID := range misses {
		if perGen[genID]["fact_records"] > 0 {
			withFacts = append(withFacts, genID)
		}
	}
	fileFlags := make(map[string]int64, len(withFacts))
	entityFlags := make(map[string]int64, len(withFacts))
	hasFiles, hasEntities := false, false
	if len(withFacts) > 0 {
		rows, err := tx.QueryContext(ctx, statements.LiveContentFactFlagsQuery, withFacts)
		if err != nil {
			return false, false, fmt.Errorf("generation retention: read live content fact flags: %w", err)
		}
		for rows.Next() {
			var genID string
			var nFiles, nEntities int64
			if err := rows.Scan(&genID, &nFiles, &nEntities); err != nil {
				_ = rows.Close()
				return false, false, fmt.Errorf("generation retention: scan live content fact flags: %w", err)
			}
			fileFlags[genID] = nFiles
			entityFlags[genID] = nEntities
			if nFiles > 0 {
				hasFiles = true
			}
			if nEntities > 0 {
				hasEntities = true
			}
		}
		err = rows.Err()
		_ = rows.Close()
		if err != nil {
			return false, false, fmt.Errorf("generation retention: read live content fact flags: %w", err)
		}
	}

	if cacheFillDB == nil {
		return hasFiles, hasEntities, nil
	}

	sortedMisses := slices.Clone(misses)
	slices.SortFunc(sortedMisses, strings.Compare)
	sortedMisses = slices.Compact(sortedMisses)

	expectedEpochs := make([]int64, len(sortedMisses))
	var rowGenIDs, rowTableNames []string
	var rowCounts []int64
	for i, genID := range sortedMisses {
		if entry := cached[genID]; entry != nil {
			expectedEpochs[i] = entry.epoch
		}
		rowGenIDs = append(rowGenIDs, genID)
		rowTableNames = append(rowTableNames, statements.RowCountCacheCompleteKey)
		rowCounts = append(rowCounts, queries.SchemaVersion)
		if n := fileFlags[genID]; n > 0 {
			rowGenIDs = append(rowGenIDs, genID)
			rowTableNames = append(rowTableNames, statements.RowCountCacheLiveFileFactsKey)
			rowCounts = append(rowCounts, n)
		}
		if n := entityFlags[genID]; n > 0 {
			rowGenIDs = append(rowGenIDs, genID)
			rowTableNames = append(rowTableNames, statements.RowCountCacheLiveEntityFactsKey)
			rowCounts = append(rowCounts, n)
		}
		for tbl, count := range perGen[genID] {
			if count <= 0 || !queries.IsOwnedTable(tbl) {
				continue
			}
			rowGenIDs = append(rowGenIDs, genID)
			rowTableNames = append(rowTableNames, tbl)
			rowCounts = append(rowCounts, count)
		}
	}

	if err := fillCacheOutOfBand(ctx, cacheFillDB, sortedMisses, expectedEpochs, rowGenIDs, rowTableNames, rowCounts, now); err != nil {
		return hasFiles, hasEntities, err
	}
	return hasFiles, hasEntities, nil
}

// fillCacheOutOfBand writes freshly counted cacheable rows in a short,
// self-committing transaction outside the caller's outer retention transaction
// so cache locks are never held across prune phases. Lock contention (55P03,
// 40P01) or a local fill timeout while the caller's ctx is still live skips
// cache fill cleanly without failing CountRows.
func fillCacheOutOfBand(
	ctx context.Context,
	cacheFillDB db.Beginner,
	sortedMisses []string,
	expectedEpochs []int64,
	rowGenIDs []string,
	rowTableNames []string,
	rowCounts []int64,
	now time.Time,
) error {
	fillCtx, cancel := context.WithTimeout(ctx, cacheFillTimeout)
	defer cancel()

	fillTx, err := cacheFillDB.Begin(fillCtx)
	if err != nil {
		if isBestEffortFillSkip(ctx, err) {
			return nil
		}
		return fmt.Errorf("generation retention: begin row count cache fill: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = fillTx.Rollback()
		}
	}()

	if _, err := fillTx.ExecContext(fillCtx, statements.RowCountCacheSetLockTimeoutQuery); err != nil {
		if isBestEffortFillSkip(ctx, err) {
			return nil
		}
		return fmt.Errorf("generation retention: set row count cache lock_timeout: %w", err)
	}
	if _, err := fillTx.ExecContext(fillCtx, statements.EnsureRowCountCacheEpochsQuery, sortedMisses, now); err != nil {
		if isBestEffortFillSkip(ctx, err) {
			return nil
		}
		return fmt.Errorf("generation retention: ensure row count cache epochs: %w", err)
	}
	if _, err := fillTx.ExecContext(fillCtx, statements.UpsertRowCountCacheQuery,
		sortedMisses, expectedEpochs, rowGenIDs, rowTableNames, rowCounts, now); err != nil {
		if isBestEffortFillSkip(ctx, err) {
			return nil
		}
		return fmt.Errorf("generation retention: upsert row count cache: %w", err)
	}
	if err := fillTx.Commit(); err != nil {
		if isBestEffortFillSkip(ctx, err) {
			return nil
		}
		return fmt.Errorf("generation retention: commit row count cache fill: %w", err)
	}
	committed = true
	return nil
}

func isBestEffortFillSkip(outerCtx context.Context, err error) bool {
	if outerCtx.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		if pgErr.Code == "55P03" || pgErr.Code == "40P01" {
			return true
		}
		if pgErr.Code == "57014" && outerCtx.Err() == nil {
			return true
		}
	}
	return false
}

func finalizeTotals(perGen map[string]map[string]int64) (map[string]int64, map[string]map[string]int64, int64, error) {
	totals := make(map[string]int64)
	var grandTotal int64
	for _, tables := range perGen {
		for tbl, count := range tables {
			totals[tbl] += count
			grandTotal += count
		}
	}
	return totals, perGen, grandTotal, nil
}
