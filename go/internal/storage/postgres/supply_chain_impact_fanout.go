// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// supplyChainImpactFanOutReadTimeout bounds one holder-read statement. The
// 5 ms (one CVE) and 130 ms (200-CVE chunk) calibration predates hot ids: on
// QA a hot id's shipped read ran 11.42 s cold (#10643), which is why a hot
// singleton whose routing mass sits above the key-range gate reads as key-range
// statements (#10972 H2 A2) while at-or-under-gate singletons keep the
// shipped single statement. Ten seconds stops a regressed plan from pinning a
// connection and a snapshot, and the pass fails (and is retried) rather than
// proceeding without its holders.
const supplyChainImpactFanOutReadTimeout = 10 * time.Second

// setSupplyChainImpactFanOutReadTimeoutQuery scopes the statement timeout to the
// read transaction, so a pooled connection never carries it away.
const setSupplyChainImpactFanOutReadTimeoutQuery = `SELECT set_config('statement_timeout', $1, true)`

// holderDirectLooseIndexScanCTEs defines the WITH RECURSIVE loose index scan
// CTEs for the cve_id and advisory_id holder-lookup arms (#10643). Each arm
// jumps directly to each distinct (scope_id, generation_id) pair via Index
// Only Scan on supply_chain_impact_finding_supports_cve_scope_gen_idx (migration
// 380) and _advisory_scope_gen_idx (migration 381), instead of scanning every
// support row of a hot CVE or advisory. Shared by FindSupplyChainImpactHoldersQuery
// and FindSupplyChainImpactHolderOpenKeyRangeQuery so direct-arm semantics stay
// single-sourced.
const holderDirectLooseIndexScanCTEs = `
WITH RECURSIVE
lookup_ids(id) AS MATERIALIZED (
    SELECT DISTINCT id FROM unnest($1::text[]) AS t(id) WHERE id <> ''
),
cve_pairs(cve_id, scope_id, generation_id) AS (
    SELECT first_row.cve_id, first_row.scope_id, first_row.generation_id
    FROM lookup_ids AS k
    CROSS JOIN LATERAL (
        SELECT s.cve_id, s.scope_id, s.generation_id
        FROM supply_chain_impact_finding_supports AS s
        WHERE s.cve_id <> ''
          AND s.cve_id = k.id
        ORDER BY s.cve_id, s.scope_id, s.generation_id
        LIMIT 1
    ) AS first_row
    UNION ALL
    SELECT next_row.cve_id, next_row.scope_id, next_row.generation_id
    FROM cve_pairs AS prev
    CROSS JOIN LATERAL (
        SELECT s.cve_id, s.scope_id, s.generation_id
        FROM supply_chain_impact_finding_supports AS s
        WHERE s.cve_id <> ''
          AND s.cve_id = prev.cve_id
          AND (s.scope_id, s.generation_id) > (prev.scope_id, prev.generation_id)
        ORDER BY s.cve_id, s.scope_id, s.generation_id
        LIMIT 1
    ) AS next_row
),
advisory_pairs(advisory_id, scope_id, generation_id) AS (
    SELECT first_row.advisory_id, first_row.scope_id, first_row.generation_id
    FROM lookup_ids AS k
    CROSS JOIN LATERAL (
        SELECT s.advisory_id, s.scope_id, s.generation_id
        FROM supply_chain_impact_finding_supports AS s
        WHERE s.advisory_id <> ''
          AND s.advisory_id = k.id
        ORDER BY s.advisory_id, s.scope_id, s.generation_id
        LIMIT 1
    ) AS first_row
    UNION ALL
    SELECT next_row.advisory_id, next_row.scope_id, next_row.generation_id
    FROM advisory_pairs AS prev
    CROSS JOIN LATERAL (
        SELECT s.advisory_id, s.scope_id, s.generation_id
        FROM supply_chain_impact_finding_supports AS s
        WHERE s.advisory_id <> ''
          AND s.advisory_id = prev.advisory_id
          AND (s.scope_id, s.generation_id) > (prev.scope_id, prev.generation_id)
        ORDER BY s.advisory_id, s.scope_id, s.generation_id
        LIMIT 1
    ) AS next_row
),`

