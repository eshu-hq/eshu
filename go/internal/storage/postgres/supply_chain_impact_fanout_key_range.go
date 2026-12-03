// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"time"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// holderMemberTokenArm is the member arm of the holder read as a
// foreign-member token arm (#10643 PR 2), now over the supports table: the
// supports whose token function output overlaps the statement's lookup tokens,
// through supply_chain_impact_finding_supports_tokens_idx. It has no fact_id
// bound: the token's bucket, not the key range, splits the foreign rows over
// the statements (HolderMemberTokens), and the union over all statements on one
// snapshot is what makes the read exact. Own-key rows never carry a token; the
// cve_id and advisory_id loose-index-scan arms return them once in the open
// statement. param is the tokens parameter.
func holderMemberTokenArm(param string) string {
	return `
    SELECT support.scope_id, support.generation_id
    FROM supply_chain_impact_finding_supports AS support
    WHERE ` + SupplyChainImpactForeignMemberTokensFunction + `(support.fact_id, support.payload) && ` + param + `::text[]`
}

// holderMemberTokenAlphabet is the bucket alphabet of the token function:
// strpos over it of a fact id's last character is the bucket, 1 to 16 for
// these characters and 0 for any other. It must stay equal to the literal in
// supplyChainImpactForeignMemberTokensFunctionSQL.
const holderMemberTokenAlphabet = "0123456789abcdef"

// HolderMemberTokenMaxBytes is the longest string, in bytes, the token
// function turns into a token (#10643 PR 2, arbiter ruling 10643m). A GIN
// array_ops entry cannot exceed 2,712 bytes, so a longer member would fail
// the finding insert; the function leaves it untokenized instead, and a read
// whose lookup ids include a longer one uses the shipped statement. It must
// stay equal to the literal in supplyChainImpactForeignMemberTokensFunctionSQL.
const HolderMemberTokenMaxBytes = 1024

// nonBlankLookupIDs drops blank lookup ids. The supports table stores the empty
// string for a finding without a CVE or advisory id, and its holder indexes are
// partial on the non-empty id, so a blank id must never reach a statement: it
// would match findings that name no id and could not use the partial index
// (#11197). The fact read compared payload text, which a missing key never
// equalled, so dropping blanks keeps the answer the same.
func nonBlankLookupIDs(lookupIDs []string) []string {
	kept := lookupIDs[:0:0]
	for _, id := range lookupIDs {
		if id != "" {
			kept = append(kept, id)
		}
	}
	return kept
}

// HolderLookupExceedsTokenBytes reports whether any of lookupIDs is longer
// than HolderMemberTokenMaxBytes bytes, so no token can match it.
func HolderLookupExceedsTokenBytes(lookupIDs []string) bool {
	for _, id := range lookupIDs {
		if len(id) > HolderMemberTokenMaxBytes {
			return true
		}
	}
	return false
}

// HolderMemberTokens returns the foreign-member lookup tokens statement
// (0-based) of a ranged read of statements statements carries for
// lookupIDs: bucket || ":" || id for each id and each bucket the statement
// owns. Bucket b in 1..16 belongs to statement (b-1) mod statements, and
// bucket 0 to statement 0, so over the statements every (bucket, id) pair is
// carried exactly once. With the shipped 16 ranges, statement 0 carries
// buckets 0 and 1 and statement k carries bucket k+1. It returns nil when
// lookupIDs is empty or statements is not positive.
func HolderMemberTokens(lookupIDs []string, statement, statements int) []string {
	if len(lookupIDs) == 0 || statements <= 0 {
		return nil
	}
	var tokens []string
	for bucket := 0; bucket <= len(holderMemberTokenAlphabet); bucket++ {
		owner := 0
		if bucket > 0 {
			owner = (bucket - 1) % statements
		}
		if owner != statement {
			continue
		}
		prefix := strconv.Itoa(bucket) + ":"
		for _, id := range lookupIDs {
			tokens = append(tokens, prefix+id)
		}
	}
	return tokens
}

// holderActiveScopesTail joins a candidate (scope_id, generation_id) set to
// the scope's active generation and drops the asking scope, exactly like the
// shipped holder read. $2 is the asking scope.
const holderActiveScopesTail = `
SELECT DISTINCT candidates.scope_id
FROM candidates
JOIN ingestion_scopes AS scope
  ON scope.scope_id = candidates.scope_id
 AND scope.active_generation_id = candidates.generation_id
WHERE candidates.scope_id <> $2
ORDER BY candidates.scope_id
`

