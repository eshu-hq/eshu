// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/wake"

	sharedintent "github.com/eshu-hq/eshu/go/internal/contract/intent"
	phasecontract "github.com/eshu-hq/eshu/go/internal/contract/phase"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	graphProjectionPhaseStateBatchSize = 250
	graphProjectionPhaseColumnsPerRow  = 8
	// graphProjectionPhaseStateLookupChunkSize bounds one batched
	// readiness lookup (#7724 1A). Each chunk is a single UNNEST/JOIN
	// query over at most this many distinct keys, so a widen round costs
	// ceil(keys/1000) queries instead of one Lookup per key.
	graphProjectionPhaseStateLookupChunkSize = 1000
)

const graphProjectionPhaseStateSchemaSQL = `
CREATE TABLE IF NOT EXISTS graph_projection_phase_state (
    scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
    acceptance_unit_id TEXT NOT NULL,
    source_run_id TEXT NOT NULL,
    generation_id TEXT NOT NULL REFERENCES scope_generations(generation_id) ON DELETE CASCADE,
    keyspace TEXT NOT NULL,
    phase TEXT NOT NULL,
    committed_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (scope_id, acceptance_unit_id, source_run_id, generation_id, keyspace, phase)
);
CREATE INDEX IF NOT EXISTS graph_projection_phase_state_updated_idx
    ON graph_projection_phase_state (updated_at DESC);
`

const upsertGraphProjectionPhaseStateBatchPrefix = `
INSERT INTO graph_projection_phase_state (
    scope_id, acceptance_unit_id, source_run_id, generation_id,
    keyspace, phase, committed_at, updated_at
) VALUES `

const upsertGraphProjectionPhaseStateBatchSuffix = `
ON CONFLICT (scope_id, acceptance_unit_id, source_run_id, generation_id, keyspace, phase) DO UPDATE
SET committed_at = EXCLUDED.committed_at,
    updated_at = EXCLUDED.updated_at
`

const lookupGraphProjectionPhaseStateSQL = `
SELECT TRUE
FROM graph_projection_phase_state
WHERE scope_id = $1
  AND acceptance_unit_id = $2
  AND source_run_id = $3
  AND generation_id = $4
  AND keyspace = $5
  AND phase = $6
LIMIT 1
`

// lookupGraphProjectionPhaseStateBatchSQL resolves one chunk of exact
// bounded readiness keys for one phase in a single round trip (#7724 1A).
// The multi-argument UNNEST zips the five key arrays positionally and the
// JOIN probes the (scope_id, acceptance_unit_id, source_run_id,
// generation_id, keyspace, phase) primary key once per key, so the plan is
// a nested loop over PK index scans with no sequential scan. Only present
// keys return rows; the caller treats absent keys as not-found, exactly
// like a Lookup miss. A present row is always ready: the table stores
// commit markers, and Lookup answers ready=TRUE for every row it finds.
const lookupGraphProjectionPhaseStateBatchSQL = `
SELECT a.scope_id, a.acceptance_unit_id, a.source_run_id, a.generation_id, a.keyspace
FROM UNNEST($1::text[], $2::text[], $3::text[], $4::text[], $5::text[]) AS k(scope_id, acceptance_unit_id, source_run_id, generation_id, keyspace)
JOIN graph_projection_phase_state AS a
  ON a.scope_id = k.scope_id
 AND a.acceptance_unit_id = k.acceptance_unit_id
 AND a.source_run_id = k.source_run_id
 AND a.generation_id = k.generation_id
 AND a.keyspace = k.keyspace
 AND a.phase = $6
`

// GraphProjectionPhaseStateStore persists graph-write readiness rows in
// PostgreSQL.
type GraphProjectionPhaseStateStore struct {
	database db.ExecQueryer
	// Instruments records waiting-wake outcomes; nil disables recording. Phase
	// publish is the providing save for phase_committed (#10876), waking in the
	// caller's transaction when passed one, or as a following statement otherwise.
	Instruments *telemetry.Instruments
	// deferred holds waiting-wake requeue counts until the transaction owner calls AfterCommit (#11624); nil means autocommit emission at statement time.
	deferred *deferredWakeRequeues
}

