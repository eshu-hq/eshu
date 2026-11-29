// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rollup

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// DrainDirtyScopes drains a bounded slice of queued rows in
// advisory_catalog_dirty_scopes:
//
//  1. Read up to DefaultDirtyMarkLimit queued rows ordered by seq ASC, recording
//     the exact seqs observed so concurrent uncommitted BIGSERIAL rows are never
//     deleted prematurely.
//  2. Collect touched (advisory_key, advisory_norm) from dirty (scope_id,
//     generation_id)/(scope_id, prior_generation_id) facts plus
//     advisory_catalog_rollup_scope_keys.
//  3. Expand one hop across advisory_catalog_rollup and active GHSA facts for
//     any sibling advisory_keys sharing a touched advisory_norm.
//  4. Recompute touched keys in bounded sorted batches under statement_timeout.
//  5. Delete only the exact observed seqs after all batches commit.
func (s *Store) DrainDirtyScopes(ctx context.Context) (DrainResult, error) {
	if s.DB == nil {
		return DrainResult{}, fmt.Errorf("advisory catalog rollup database is required")
	}
	inFlight, err := s.isSweepInFlight(ctx)
	if err != nil {
		return DrainResult{}, err
	}
	if inFlight {
		return DrainResult{SkippedLockBusy: true}, nil
	}
	return s.drainDirtyScopesUpTo(ctx, 0, true, 0)
}