// FindSupplyChainImpactHolderKeyRangeQuery runs one foreign-member token bucket
// ($1 lookup tokens, $2 asking scope) for a bounded range of a hot-id holder
// read (#10643). Because the cve_id and advisory_id arms use WITH RECURSIVE
// loose index scans over (cve_id/advisory_id, scope_id, generation_id), they
// run once in FindSupplyChainImpactHolderOpenKeyRangeQuery instead of 16 times,
// while only the foreign-member token arm is bucketed across statements inside
// one REPEATABLE READ snapshot. Exported for plan-shape and differential proofs.
var FindSupplyChainImpactHolderKeyRangeQuery = `
WITH candidates AS MATERIALIZED (` + holderMemberTokenArm("$1") + `
)` + holderActiveScopesTail

// FindSupplyChainImpactHolderOpenKeyRangeQuery runs the direct cve_id and
// advisory_id WITH RECURSIVE loose index scan arms ONCE ($1 lookup ids) plus
// the requested foreign-member token buckets ($3 lookup tokens) against active
// scopes ($2 asking scope) on one REPEATABLE READ snapshot (#10643, #11974).
// FindHolderScopes and coalesced hot reads pass all 17 buckets in $3; the
// 16-range timeout fallback passes the final bucket alongside bounded ranges.
var FindSupplyChainImpactHolderOpenKeyRangeQuery = holderDirectLooseIndexScanCTEs + `
candidates AS MATERIALIZED (
    SELECT scope_id, generation_id FROM cve_pairs
    UNION
    SELECT scope_id, generation_id FROM advisory_pairs
    UNION` + holderMemberTokenArm("$3") + `
)` + holderActiveScopesTail

// HolderKeyRangePlanCacheMode is the plan_cache_mode every key-range read
// runs under. A custom plan inspects the exact lookup/token parameter arrays
// so PostgreSQL 18.6 chooses Index Only Scan on the loose-scan indexes
// (migrations 380–381) and the foreign-member token index on every range
// statement (TestSupplyChainImpactSupportsHolderPlanShapeLive).
const HolderKeyRangePlanCacheMode = "force_custom_plan"

// setHolderKeyRangePlanModeQuery scopes the plan mode to the read
// transaction, like the statement timeout.
const setHolderKeyRangePlanModeQuery = `SELECT set_config('plan_cache_mode', $1, true)`

// setHolderPlanCacheMode scopes plan_cache_mode to the current read
// transaction when mode is non-empty, so a pooled connection never carries it
// away.
func setHolderPlanCacheMode(ctx context.Context, queryer db.Queryer, mode string) error {
	if mode == "" {
		return nil
	}
	rows, err := queryer.QueryContext(ctx, setHolderKeyRangePlanModeQuery, mode)
	if err != nil {
		return fmt.Errorf("set supply chain impact holder key-range plan mode: %w", err)
	}
	_ = rows.Close()
	return nil
}

// setHolderKeyRangeSnapshotQuery makes the key-range read one read-only
// REPEATABLE READ snapshot. It must be the transaction's first statement.
const setHolderKeyRangeSnapshotQuery = `SET TRANSACTION ISOLATION LEVEL REPEATABLE READ, READ ONLY`