// DeferWakeRequeues marks the store as running over a caller-owned
// transaction: its waiting-wake requeue counts wait for AfterCommit, so a
// rolled-back transaction counts nothing (#11624). Idempotent (#12299): repeat calls never discard buffered counts; call before Upsert.
func (s *GraphProjectionPhaseStateStore) DeferWakeRequeues() {
	if s.deferred == nil {
		s.deferred = &deferredWakeRequeues{}
	}
}

// AfterCommit emits the requeue counts Upsert deferred. The transaction owner
// calls it after Commit succeeded; an owner that rolled back must not. It is
// a no-op for a store that never deferred and when called twice.
func (s *GraphProjectionPhaseStateStore) AfterCommit(ctx context.Context) {
	s.deferred.flush(ctx, s.Instruments)
}

// NewGraphProjectionPhaseStateStore constructs a store backed by the provided
// database handle. Backstop (#12299): a db.Transaction handle auto-defers waiting-wake requeues until AfterCommit.
func NewGraphProjectionPhaseStateStore(database db.ExecQueryer) *GraphProjectionPhaseStateStore {
	store := &GraphProjectionPhaseStateStore{database: database}
	if _, isTx := database.(db.Transaction); isTx {
		store.DeferWakeRequeues()
	}
	return store
}

// GraphProjectionPhaseStateSchemaSQL returns the DDL for graph readiness state.
func GraphProjectionPhaseStateSchemaSQL() string {
	return graphProjectionPhaseStateSchemaSQL
}

// NewTxGraphProjectionPhaseStateStore is the sanctioned tx-backed constructor: deferral always initialized (#12299).
func NewTxGraphProjectionPhaseStateStore(tx db.Transaction) *GraphProjectionPhaseStateStore {
	store := &GraphProjectionPhaseStateStore{database: tx}
	store.DeferWakeRequeues()
	return store
}

// EnsureSchema applies the graph readiness DDL.
func (s *GraphProjectionPhaseStateStore) EnsureSchema(ctx context.Context) error {
	_, err := s.database.ExecContext(ctx, graphProjectionPhaseStateSchemaSQL)
	return err
}

// Upsert writes readiness rows in batches.
func (s *GraphProjectionPhaseStateStore) Upsert(ctx context.Context, rows []phasecontract.PhaseState) error {
	if len(rows) == 0 {
		return nil
	}
	ctx = wake.WithTxCoalescer(ctx)
	if s.deferred != nil {
		ctx = withDeferredWakeRequeues(ctx, s.deferred)
	}

	for i := 0; i < len(rows); i += graphProjectionPhaseStateBatchSize {
		end := i + graphProjectionPhaseStateBatchSize
		if end > len(rows) {
			end = len(rows)
		}
		if err := upsertGraphProjectionPhaseStateBatch(ctx, s.database, rows[i:end]); err != nil {
			return err
		}
	}

	// #10876: the phase publish is the providing save for the phase_committed
	// wait kind. The wake runs in this call — inside the caller's transaction
	// when the caller passes one (the backfill seam does), as a following
	// statement otherwise. The key is coarser than one phase row on purpose:
	// the claim gate and the handler re-check the exact requirement, so the
	// wake is a hint that cannot start work early.
	seen := make(map[string]struct{}, len(rows))
	now := time.Now().UTC()
	for _, row := range rows {
		key := waitingScopeGenerationKey(row.Key.ScopeID, row.Key.GenerationID)
		if key == "" {
			continue
		}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		if _, _, err := wakeWaitingByKey(ctx, s.database, s.Instruments, WaitingWakeSiteInTx,
			WaitingKindPhaseCommitted, key, now); err != nil {
			return fmt.Errorf("wake phase-committed waits: %w", err)
		}
	}

	// #11104: rows whose (keyspace, phase) a deferral map row enrolls also
	// wake the exact key, in the same transaction. Rows of any other phase
	// send no extra statement. The caller re-wakes after its commit
	// (WakeExactPhaseWaitsAfterCommit) for a waiter that parks inside the
	// open window.
	if err := wakeExactPhaseWaits(ctx, s.database, s.Instruments,
		telemetry.WaitingWakeSitePhaseExactInTx, rows, now); err != nil {
		return err
	}
	if hasReadinessGatePhaseRow(rows) {
		if err := wake.NotifyReducerDomains(ctx, s.database); err != nil {
			return fmt.Errorf("notify readiness gate phase commit: %w", err)
		}
	}

	return nil
}