// FindSupplyChainImpactHoldersQuery returns the scopes that hold an active
// finding support matching any of the given lookup ids, other than the asking
// scope. A support matches on its cve_id, its advisory_id, or its stored
// advisory-group member set (#10408): a re-key retires group and member ids
// no replacement row names, and holders keyed by those ids — a dropped
// member's fallback singleton, an advisory-keyed GHSA-only row, a holder
// whose deciding record names the fragment — are reachable only through the
// second and third arms. The cve_id and advisory_id arms run through
// WITH RECURSIVE loose index scans over
// supply_chain_impact_finding_supports_cve_scope_gen_idx (migration 380) and
// _advisory_scope_gen_idx (migration 381) (#10643), jumping directly between
// distinct (scope_id, generation_id) pairs via Index Only Scan. The three arms
// UNION (scope_id, generation_id) pairs inside one MATERIALIZED candidate set
// (#10564 H3) so the members arm stays on its GIN bitmap (_members_idx) and
// deduplicates pairs before the active-generation join. One join of the pair
// set against the scope's active generation then drops rows left behind by
// superseded generations. The statement reads the per-support table (#11197):
// the table holds live finding facts only, so no tombstone predicate applies.
// The partial arms carry the literal predicate <> ” that proves the partial
// index under a generic plan; the store drops blank lookup ids, so the
// predicate never changes an answer. Exported for plan-shape proofs: EXPLAIN
// tests concatenate it instead of hand-copying it.
const FindSupplyChainImpactHoldersQuery = holderDirectLooseIndexScanCTEs + `
candidates AS MATERIALIZED (
    SELECT scope_id, generation_id FROM cve_pairs
    UNION
    SELECT scope_id, generation_id FROM advisory_pairs
    UNION
    SELECT support.scope_id, support.generation_id
    FROM supply_chain_impact_finding_supports AS support
    WHERE support.payload #> '{provenance,advisory_group_members}' ?| $1::text[]
)
SELECT DISTINCT candidates.scope_id
FROM candidates
JOIN ingestion_scopes AS scope
  ON scope.scope_id = candidates.scope_id
 AND scope.active_generation_id = candidates.generation_id
WHERE candidates.scope_id <> $2
ORDER BY candidates.scope_id
`