// FindHolderScopesByKeyRange implements supplychaincore.HolderKeyRangeReader
// (#10643): executes the foreign-member token arm across len(ranges) bucketed
// statements (FindSupplyChainImpactHolderKeyRangeQuery for bounded buckets) and
// runs the direct cve_id and advisory_id WITH RECURSIVE loose index scans once
// in the final open statement (FindSupplyChainImpactHolderOpenKeyRangeQuery),
// all inside one read-only REPEATABLE READ transaction under
// HolderKeyRangePlanCacheMode. Statement i carries the lookup tokens
// HolderMemberTokens(lookupIDs, i, len(ranges)), so the token arms together
// read every foreign-member row once. It runs on the primary (the reducer's own
// database), so the snapshot holds xmin for the whole read. One snapshot makes
// the union equal the shipped single statement on that snapshot, a generation
// flip mid-read included. Each statement runs under the same statement timeout
// as the holder read and fails with supplychaincore.ErrFanOutReadTimeout; the
// snapshot is held for at most len(ranges) statement timeouts. An empty ranges
// is an error: no statement would read the member arm. The returned read lists
// every statement that ran, including a failed last one.
//
// A lookup set holding an id over HolderMemberTokenMaxBytes bytes cannot be
// read through tokens: the token function never stores one for it (arbiter
// ruling 10643m). The whole read then runs the shipped holder statement
// (FindSupplyChainImpactHoldersQuery, kind telemetry.FanOutReadKindHolders,
// range 1) in the same transaction, builds no token, and sets read.Fallback.
func (s SupplyChainImpactFanOutStore) FindHolderScopesByKeyRange(
	ctx context.Context,
	ownScopeID string,
	lookupIDs []string,
	ranges []supplychaincore.HolderKeyRange,
) (supplychaincore.HolderKeyRangeRead, error) {
	var read supplychaincore.HolderKeyRangeRead
	lookupIDs = nonBlankLookupIDs(lookupIDs)
	if len(lookupIDs) == 0 {
		return read, nil
	}
	if len(ranges) == 0 {
		return read, errors.New("supply chain impact holder key-range read needs at least one key range")
	}
	timeout := s.ReadTimeout
	if timeout <= 0 {
		timeout = supplyChainImpactFanOutReadTimeout
	}
	if s.LSNReader != nil {
		return s.findHolderScopesByKeyRangeLSNFenced(ctx, ownScopeID, lookupIDs, ranges, timeout)
	}
	if s.Beginner == nil {
		return read, errors.New("supply chain impact fan-out beginner is required")
	}
	tx, err := s.Beginner.Begin(ctx)
	if err != nil {
		return read, fmt.Errorf("begin supply chain impact holder key-range read: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, setHolderKeyRangeSnapshotQuery); err != nil {
		return read, fmt.Errorf("set supply chain impact holder key-range snapshot: %w", err)
	}
	rows, err := tx.QueryContext(ctx, setSupplyChainImpactFanOutReadTimeoutQuery, fmt.Sprintf("%dms", timeout.Milliseconds()))
	if err != nil {
		return read, fmt.Errorf("set supply chain impact holder key-range timeout: %w", err)
	}
	_ = rows.Close()
	if err := requireSupplyChainImpactSupportsReady(ctx, tx, s.Instruments, telemetry.SupplyChainImpactSupportsReaderFanoutHoldersKeyRange); err != nil {
		return read, err
	}
	seen := make(map[string]struct{})
	run := func(rangeIndex int, kind, query string, args ...any) error {
		start := time.Now()
		found, err := queryScopeIDs(ctx, tx, query, args...)
		read.Statements = append(read.Statements, supplychaincore.HolderReadStatement{Kind: kind, Range: rangeIndex, Duration: time.Since(start), Err: err})
		if err != nil {
			return err
		}
		for _, id := range found {
			seen[id] = struct{}{}
		}
		return nil
	}
	if HolderLookupExceedsTokenBytes(lookupIDs) {
		read.Fallback = true
		if err := run(1, telemetry.FanOutReadKindHolders, FindSupplyChainImpactHoldersQuery, lookupIDs, ownScopeID); err != nil {
			return read, fmt.Errorf("%s fallback statement for a lookup id over %d bytes: %w", telemetry.FanOutReadKindHolders, HolderMemberTokenMaxBytes, err)
		}
		read.Scopes = sortedScopes(seen)
		s.Instruments.RecordSupplyChainImpactSupportsRead(ctx, telemetry.SupplyChainImpactSupportsReaderFanoutHoldersKeyRange, telemetry.SupplyChainImpactSupportsReadServed)
		return read, nil
	}
	if err := setHolderPlanCacheMode(ctx, tx, HolderKeyRangePlanCacheMode); err != nil {
		return read, classifyFanOutReadError(err)
	}
	for i, keyRange := range ranges {
		var err error
		tokens := HolderMemberTokens(lookupIDs, i, len(ranges))
		if keyRange.Upper == "" {
			err = run(i+1, telemetry.FanOutReadKindHoldersKeyRange, FindSupplyChainImpactHolderOpenKeyRangeQuery, lookupIDs, ownScopeID, tokens)
		} else {
			err = run(i+1, telemetry.FanOutReadKindHoldersKeyRange, FindSupplyChainImpactHolderKeyRangeQuery, tokens, ownScopeID)
		}
		if err != nil {
			// The kind and range index reach the dead letter's failure message,
			// so it names which statement timed out.
			return read, fmt.Errorf("%s statement %d of %d: %w", telemetry.FanOutReadKindHoldersKeyRange, i+1, len(ranges), err)
		}
	}
	read.Scopes = sortedScopes(seen)
	s.Instruments.RecordSupplyChainImpactSupportsRead(ctx, telemetry.SupplyChainImpactSupportsReaderFanoutHoldersKeyRange, telemetry.SupplyChainImpactSupportsReadServed)
	return read, nil
}

func (s SupplyChainImpactFanOutStore) findHolderScopesByKeyRangeLSNFenced(
	ctx context.Context,
	ownScopeID string,
	lookupIDs []string,
	ranges []supplychaincore.HolderKeyRange,
	timeout time.Duration,
) (supplychaincore.HolderKeyRangeRead, error) {
	const reader = telemetry.SupplyChainImpactSupportsReaderFanoutHoldersKeyRange
	var read supplychaincore.HolderKeyRangeRead
	minLSN, err := capturePrimaryWALLSN(ctx, s.DB, s.Beginner)
	if err != nil {
		return read, err
	}
	var readinessChecked, readinessReady bool
	var readinessErr error
	err = s.LSNReader.ReadAtOrAfterLSN(ctx, minLSN, func(attemptCtx context.Context, queryer db.Queryer) error {
		read = supplychaincore.HolderKeyRangeRead{}
		readinessChecked, readinessReady, readinessErr = false, false, nil
		var attemptRead supplychaincore.HolderKeyRangeRead
		if err := setBoundedReadTimeout(attemptCtx, queryer, timeout); err != nil {
			return fmt.Errorf("set supply chain impact holder key-range timeout: %w", err)
		}
		ready, probeErr := SupplyChainImpactSupportsReady(attemptCtx, queryer)
		readinessChecked, readinessReady, readinessErr = true, ready, probeErr
		if probeErr != nil {
			return probeErr
		}
		if !ready {
			return nil
		}
		seen := make(map[string]struct{})
		run := func(rangeIndex int, kind, query string, args ...any) error {
			start := time.Now()
			found, qErr := queryScopeIDsRaw(attemptCtx, queryer, query, args...)
			if qErr != nil {
				qErr = classifyFanOutReadError(qErr)
			}
			attemptRead.Statements = append(attemptRead.Statements, supplychaincore.HolderReadStatement{Kind: kind, Range: rangeIndex, Duration: time.Since(start), Err: qErr})
			if qErr != nil {
				return qErr
			}
			for _, id := range found {
				seen[id] = struct{}{}
			}
			return nil
		}
		if HolderLookupExceedsTokenBytes(lookupIDs) {
			attemptRead.Fallback = true
			if err := run(1, telemetry.FanOutReadKindHolders, FindSupplyChainImpactHoldersQuery, lookupIDs, ownScopeID); err != nil {
				read = attemptRead
				return fmt.Errorf("%s fallback statement for a lookup id over %d bytes: %w", telemetry.FanOutReadKindHolders, HolderMemberTokenMaxBytes, err)
			}
			attemptRead.Scopes = sortedScopes(seen)
			read = attemptRead
			return nil
		}
		if err := setHolderPlanCacheMode(attemptCtx, queryer, HolderKeyRangePlanCacheMode); err != nil {
			return classifyFanOutReadError(err)
		}
		for i, keyRange := range ranges {
			tokens := HolderMemberTokens(lookupIDs, i, len(ranges))
			var stmtErr error
			if keyRange.Upper == "" {
				stmtErr = run(i+1, telemetry.FanOutReadKindHoldersKeyRange, FindSupplyChainImpactHolderOpenKeyRangeQuery, lookupIDs, ownScopeID, tokens)
			} else {
				stmtErr = run(i+1, telemetry.FanOutReadKindHoldersKeyRange, FindSupplyChainImpactHolderKeyRangeQuery, tokens, ownScopeID)
			}
			if stmtErr != nil {
				read = attemptRead
				return fmt.Errorf("%s statement %d of %d: %w", telemetry.FanOutReadKindHoldersKeyRange, i+1, len(ranges), stmtErr)
			}
		}
		attemptRead.Scopes = sortedScopes(seen)
		read = attemptRead
		return nil
	})
	if err != nil {
		if readinessChecked && readinessErr != nil {
			return read, observeSupplyChainImpactSupportsReadiness(ctx, s.Instruments, reader, false, readinessErr)
		}
		return read, err
	}
	if readinessChecked && !readinessReady {
		return read, observeSupplyChainImpactSupportsReadiness(ctx, s.Instruments, reader, false, nil)
	}
	s.Instruments.RecordSupplyChainImpactSupportsRead(ctx, reader, telemetry.SupplyChainImpactSupportsReadServed)
	return read, nil
}

// sortedScopes returns the scope ids of seen in order.
func sortedScopes(seen map[string]struct{}) []string {
	scopes := make([]string, 0, len(seen))
	for id := range seen {
		scopes = append(scopes, id)
	}
	sort.Strings(scopes)
	return scopes
}

// queryScopeIDs runs one scope-id statement on tx and classifies a timeout
// like every fan-out read.
func queryScopeIDs(ctx context.Context, tx db.Transaction, query string, args ...any) ([]string, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, classifyFanOutReadError(err)
	}
	defer func() { _ = rows.Close() }()
	var scopes []string
	for rows.Next() {
		var scopeID string
		if err := rows.Scan(&scopeID); err != nil {
			return nil, fmt.Errorf("scan supply chain impact holder key-range scope: %w", err)
		}
		scopes = append(scopes, scopeID)
	}
	if err := rows.Err(); err != nil {
		return nil, classifyFanOutReadError(err)
	}
	return scopes, nil
}

// The production store always satisfies the key-range seam: a decorator that
// stops forwarding it silently restores the unbounded hot singleton (#10643).
var _ supplychaincore.HolderKeyRangeReader = SupplyChainImpactFanOutStore{}