func hasReadinessGatePhaseRow(rows []phasecontract.PhaseState) bool {
	for _, row := range rows {
		if row.Phase != phasecontract.PhaseCanonicalNodesCommitted ||
			strings.TrimSpace(row.Key.SourceRunID) != strings.TrimSpace(row.Key.GenerationID) {
			continue
		}
		switch row.Key.Keyspace {
		case phasecontract.KeyspaceCloudResourceUID,
			phasecontract.KeyspaceKubernetesWorkloadUID,
			phasecontract.KeyspaceSecurityGroupRuleUID,
			phasecontract.KeyspaceSecurityGroupEndpointUID:
			return true
		default:
			// Non-readiness keyspaces do not gate any domain_readiness_gates row.
		}
	}
	return false
}

// Lookup reports whether the exact bounded readiness phase exists.
func (s *GraphProjectionPhaseStateStore) Lookup(
	ctx context.Context,
	key phasecontract.PhaseKey,
	phase phasecontract.Phase,
) (bool, bool, error) {
	rows, err := s.database.QueryContext(
		ctx,
		lookupGraphProjectionPhaseStateSQL,
		key.ScopeID,
		key.AcceptanceUnitID,
		key.SourceRunID,
		key.GenerationID,
		string(key.Keyspace),
		string(phase),
	)
	if err != nil {
		return false, false, fmt.Errorf("query graph projection phase state: %w", err)
	}
	defer func() { _ = rows.Close() }()

	if !rows.Next() {
		return false, false, nil
	}

	var ready bool
	if err := rows.Scan(&ready); err != nil {
		if err == sql.ErrNoRows {
			return false, false, nil
		}
		return false, false, fmt.Errorf("scan graph projection phase state: %w", err)
	}
	return ready, true, rows.Err()
}

// PublishGraphProjectionPhases implements phasecontract.PhasePublisher.
func (s *GraphProjectionPhaseStateStore) PublishGraphProjectionPhases(ctx context.Context, rows []phasecontract.PhaseState) error {
	return s.Upsert(ctx, rows)
}

// NewGraphProjectionReadinessLookup performs exact readiness lookup against the
// durable graph projection phase table.
func NewGraphProjectionReadinessLookup(database db.ExecQueryer) phasecontract.ReadinessLookup {
	store := NewGraphProjectionPhaseStateStore(database)

	return func(key phasecontract.PhaseKey, phase phasecontract.Phase) (bool, bool) {
		ready, found, err := store.Lookup(context.Background(), key, phase)
		if err != nil {
			return false, false
		}
		return ready, found
	}
}

// LookupBatch returns the subset of keys whose phase row is present in
// graph_projection_phase_state (#7724 1A). It issues one UNNEST/JOIN query
// per chunk of at most graphProjectionPhaseStateLookupChunkSize distinct
// keys, so a widen round costs ceil(keys/1000) queries instead of one
// Lookup per key.
//
// Keys are normalized (TrimSpace) before the query and compared on
// normalized keys, matching the prefetch closure's comparison; keys that
// fail validation cannot match and are skipped without a query. Absent
// keys are simply missing from the result, exactly like a Lookup miss,
// and every returned key is ready (phase rows are publish-once commit
// markers). A query error fails the whole batch: the caller must fail its
// selection rather than drop or keep rows. An empty key set issues no
// query.
//
// The call records keys/queries/rows/duration into the context's
// PrefetchStats when the caller attached one.
func (s *GraphProjectionPhaseStateStore) LookupBatch(
	ctx context.Context,
	keys []phasecontract.PhaseKey,
	phase phasecontract.Phase,
) ([]phasecontract.PhaseKey, error) {
	seen := make(map[string]struct{}, len(keys))
	distinct := make([]phasecontract.PhaseKey, 0, len(keys))
	for _, key := range keys {
		key.ScopeID = strings.TrimSpace(key.ScopeID)
		key.AcceptanceUnitID = strings.TrimSpace(key.AcceptanceUnitID)
		key.SourceRunID = strings.TrimSpace(key.SourceRunID)
		key.GenerationID = strings.TrimSpace(key.GenerationID)
		key.Keyspace = phasecontract.Keyspace(strings.TrimSpace(string(key.Keyspace)))
		if err := key.Validate(); err != nil {
			continue
		}
		composite := graphProjectionReadinessCompositeKey(key, phase)
		if _, dup := seen[composite]; dup {
			continue
		}
		seen[composite] = struct{}{}
		distinct = append(distinct, key)
	}
	if len(distinct) == 0 {
		return nil, nil
	}

	start := time.Now()
	found := make([]phasecontract.PhaseKey, 0, len(distinct))
	queries := 0
	for i := 0; i < len(distinct); i += graphProjectionPhaseStateLookupChunkSize {
		end := i + graphProjectionPhaseStateLookupChunkSize
		if end > len(distinct) {
			end = len(distinct)
		}
		chunkFound, err := s.lookupPhaseChunk(ctx, distinct[i:end], phase)
		if err != nil {
			sharedintent.RecordPrefetch(ctx, sharedintent.PrefetchKindReadiness, len(distinct), queries, len(found), 0, time.Since(start))
			return nil, err
		}
		found = append(found, chunkFound...)
		queries++
	}
	sharedintent.RecordPrefetch(ctx, sharedintent.PrefetchKindReadiness, len(distinct), queries, len(found), 0, time.Since(start))
	return found, nil
}