// recordSupplyChainImpactFanOutStateQuery updates the calling pass's own item,
// fenced exactly like its acknowledgement: the lease owner, a live lease, and the
// attempt it claimed. $1 now, $2 work item id, $3 lease owner, $4 last attempt,
// $5 the new holder list as JSON (NULL with $6 set deletes the list), $6 whether
// to touch the list at all, $7 whether to consume the origin stamp, $8 the stamp
// the pass saw, $9 whether to clear the owed marker, $10 the full-pass marker
// to store (#10972 D2; NULL leaves the stored marker alone), $11 whether the
// stamp compare ignores the fencing token (#11757). The list is rewritten only
// when $6 is true, so an empty list is never "clear" by accident; a non-empty
// list also sets the durable replay bit so the item's success acknowledgement
// returns it to pending and the next claim drains the list. The stamp is
// deleted only while it still equals $8 (fanOutStampSeenSQL: exactly, or
// without the token when $11 is true, the same compare the pass's replay-flag
// clear used), so a newer stamp written since the claim survives.
var recordSupplyChainImpactFanOutStateQuery = `
UPDATE fact_work_items
SET payload = ((CASE
                   WHEN NOT $6 THEN payload
                   WHEN $5::jsonb IS NULL THEN payload - '` + supplychaincore.PayloadKeyFanOutRemaining + `' - '` + supplychaincore.PayloadKeyFanOutSBOMRemaining + `'
                   WHEN $12::jsonb IS NULL THEN (payload - '` + supplychaincore.PayloadKeyFanOutSBOMRemaining + `') || jsonb_build_object('` + supplychaincore.PayloadKeyFanOutRemaining + `', $5::jsonb)
                   ELSE payload || jsonb_build_object('` + supplychaincore.PayloadKeyFanOutRemaining + `', $5::jsonb, '` + supplychaincore.PayloadKeyFanOutSBOMRemaining + `', $12::jsonb)
               END)
               || CASE WHEN $10::jsonb IS NULL THEN '{}'::jsonb
                       ELSE jsonb_build_object('` + supplychaincore.PayloadKeyFullPassMarker + `', $10::jsonb) END)
               - CASE WHEN $7 AND ` + fanOutStampSeenSQL("$8::jsonb", "$11::boolean") + `
                      THEN '` + supplychaincore.PayloadKeyFanOutOrigin + `' ELSE '' END
               - CASE WHEN $9 THEN '` + supplychaincore.PayloadKeyFanOutOwed + `' ELSE '' END,
    cross_scope_replay_required = cross_scope_replay_required OR ($6 AND $5::jsonb IS NOT NULL),
    updated_at = $1
WHERE work_item_id = $2
  AND stage = 'reducer'
  AND lease_owner = $3
  AND status IN ('claimed', 'running')
  AND claim_until > clock_timestamp()
  AND last_attempt_at = $4
`

// SupplyChainImpactFanOutStore is the Postgres implementation of
// supplychaincore.SupplyChainImpactFanOut (#9695).
type SupplyChainImpactFanOutStore struct {
	// Beginner opens the short read-only transaction a holder read runs in.
	Beginner db.Beginner
	// DB runs the autocommit reopen and state statements.
	DB db.ExecQueryer
	// LeaseOwner is the reducer worker's lease owner, the same value its queue
	// uses, so the state update is fenced like an acknowledgement.
	LeaseOwner string
	// Now supplies the reopen timestamp; nil uses time.Now in UTC.
	Now func() time.Time
	// Instruments records the supports reads of this store on
	// eshu_dp_supply_chain_impact_supports_reads_total (#11197). Nil records
	// nothing.
	Instruments *telemetry.Instruments
	// ReadTimeout overrides the holder-read statement timeout; zero uses
	// supplyChainImpactFanOutReadTimeout. Tests shorten it.
	ReadTimeout time.Duration
	// FactWriteStop, when set, makes the handler-entry gate also require the finding-fact
	// reject trigger to be enabled (#10880 PR-C2 k): the supports-only writer must not run
	// before the stop that keeps an old writer from writing facts exists. Nil skips the check
	// (tests, and a deployment of a schema without the trigger).
	FactWriteStop *SupplyChainImpactFactWriteStopWatch
	// LSNReader, when set, routes bounded holder reads (FindHolderScopes and
	// FindHolderScopesByKeyRange) to an LSN-fenced streaming standby with
	// transparent primary fallback (#11938). Writes, reopens, and in-flight
	// claim reads stay on the primary DB/Beginner.
	LSNReader db.LSNFencedReader
}

// RequireSupportsReady is the handler-entry gate of the holder reads
// (supplychaincore.SupplyChainImpactSupportsGate, #11197): one autocommit read of
// the readiness predicate before the pass loads or writes anything. A table that
// is not ready returns the typed non-counting refusal, counted as not_ready on
// eshu_dp_supply_chain_impact_supports_reads_total under the fan-out holder
// reader; a ready table records nothing here, since each holder read counts its
// own served outcome.
func (s SupplyChainImpactFanOutStore) RequireSupportsReady(ctx context.Context) error {
	if s.DB == nil {
		return errors.New("supply chain impact fan-out database is required")
	}
	if err := requireSupplyChainImpactSupportsReady(ctx, s.DB, s.Instruments, telemetry.SupplyChainImpactSupportsReaderFanoutHolders); err != nil {
		return err
	}
	return s.requireFactWriteStopArmed(ctx)
}