func (s *Store) drainDirtyScopesUpTo(ctx context.Context, maxSeqBound int64, requireNoSweep bool, sweepID int64) (DrainResult, error) {
	seqs, maxSeq, dirtyScopes, pairScopes, pairGens, err := s.loadDirtyScopeTargets(ctx, maxSeqBound, DefaultDirtyMarkLimit)
	if err != nil {
		return DrainResult{}, err
	}
	if len(seqs) == 0 {
		return DrainResult{}, nil
	}

	keySet := make(map[string]struct{})
	normSet := make(map[string]struct{})

	if len(pairScopes) > 0 {
		if err := s.seedKeysFromDirtyFacts(ctx, pairScopes, pairGens, keySet, normSet); err != nil {
			return DrainResult{}, err
		}
	}
	if len(dirtyScopes) > 0 {
		if err := s.seedKeysFromScopeIndex(ctx, dirtyScopes, keySet, normSet); err != nil {
			return DrainResult{}, err
		}
	}

	// Any touched key with a GHSA prefix can also act as an advisory_norm when
	// an older GHSA copy had no CVE id and a newer copy added one (or vice versa).
	for key := range keySet {
		if strings.HasPrefix(key, "GHSA-") {
			normSet[key] = struct{}{}
		}
	}

	if len(normSet) > 0 {
		if err := s.expandNormSiblings(ctx, sortedMapKeys(normSet), keySet); err != nil {
			return DrainResult{}, err
		}
	}

	sortedKeys := sortedMapKeys(keySet)
	result := DrainResult{
		MaxSeq:             maxSeq,
		DirtyRowsDrained:   int64(len(seqs)),
		DirtyScopesDrained: int64(len(dirtyScopes)),
		KeysRecomputed:     int64(len(sortedKeys)),
	}

	batchLimit := s.batchSize()
	for start := 0; start < len(sortedKeys); start += batchLimit {
		end := start + batchLimit
		if end > len(sortedKeys) {
			end = len(sortedKeys)
		}
		batch := sortedKeys[start:end]
		upserted, deleted, locked, err := s.recomputeKeyBatch(ctx, batch, requireNoSweep, sweepID)
		if err != nil {
			return result, err
		}
		if !locked {
			result.SkippedLockBusy = true
			return result, nil
		}
		result.BatchesCommitted++
		result.Upserted += upserted
		result.Deleted += deleted
	}

	tx, locked, err := s.beginWriteTx(ctx, requireNoSweep)
	if err != nil {
		return result, err
	}
	if !locked {
		result.SkippedLockBusy = true
		return result, nil
	}
	if requireNoSweep && sweepID == 0 {
		if bumpErr := bumpSweepEpochTx(ctx, tx); bumpErr != nil {
			_ = tx.Rollback()
			return result, bumpErr
		}
	}
	if sweepID > 0 {
		fenced, fenceErr := verifySweepEpochTx(ctx, tx, sweepID)
		if fenceErr != nil {
			_ = tx.Rollback()
			return result, fenceErr
		}
		if !fenced {
			_ = tx.Rollback()
			result.SkippedLockBusy = true
			return result, nil
		}
	}
	if _, err := tx.ExecContext(ctx, DirtyScopesDeleteSeqsSQL, int64ArrayLiteral(seqs)); err != nil {
		_ = tx.Rollback()
		return result, fmt.Errorf("delete drained advisory_catalog_dirty_scopes: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return result, fmt.Errorf("commit dirty-scope delete: %w", err)
	}

	if _, remaining, depthErr := s.DirtyQueueDepth(ctx); depthErr == nil {
		result.RemainingDirtyRows = remaining
	}
	return result, nil
}

// RecomputeKeys recomputes an explicit slice of advisory_keys in bounded sorted
// batches. Useful for direct targeted repairs and live parity tests.
func (s *Store) RecomputeKeys(ctx context.Context, keys []string) (DrainResult, error) {
	if s.DB == nil {
		return DrainResult{}, fmt.Errorf("advisory catalog rollup database is required")
	}
	keySet := make(map[string]struct{}, len(keys))
	for _, k := range keys {
		if trimmed := strings.ToUpper(strings.TrimSpace(k)); trimmed != "" {
			keySet[trimmed] = struct{}{}
		}
	}
	sortedKeys := sortedMapKeys(keySet)
	result := DrainResult{KeysRecomputed: int64(len(sortedKeys))}
	batchLimit := s.batchSize()
	for start := 0; start < len(sortedKeys); start += batchLimit {
		end := start + batchLimit
		if end > len(sortedKeys) {
			end = len(sortedKeys)
		}
		upserted, deleted, locked, err := s.recomputeKeyBatch(ctx, sortedKeys[start:end], true, 0)
		if err != nil {
			return result, err
		}
		if !locked {
			result.SkippedLockBusy = true
			return result, nil
		}
		result.BatchesCommitted++
		result.Upserted += upserted
		result.Deleted += deleted
	}
	return result, nil
}

func (s *Store) loadDirtyScopeTargets(ctx context.Context, maxSeqBound int64, limit int) (seqs []int64, maxSeq int64, scopes, pairScopes, pairGens []string, err error) {
	var rows interface {
		Next() bool
		Scan(...any) error
		Err() error
		Close() error
	}
	if maxSeqBound > 0 {
		rows, err = s.DB.QueryContext(ctx, DirtyScopesListUpToSQL, maxSeqBound, limit)
	} else {
		rows, err = s.DB.QueryContext(ctx, DirtyScopesListSQL, limit)
	}
	if err != nil {
		return nil, 0, nil, nil, nil, fmt.Errorf("list dirty advisory catalog scopes: %w", err)
	}
	defer func() { _ = rows.Close() }()

	scopeSet := make(map[string]struct{})
	type pair struct{ scope, gen string }
	pairSet := make(map[pair]struct{})
	for rows.Next() {
		var (
			seq                        int64
			scopeID, genID, priorGenID string
		)
		if err := rows.Scan(&seq, &scopeID, &genID, &priorGenID); err != nil {
			return nil, 0, nil, nil, nil, fmt.Errorf("scan dirty advisory catalog scope: %w", err)
		}
		seqs = append(seqs, seq)
		if seq > maxSeq {
			maxSeq = seq
		}
		if scopeID == "" {
			continue
		}
		scopeSet[scopeID] = struct{}{}
		if genID != "" {
			pairSet[pair{scopeID, genID}] = struct{}{}
		}
		if priorGenID != "" {
			pairSet[pair{scopeID, priorGenID}] = struct{}{}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, 0, nil, nil, nil, fmt.Errorf("iterate dirty advisory catalog scopes: %w", err)
	}
	scopes = sortedMapKeys(scopeSet)
	pairs := make([]pair, 0, len(pairSet))
	for p := range pairSet {
		pairs = append(pairs, p)
	}
	sort.Slice(pairs, func(i, j int) bool {
		if pairs[i].scope != pairs[j].scope {
			return pairs[i].scope < pairs[j].scope
		}
		return pairs[i].gen < pairs[j].gen
	})
	pairScopes = make([]string, len(pairs))
	pairGens = make([]string, len(pairs))
	for i, p := range pairs {
		pairScopes[i] = p.scope
		pairGens[i] = p.gen
	}
	return seqs, maxSeq, scopes, pairScopes, pairGens, nil
}

func int64ArrayLiteral(values []int64) string {
	if len(values) == 0 {
		return "{}"
	}
	var b strings.Builder
	b.Grow(2 + len(values)*8)
	b.WriteByte('{')
	for i, v := range values {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.FormatInt(v, 10))
	}
	b.WriteByte('}')
	return b.String()
}

func (s *Store) seedKeysFromDirtyFacts(
	ctx context.Context,
	pairScopes, pairGens []string,
	keySet, normSet map[string]struct{},
) error {
	rows, err := s.DB.QueryContext(
		ctx,
		DirtySeedFromFactsSQL,
		nonNilStringArray(pairScopes),
		nonNilStringArray(pairGens),
	)
	if err != nil {
		return fmt.Errorf("seed dirty keys from fact_records: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var key, norm string
		if err := rows.Scan(&key, &norm); err != nil {
			return fmt.Errorf("scan dirty seed key from fact_records: %w", err)
		}
		if key != "" {
			keySet[key] = struct{}{}
		}
		if norm != "" {
			normSet[norm] = struct{}{}
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate dirty seed keys from fact_records: %w", err)
	}
	return nil
}

func (s *Store) seedKeysFromScopeIndex(
	ctx context.Context,
	dirtyScopes []string,
	keySet, normSet map[string]struct{},
) error {
	rows, err := s.DB.QueryContext(ctx, DirtySeedFromScopeKeysSQL, nonNilStringArray(dirtyScopes))
	if err != nil {
		return fmt.Errorf("seed dirty keys from advisory_catalog_rollup_scope_keys: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var key, ghsaNorm, cveNorm string
		if err := rows.Scan(&key, &ghsaNorm, &cveNorm); err != nil {
			return fmt.Errorf("scan dirty seed key from scope index: %w", err)
		}
		if key != "" {
			keySet[key] = struct{}{}
		}
		if ghsaNorm != "" {
			normSet[ghsaNorm] = struct{}{}
		}
		if cveNorm != "" {
			normSet[cveNorm] = struct{}{}
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate dirty seed keys from scope index: %w", err)
	}
	return nil
}

func (s *Store) expandNormSiblings(ctx context.Context, norms []string, keySet map[string]struct{}) error {
	for _, query := range []struct {
		label string
		sql   string
	}{
		{label: "rollup", sql: ExpandNormsFromRollupSQL},
		{label: "active facts", sql: ExpandNormsFromActiveFactsSQL},
	} {
		rows, err := s.DB.QueryContext(ctx, query.sql, nonNilStringArray(norms))
		if err != nil {
			return fmt.Errorf("expand advisory_norm siblings from %s: %w", query.label, err)
		}
		for rows.Next() {
			var key string
			if err := rows.Scan(&key); err != nil {
				_ = rows.Close()
				return fmt.Errorf("scan expanded sibling key from %s: %w", query.label, err)
			}
			if key != "" {
				keySet[key] = struct{}{}
			}
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return fmt.Errorf("iterate expanded sibling keys from %s: %w", query.label, err)
		}
		_ = rows.Close()
	}
	return nil
}

func (s *Store) recomputeKeyBatch(ctx context.Context, sortedKeys []string, requireNoSweep bool, sweepID int64) (upserted, deleted int64, locked bool, err error) {
	tx, ok, err := s.beginWriteTx(ctx, requireNoSweep)
	if err != nil || !ok {
		return 0, 0, ok, err
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	if requireNoSweep && sweepID == 0 {
		if err = bumpSweepEpochTx(ctx, tx); err != nil {
			return 0, 0, true, err
		}
	}
	if sweepID > 0 {
		fenced, fenceErr := verifySweepEpochTx(ctx, tx, sweepID)
		if fenceErr != nil {
			err = fenceErr
			return 0, 0, true, err
		}
		if !fenced {
			_ = tx.Rollback()
			return 0, 0, false, nil
		}
	}

	rows, err := tx.QueryContext(ctx, RecomputeKeysQuery, nonNilStringArray(sortedKeys))
	if err != nil {
		return 0, 0, true, fmt.Errorf("recompute advisory catalog key batch: %w", err)
	}
	surviving := make([]MaterializedRow, 0, len(sortedKeys))
	survivingSet := make(map[string]struct{}, len(sortedKeys))
	for rows.Next() {
		row, scanErr := scanMaterializedRow(rows)
		if scanErr != nil {
			_ = rows.Close()
			err = fmt.Errorf("scan recomputed advisory catalog row: %w", scanErr)
			return 0, 0, true, err
		}
		surviving = append(surviving, row)
		survivingSet[row.AdvisoryKey] = struct{}{}
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		_ = rows.Close()
		err = fmt.Errorf("iterate recomputed advisory catalog rows: %w", rowsErr)
		return 0, 0, true, err
	}
	_ = rows.Close()

	upserted, err = upsertSurvivingBatchTx(ctx, tx, surviving)
	if err != nil {
		return 0, 0, true, err
	}

	missing := make([]string, 0, len(sortedKeys)-len(surviving))
	for _, key := range sortedKeys {
		if _, ok := survivingSet[key]; !ok {
			missing = append(missing, key)
		}
	}
	if len(missing) > 0 {
		res, execErr := tx.ExecContext(ctx, DeleteRollupKeysSQL, nonNilStringArray(missing))
		if execErr != nil {
			err = fmt.Errorf("delete non-surviving advisory_catalog_rollup keys: %w", execErr)
			return 0, 0, true, err
		}
		deleted, _ = res.RowsAffected()
	}

	if err = tx.Commit(); err != nil {
		return 0, 0, true, fmt.Errorf("commit advisory catalog key batch: %w", err)
	}
	return upserted, deleted, true, nil
}

func verifySweepEpochTx(ctx context.Context, tx db.Transaction, sweepID int64) (bool, error) {
	res, err := tx.ExecContext(ctx, StateVerifySweepEpochSQL, ContractVersion, sweepID)
	if err != nil {
		return false, fmt.Errorf("verify advisory catalog rollup sweep epoch: %w", err)
	}
	affected, _ := res.RowsAffected()
	return affected == 1, nil
}

func bumpSweepEpochTx(ctx context.Context, tx db.Transaction) error {
	if _, err := tx.ExecContext(ctx, StateBumpSweepEpochSQL); err != nil {
		return fmt.Errorf("bump advisory catalog rollup sweep epoch: %w", err)
	}
	return nil
}

func sortedMapKeys(m map[string]struct{}) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