// lookupPhaseChunk resolves one chunk of normalized distinct keys for one
// phase with a single UNNEST/JOIN query and returns the present keys.
func (s *GraphProjectionPhaseStateStore) lookupPhaseChunk(
	ctx context.Context,
	chunk []phasecontract.PhaseKey,
	phase phasecontract.Phase,
) ([]phasecontract.PhaseKey, error) {
	scopes := make([]string, len(chunk))
	units := make([]string, len(chunk))
	runs := make([]string, len(chunk))
	generations := make([]string, len(chunk))
	keyspaces := make([]string, len(chunk))
	for i, key := range chunk {
		scopes[i] = key.ScopeID
		units[i] = key.AcceptanceUnitID
		runs[i] = key.SourceRunID
		generations[i] = key.GenerationID
		keyspaces[i] = string(key.Keyspace)
	}
	rows, err := s.database.QueryContext(
		ctx, lookupGraphProjectionPhaseStateBatchSQL,
		scopes, units, runs, generations, keyspaces, strings.TrimSpace(string(phase)),
	)
	if err != nil {
		return nil, fmt.Errorf("query graph projection phase state batch (%d keys): %w", len(chunk), err)
	}
	defer func() { _ = rows.Close() }()
	var found []phasecontract.PhaseKey
	for rows.Next() {
		var scopeID, acceptanceUnitID, sourceRunID, generationID, keyspace string
		if err := rows.Scan(&scopeID, &acceptanceUnitID, &sourceRunID, &generationID, &keyspace); err != nil {
			return nil, fmt.Errorf("scan graph projection phase state batch: %w", err)
		}
		found = append(found, phasecontract.PhaseKey{
			ScopeID:          strings.TrimSpace(scopeID),
			AcceptanceUnitID: strings.TrimSpace(acceptanceUnitID),
			SourceRunID:      strings.TrimSpace(sourceRunID),
			GenerationID:     strings.TrimSpace(generationID),
			Keyspace:         phasecontract.Keyspace(strings.TrimSpace(keyspace)),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate graph projection phase state batch (%d keys): %w", len(chunk), err)
	}
	return found, nil
}

// NewGraphProjectionReadinessPrefetch batches exact phase lookups and returns
// an in-memory lookup closure for the current runner cycle.
//
// The batch resolves through GraphProjectionPhaseStateStore.LookupBatch:
// one UNNEST/JOIN query per 1000 distinct keys (#7724 1A), replacing the
// former one-Lookup-per-key loop. Per-key found/not-found semantics,
// TrimSpace normalization, and the batch-error-fails-selection contract
// are unchanged.
func NewGraphProjectionReadinessPrefetch(database db.ExecQueryer) phasecontract.ReadinessPrefetch {
	store := NewGraphProjectionPhaseStateStore(database)

	return func(ctx context.Context, keys []phasecontract.PhaseKey, phase phasecontract.Phase) (phasecontract.ReadinessLookup, error) {
		found, err := store.LookupBatch(ctx, keys, phase)
		if err != nil {
			return nil, err
		}
		readyByKey := make(map[string]bool, len(found))
		for _, key := range found {
			readyByKey[graphProjectionReadinessCompositeKey(key, phase)] = true
		}

		return func(key phasecontract.PhaseKey, phase phasecontract.Phase) (bool, bool) {
			composite := graphProjectionReadinessCompositeKey(key, phase)
			ready, ok := readyByKey[composite]
			return ready, ok
		}, nil
	}
}

func upsertGraphProjectionPhaseStateBatch(ctx context.Context, database db.ExecQueryer, batch []phasecontract.PhaseState) error {
	if len(batch) == 0 {
		return nil
	}

	// Sort and deduplicate by PK in C/byte order to avoid 40P01 deadlocks.
	ordered := make([]phasecontract.PhaseState, 0, len(batch))
	for _, row := range batch {
		if err := row.Key.Validate(); err != nil {
			return fmt.Errorf("validate graph projection phase key: %w", err)
		}
		row.Key.ScopeID = strings.TrimSpace(row.Key.ScopeID)
		row.Key.AcceptanceUnitID = strings.TrimSpace(row.Key.AcceptanceUnitID)
		row.Key.SourceRunID = strings.TrimSpace(row.Key.SourceRunID)
		row.Key.GenerationID = strings.TrimSpace(row.Key.GenerationID)
		row.Key.Keyspace = phasecontract.Keyspace(strings.TrimSpace(string(row.Key.Keyspace)))
		row.Phase = phasecontract.Phase(strings.TrimSpace(string(row.Phase)))
		ordered = append(ordered, row)
	}
	slices.SortFunc(ordered, func(a, b phasecontract.PhaseState) int {
		return cmp.Or(
			cmp.Compare(a.Key.ScopeID, b.Key.ScopeID),
			cmp.Compare(a.Key.AcceptanceUnitID, b.Key.AcceptanceUnitID),
			cmp.Compare(a.Key.SourceRunID, b.Key.SourceRunID),
			cmp.Compare(a.Key.GenerationID, b.Key.GenerationID),
			cmp.Compare(string(a.Key.Keyspace), string(b.Key.Keyspace)),
			cmp.Compare(string(a.Phase), string(b.Phase)),
		)
	})
	deduped := ordered[:0]
	for _, row := range ordered {
		if n := len(deduped); n > 0 && graphProjectionReadinessCompositeKey(deduped[n-1].Key, deduped[n-1].Phase) == graphProjectionReadinessCompositeKey(row.Key, row.Phase) {
			deduped[n-1] = row
			continue
		}
		deduped = append(deduped, row)
	}

	args := make([]any, 0, len(deduped)*graphProjectionPhaseColumnsPerRow)
	var values strings.Builder
	for i, row := range deduped {
		committedAt := row.CommittedAt.UTC()
		if committedAt.IsZero() {
			committedAt = time.Now().UTC()
		}
		updatedAt := row.UpdatedAt.UTC()
		if updatedAt.IsZero() {
			updatedAt = committedAt
		}
		if i > 0 {
			values.WriteString(", ")
		}
		o := i * graphProjectionPhaseColumnsPerRow
		fmt.Fprintf(&values, "($%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d)", o+1, o+2, o+3, o+4, o+5, o+6, o+7, o+8)
		args = append(args, row.Key.ScopeID, row.Key.AcceptanceUnitID, row.Key.SourceRunID, row.Key.GenerationID, string(row.Key.Keyspace), string(row.Phase), committedAt, updatedAt)
	}

	query := upsertGraphProjectionPhaseStateBatchPrefix + values.String() + upsertGraphProjectionPhaseStateBatchSuffix
	if _, err := database.ExecContext(ctx, query, args...); err != nil {
		return fmt.Errorf("upsert graph projection phase state batch (%d rows): %w", len(deduped), err)
	}
	return nil
}

func graphProjectionReadinessCompositeKey(key phasecontract.PhaseKey, phase phasecontract.Phase) string {
	return strings.Join([]string{
		strings.TrimSpace(key.ScopeID),
		strings.TrimSpace(key.AcceptanceUnitID),
		strings.TrimSpace(key.SourceRunID),
		strings.TrimSpace(key.GenerationID),
		strings.TrimSpace(string(key.Keyspace)),
		strings.TrimSpace(string(phase)),
	}, "|")
}