// requireFactWriteStopArmed defers the pass, non-counting, while the finding-fact reject trigger is
// not enabled, counted as not_ready under the fact_write_stop reader: a supports-only write before the
// stop exists would let an old writer and a new one disagree about where a finding lives. An
// unreadable trigger fails the gate (counted failed): it is not an enabled one.
func (s SupplyChainImpactFanOutStore) requireFactWriteStopArmed(ctx context.Context) error {
	if s.FactWriteStop == nil {
		return nil
	}
	reader := telemetry.SupplyChainImpactSupportsReaderFactWriteStop
	armed, err := s.FactWriteStop.Armed(ctx)
	if err != nil {
		s.Instruments.RecordSupplyChainImpactSupportsRead(ctx, reader, telemetry.SupplyChainImpactSupportsReadFailed)
		return err
	}
	if !armed {
		s.Instruments.RecordSupplyChainImpactSupportsRead(ctx, reader, telemetry.SupplyChainImpactSupportsReadNotReady)
		return &supplychaincore.SupplyChainImpactSupportsNotReadyError{Reader: reader}
	}
	return nil
}

// The store carries the handler-entry gate. The handler finds the gate by an
// optional type assertion, so a signature drift would turn the gate off without an
// error; this pin fails the build on a signature drift. It does not catch a wrapper
// that hides the method.
var _ supplychaincore.SupplyChainImpactSupportsGate = SupplyChainImpactFanOutStore{}

func (s SupplyChainImpactFanOutStore) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

// FindHolderScopes returns the scopes other than ownScopeID that hold an active
// finding row matching any of lookupIDs (CVE, advisory, or member ids),
// sorted. When every lookup id fits within HolderMemberTokenMaxBytes, it runs
// FindSupplyChainImpactHolderOpenKeyRangeQuery with all 17 foreign-member
// token buckets under HolderKeyRangePlanCacheMode (#11974), avoiding the
// members_idx heap scan while keeping exact parity; otherwise it falls back to
// FindSupplyChainImpactHoldersQuery. It runs as one read-only transaction
// under a statement timeout and fails with supplychaincore.ErrFanOutReadTimeout
// when the timeout fires.
func (s SupplyChainImpactFanOutStore) FindHolderScopes(
	ctx context.Context,
	ownScopeID string,
	lookupIDs []string,
) ([]string, error) {
	lookupIDs = nonBlankLookupIDs(lookupIDs)
	if len(lookupIDs) == 0 {
		return nil, nil
	}
	if HolderLookupExceedsTokenBytes(lookupIDs) {
		return s.readScopeIDsFromSupports(ctx, telemetry.SupplyChainImpactSupportsReaderFanoutHolders, FindSupplyChainImpactHoldersQuery, lookupIDs, ownScopeID)
	}
	tokens := HolderMemberTokens(lookupIDs, 0, 1)
	return s.readScopeIDsIn(ctx, telemetry.SupplyChainImpactSupportsReaderFanoutHolders, HolderKeyRangePlanCacheMode, FindSupplyChainImpactHolderOpenKeyRangeQuery, lookupIDs, ownScopeID, tokens)
}

// readScopeIDs runs one scope-id query as a short read-only transaction under the
// bounded statement timeout and returns the ids in query order. Every fan-out
// read goes through it, so each has the same timeout, the same typed timeout
// error, and the same retry semantics.
func (s SupplyChainImpactFanOutStore) readScopeIDs(ctx context.Context, query string, args ...any) ([]string, error) {
	return s.readScopeIDsIn(ctx, "", "", query, args...)
}

// readScopeIDsFromSupports is readScopeIDs for a read that answers from the
// supports table (#11197): the transaction is one repeatable-read snapshot whose
// first statement checks that the table is ready, and a table that is not ready
// fails the read with supplychaincore.SupplyChainImpactSupportsNotReadyError instead of answering
// from a partial table.
func (s SupplyChainImpactFanOutStore) readScopeIDsFromSupports(ctx context.Context, reader, query string, args ...any) ([]string, error) {
	return s.readScopeIDsIn(ctx, reader, "", query, args...)
}

// readScopeIDsIn runs one scope-id read. A non-empty reader marks a read that
// answers from the supports table: it is counted on the supports reads counter
// and checks readiness first. A non-empty planMode pins plan_cache_mode for
// the transaction before executing query.
func (s SupplyChainImpactFanOutStore) readScopeIDsIn(ctx context.Context, reader, planMode, query string, args ...any) ([]string, error) {
	fromSupports := reader != ""
	timeout := s.ReadTimeout
	if timeout <= 0 {
		timeout = supplyChainImpactFanOutReadTimeout
	}
	if fromSupports && s.LSNReader != nil {
		return s.readScopeIDsLSNFenced(ctx, reader, planMode, timeout, query, args...)
	}
	if s.Beginner == nil {
		return nil, errors.New("supply chain impact fan-out beginner is required")
	}
	tx, err := s.Beginner.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin supply chain impact fan-out read: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	setMode := "SET TRANSACTION READ ONLY"
	if fromSupports {
		setMode = setHolderKeyRangeSnapshotQuery
	}
	if _, err := tx.ExecContext(ctx, setMode); err != nil {
		return nil, fmt.Errorf("set supply chain impact fan-out read read-only: %w", err)
	}
	rows, err := tx.QueryContext(ctx, setSupplyChainImpactFanOutReadTimeoutQuery, fmt.Sprintf("%dms", timeout.Milliseconds()))
	if err != nil {
		return nil, fmt.Errorf("set supply chain impact fan-out read timeout: %w", err)
	}
	_ = rows.Close()
	if fromSupports {
		if err := requireSupplyChainImpactSupportsReady(ctx, tx, s.Instruments, reader); err != nil {
			// The typed refusal reaches the queue as it is: wrapping it would
			// replace its non-counting class.
			return nil, err
		}
	}
	if err := setHolderPlanCacheMode(ctx, tx, planMode); err != nil {
		return nil, classifyFanOutReadError(err)
	}
	rows, err = tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, classifyFanOutReadError(err)
	}
	defer func() { _ = rows.Close() }()
	var scopes []string
	for rows.Next() {
		var scopeID string
		if err := rows.Scan(&scopeID); err != nil {
			return nil, fmt.Errorf("scan supply chain impact fan-out scope: %w", err)
		}
		scopes = append(scopes, scopeID)
	}
	if err := rows.Err(); err != nil {
		return nil, classifyFanOutReadError(err)
	}
	if fromSupports {
		s.Instruments.RecordSupplyChainImpactSupportsRead(ctx, reader, telemetry.SupplyChainImpactSupportsReadServed)
	}
	return scopes, nil
}

func (s SupplyChainImpactFanOutStore) readScopeIDsLSNFenced(
	ctx context.Context,
	reader string,
	planMode string,
	timeout time.Duration,
	query string,
	args ...any,
) ([]string, error) {
	minLSN, err := capturePrimaryWALLSN(ctx, s.DB, s.Beginner)
	if err != nil {
		return nil, err
	}
	var scopes []string
	var readinessChecked, readinessReady bool
	var readinessErr error
	err = s.LSNReader.ReadAtOrAfterLSN(ctx, minLSN, func(attemptCtx context.Context, queryer db.Queryer) error {
		scopes = nil
		readinessChecked, readinessReady, readinessErr = false, false, nil
		if err := setBoundedReadTimeout(attemptCtx, queryer, timeout); err != nil {
			return fmt.Errorf("set supply chain impact fan-out read timeout: %w", err)
		}
		ready, probeErr := SupplyChainImpactSupportsReady(attemptCtx, queryer)
		readinessChecked, readinessReady, readinessErr = true, ready, probeErr
		if probeErr != nil {
			return probeErr
		}
		if !ready {
			return nil
		}
		if err := setHolderPlanCacheMode(attemptCtx, queryer, planMode); err != nil {
			return err
		}
		found, err := queryScopeIDsRaw(attemptCtx, queryer, query, args...)
		if err != nil {
			return err
		}
		scopes = found
		return nil
	})
	if err != nil {
		if readinessChecked && readinessErr != nil {
			return nil, observeSupplyChainImpactSupportsReadiness(ctx, s.Instruments, reader, false, readinessErr)
		}
		return nil, classifyFanOutReadError(err)
	}
	if readinessChecked && !readinessReady {
		return nil, observeSupplyChainImpactSupportsReadiness(ctx, s.Instruments, reader, false, nil)
	}
	s.Instruments.RecordSupplyChainImpactSupportsRead(ctx, reader, telemetry.SupplyChainImpactSupportsReadServed)
	return scopes, nil
}

// classifyFanOutReadError wraps a statement-timeout failure (SQLSTATE 57014) or
// a context deadline in supplychaincore.ErrFanOutReadTimeout.
func classifyFanOutReadError(err error) error {
	var pgErr *pgconn.PgError
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &pgErr) && pgErr.Code == "57014") {
		return fmt.Errorf("%w: %w", supplychaincore.ErrFanOutReadTimeout, err)
	}
	return fmt.Errorf("find supply chain impact holders: %w", err)
}

// UpdateFanOutState applies state to the calling pass's own queue item, fenced
// on its lease like the acknowledgement. A lost lease is an error: the pass
// failing is correct, because another worker now owns the item and will redo it.
func (s SupplyChainImpactFanOutStore) UpdateFanOutState(
	ctx context.Context,
	intent reducercontract.Intent,
	state supplychaincore.FanOutState,
) error {
	if s.DB == nil {
		return errors.New("supply chain impact fan-out database is required")
	}
	var remaining any
	var sbomRemaining any
	if state.ReplaceRemaining && len(state.Remaining) > 0 {
		encoded, err := json.Marshal(state.Remaining)
		if err != nil {
			return fmt.Errorf("marshal supply chain impact fan-out continuation: %w", err)
		}
		remaining = string(encoded)
		if len(state.SBOMRemaining) > 0 {
			encodedSBOM, err := json.Marshal(state.SBOMRemaining)
			if err != nil {
				return fmt.Errorf("marshal supply chain impact fan-out sbom continuation: %w", err)
			}
			sbomRemaining = string(encodedSBOM)
		}
	}
	var expected any
	if state.ConsumeOrigin && state.ExpectedOrigin != nil {
		encoded, err := fanOutStampSeenJSON(state.ExpectedOrigin, state.ExpectedOriginIgnoresToken)
		if err != nil {
			return fmt.Errorf("marshal supply chain impact fan-out stamp: %w", err)
		}
		expected = string(encoded)
	}
	var marker any
	if state.FullPassMarker != nil {
		encoded, err := json.Marshal(state.FullPassMarker)
		if err != nil {
			return fmt.Errorf("marshal supply chain impact full-pass marker: %w", err)
		}
		marker = string(encoded)
	}
	result, err := s.DB.ExecContext(ctx, recordSupplyChainImpactFanOutStateQuery,
		s.now(), intent.IntentID, s.LeaseOwner, claimedAtValue(intent), remaining, state.ReplaceRemaining, state.ConsumeOrigin, expected, state.ClearOwed, marker,
		state.ExpectedOriginIgnoresToken, sbomRemaining)
	if err != nil {
		return fmt.Errorf("record supply chain impact fan-out state: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("record supply chain impact fan-out state rows affected: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("record supply chain impact fan-out state: lease on %q is no longer held", intent.IntentID)
	}
	return nil
}
