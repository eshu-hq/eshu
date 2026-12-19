// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"

	"github.com/eshu-hq/eshu/go/internal/reducer/retirement"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/keys"
)

const (
	scopeRetirementLockTombstoneForPurgeSQL = `SELECT ` + scopeRetirementColumns + `, COALESCE(lease_owner, '')
		FROM scope_retirements WHERE retirement_id = $1 FOR UPDATE`
	scopeRetirementLockScopeForPurgeSQL = `SELECT scope_id FROM ingestion_scopes WHERE scope_id = $1 FOR NO KEY UPDATE`
	scopeRetirementRelGenIDsSQL         = `SELECT generation_id FROM relationship_generations WHERE scope = $1 ORDER BY generation_id ASC`
	// scopeRetirementDeleteScopeQuery is paired with factkeys.DeleteGenerations
	// in PurgeStandaloneScope (enforced by fact_delete_key_guard_test.go).
	scopeRetirementDeleteScopeQuery     = `DELETE FROM ingestion_scopes WHERE scope_id = $1`
	scopeRetirementCompleteTombstoneSQL = `UPDATE scope_retirements
		SET state = 'complete',
		    phase = 'complete',
		    rows_deleted = $2::jsonb,
		    lease_owner = NULL,
		    claim_until = NULL,
		    last_error_class = '',
		    retired_at = NOW(),
		    updated_at = NOW()
		WHERE retirement_id = $1 AND state = 'pending'
		RETURNING ` + scopeRetirementColumns
)

type scopePurgeStatement struct {
	table string
	query string
}

// standalonePurgeBeforeScopeStatements deletes explicit non-FK scope-keyed
// rows before DELETE FROM ingestion_scopes. Every table here matches an
// explicit_before_scope row in reducer/retirement/standalone_census.go.
var standalonePurgeBeforeScopeStatements = []scopePurgeStatement{
	{table: "shared_projection_intents", query: `DELETE FROM shared_projection_intents WHERE scope_id = $1`},
	{table: "shared_projection_unroutable_intents", query: `DELETE FROM shared_projection_unroutable_intents WHERE scope_id = $1`},
	{table: "collector_generation_dead_letters", query: `DELETE FROM collector_generation_dead_letters WHERE scope_id = $1`},
	{table: "supply_chain_impact_write_admission", query: `DELETE FROM supply_chain_impact_write_admission WHERE scope_id = $1`},
	{table: "supply_chain_impact_asset_dirty_triggers", query: `DELETE FROM supply_chain_impact_asset_dirty_triggers WHERE asset_scope_id = $1`},
	{table: "reducer_readiness_waits", query: `DELETE FROM reducer_readiness_waits WHERE scope_id = $1`},
	{table: "reducer_waiting_items", query: `DELETE FROM reducer_waiting_items WHERE scope_id = $1`},
	{table: "service_materialization_generations", query: `DELETE FROM service_materialization_generations WHERE scope_id = $1`},
	{table: "workflow_work_items", query: `DELETE FROM workflow_work_items WHERE scope_id = $1 AND status NOT IN ` + scopeRetirementLiveWorkStatusesSQL},
	{table: "collector_terminal_failure_acknowledgements", query: `DELETE FROM collector_terminal_failure_acknowledgements WHERE scope_id = $1`},
	{table: "repository_selection_observations", query: `DELETE FROM repository_selection_observations WHERE scope_id = $1`},
	{table: "repository_reindex_requests", query: `DELETE FROM repository_reindex_requests WHERE scope_id = $1`},
	{table: "crossplane_satisfied_by_redrive_state", query: `DELETE FROM crossplane_satisfied_by_redrive_state WHERE xrd_scope_id = $1`},
	{table: "crossplane_satisfied_by_redrive_target_ledger", query: `DELETE FROM crossplane_satisfied_by_redrive_target_ledger WHERE target_scope_id = $1`},
	{table: "aws_cloud_runtime_drift_write_admission", query: `DELETE FROM aws_cloud_runtime_drift_write_admission WHERE scope_id = $1`},
	{table: "incident_freshness_triggers", query: `DELETE FROM incident_freshness_triggers WHERE scope_id = $1`},
	{table: "gcp_freshness_triggers", query: `DELETE FROM gcp_freshness_triggers WHERE parent_scope_id = $1`},
	{table: "cicd_run_watermarks", query: `DELETE FROM cicd_run_watermarks WHERE scope_id = $1`},
	{table: "projected_source_edge", query: `DELETE FROM projected_source_edge WHERE scope_id = $1`},
	{table: "code_interproc_projected_edge", query: `DELETE FROM code_interproc_projected_edge WHERE scope_id = $1`},
	{table: "code_taint_evidence_projected_node", query: `DELETE FROM code_taint_evidence_projected_node WHERE scope_id = $1`},
}

// standalonePurgeByGenerationBeforeScopeStatements deletes generation-keyed
// relationship tables before ingestion_scopes and relationship_generations.
var standalonePurgeByGenerationBeforeScopeStatements = []scopePurgeStatement{
	{table: "relationship_evidence_facts", query: `DELETE FROM relationship_evidence_facts WHERE generation_id = ANY($1)`},
	{table: "relationship_candidates", query: `DELETE FROM relationship_candidates WHERE generation_id = ANY($1)`},
}

// standalonePurgeSidecarLeftoverStatements sweeps any remaining per-fact key
// sidecar rows by scope_id after factkeys.DeleteGenerations.
var standalonePurgeSidecarLeftoverStatements = []scopePurgeStatement{
	{table: "relationship_reference_candidate_keys", query: `DELETE FROM relationship_reference_candidate_keys WHERE scope_id = $1`},
	{table: "package_manifest_consumption_keys", query: `DELETE FROM package_manifest_consumption_keys WHERE scope_id = $1`},
	{table: "package_registry_identity_keys", query: `DELETE FROM package_registry_identity_keys WHERE scope_id = $1`},
	{table: "security_alert_reconciliation_keys", query: `DELETE FROM security_alert_reconciliation_keys WHERE scope_id = $1`},
}

// standalonePurgeAfterScopeStatements deletes tables whose lock order or
// cascade trigger requires running after DELETE FROM ingestion_scopes.
var standalonePurgeAfterScopeStatements = []scopePurgeStatement{
	{table: "supply_chain_impact_scope_pass_state", query: `DELETE FROM supply_chain_impact_scope_pass_state WHERE scope_id = $1`},
	{table: "package_manifest_consumption_key_dirty_scopes", query: `DELETE FROM package_manifest_consumption_key_dirty_scopes WHERE scope_id = $1`},
	{table: "relationship_generations", query: `DELETE FROM relationship_generations WHERE scope = $1`},
	{table: "vulnerability_source_state_packages", query: `DELETE FROM vulnerability_source_state_packages WHERE scope_id = $1`},
}

// PurgeStandaloneScope executes the census-derived Postgres purge for one
// leased pending scope_retirements tombstone and completes it atomically.
// Re-running on an already-complete tombstone is an idempotent no-op.
func (s ScopeRetirementStore) PurgeStandaloneScope(
	ctx context.Context,
	retirementID, leaseOwner string,
) (ScopeRetirementRecord, error) {
	if s.beginner == nil {
		return ScopeRetirementRecord{}, fmt.Errorf("scope retirement purge: beginner is required")
	}
	tx, err := s.beginner.Begin(ctx)
	if err != nil {
		return ScopeRetirementRecord{}, fmt.Errorf("scope retirement purge begin: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	rec, owner, found, err := lockTombstoneForPurge(ctx, tx, retirementID)
	if err != nil {
		return ScopeRetirementRecord{}, err
	}
	if !found {
		return ScopeRetirementRecord{}, ErrScopeRetirementNotFound
	}
	if rec.State == ScopeRetirementStateComplete {
		if err := tx.Commit(); err != nil {
			return ScopeRetirementRecord{}, fmt.Errorf("scope retirement purge commit complete: %w", err)
		}
		committed = true
		return rec, nil
	}
	if leaseOwner != "" && owner != leaseOwner {
		return ScopeRetirementRecord{}, ErrScopeRetirementLeaseLost
	}

	if err := lockScopeRowIfPresent(ctx, tx, rec.ScopeID); err != nil {
		return ScopeRetirementRecord{}, err
	}
	if err := checkPurgeLiveness(ctx, tx, rec.ScopeID); err != nil {
		return ScopeRetirementRecord{}, err
	}
	allGenIDs, err := collectPurgeGenerationIDs(ctx, tx, rec.ScopeID, rec.CapturedGenerationIDs)
	if err != nil {
		return ScopeRetirementRecord{}, err
	}

	ledger := make(map[string]int64)
	for _, stmt := range standalonePurgeBeforeScopeStatements {
		count, err := execScopePurgeCount(ctx, tx, stmt.query, rec.ScopeID)
		if err != nil {
			return ScopeRetirementRecord{}, fmt.Errorf("scope retirement purge %s: %w", stmt.table, err)
		}
		if count > 0 {
			ledger[stmt.table] += count
		}
	}
	if len(allGenIDs) > 0 {
		for _, stmt := range standalonePurgeByGenerationBeforeScopeStatements {
			count, err := execScopePurgeCount(ctx, tx, stmt.query, allGenIDs)
			if err != nil {
				return ScopeRetirementRecord{}, fmt.Errorf("scope retirement purge %s: %w", stmt.table, err)
			}
			if count > 0 {
				ledger[stmt.table] += count
			}
		}
	}

	// Prune key sidecars via factkeys.DeleteGenerations BEFORE deleting
	// ingestion_scopes (paired with scopeRetirementDeleteScopeQuery).
	if len(allGenIDs) > 0 {
		genScopes := make([]string, len(allGenIDs))
		for i := range genScopes {
			genScopes[i] = rec.ScopeID
		}
		pruned := make(map[string]int64)
		if err := factkeys.DeleteGenerations(ctx, tx, genScopes, allGenIDs, pruned); err != nil {
			return ScopeRetirementRecord{}, fmt.Errorf("scope retirement purge fact keys: %w", err)
		}
		for table, count := range pruned {
			if count > 0 {
				ledger[table] += count
			}
		}
	}
	for _, stmt := range standalonePurgeSidecarLeftoverStatements {
		count, err := execScopePurgeCount(ctx, tx, stmt.query, rec.ScopeID)
		if err != nil {
			return ScopeRetirementRecord{}, fmt.Errorf("scope retirement purge sidecar %s: %w", stmt.table, err)
		}
		if count > 0 {
			ledger[stmt.table] += count
		}
	}

	scopesDeleted, err := execScopePurgeCount(ctx, tx, scopeRetirementDeleteScopeQuery, rec.ScopeID)
	if err != nil {
		return ScopeRetirementRecord{}, fmt.Errorf("scope retirement purge ingestion_scopes: %w", err)
	}
	ledger["ingestion_scopes"] = scopesDeleted

	for _, stmt := range standalonePurgeAfterScopeStatements {
		count, err := execScopePurgeCount(ctx, tx, stmt.query, rec.ScopeID)
		if err != nil {
			return ScopeRetirementRecord{}, fmt.Errorf("scope retirement purge %s: %w", stmt.table, err)
		}
		if count > 0 {
			ledger[stmt.table] += count
		}
	}

	ledgerJSON, err := json.Marshal(ledger)
	if err != nil {
		return ScopeRetirementRecord{}, fmt.Errorf("scope retirement purge marshal ledger: %w", err)
	}
	completed, err := completeScopeRetirementTombstone(ctx, tx, retirementID, string(ledgerJSON))
	if err != nil {
		return ScopeRetirementRecord{}, err
	}
	if err := tx.Commit(); err != nil {
		return ScopeRetirementRecord{}, fmt.Errorf("scope retirement purge commit: %w", err)
	}
	committed = true
	return completed, nil
}

// StandaloneScopeCensusUnclassified scans the live Postgres schema and reports
// every scope- or FK-relevant table missing from StandaloneScopeTableDispositions
// plus every stale non-invisible disposition row.
func StandaloneScopeCensusUnclassified(ctx context.Context, database *sql.DB) ([]RetirementCensusHit, []string, error) {
	var schema string
	if err := database.QueryRowContext(ctx, `SELECT current_schema()`).Scan(&schema); err != nil {
		return nil, nil, fmt.Errorf("standalone census current schema: %w", err)
	}
	rolled, err := scanLiveSchemaRetirementHits(ctx, database, schema)
	if err != nil {
		return nil, nil, err
	}
	dispositions := retirement.StandaloneScopeTableDispositions()
	var unclassified []RetirementCensusHit
	for _, hit := range rolled {
		if _, ok := dispositions[hit.Table]; !ok {
			unclassified = append(unclassified, *hit)
		}
	}
	sort.Slice(unclassified, func(i, j int) bool { return unclassified[i].Table < unclassified[j].Table })

	var stale []string
	for table, entry := range dispositions {
		if _, ok := rolled[table]; ok || entry.InvisibleToScan {
			continue
		}
		stale = append(stale, table)
	}
	sort.Strings(stale)
	return unclassified, stale, nil
}

func scanLiveSchemaRetirementHits(ctx context.Context, database *sql.DB, schema string) (map[string]*RetirementCensusHit, error) {
	hits := make(map[string]*RetirementCensusHit)
	colRows, err := database.QueryContext(ctx, retirementCensusColumnHitsSQL, schema)
	if err != nil {
		return nil, fmt.Errorf("standalone census column hits: %w", err)
	}
	defer func() { _ = colRows.Close() }()
	for colRows.Next() {
		var table, cols string
		if err := colRows.Scan(&table, &cols); err != nil {
			return nil, fmt.Errorf("standalone census column scan: %w", err)
		}
		hits[table] = &RetirementCensusHit{Table: table, Columns: parseCensusColumns(cols)}
	}
	if err := colRows.Err(); err != nil {
		return nil, err
	}
	fkRows, err := database.QueryContext(ctx, retirementCensusForeignKeyHitsSQL, schema, retirementCensusParents)
	if err != nil {
		return nil, fmt.Errorf("standalone census fk hits: %w", err)
	}
	defer func() { _ = fkRows.Close() }()
	for fkRows.Next() {
		var table string
		if err := fkRows.Scan(&table); err != nil {
			return nil, fmt.Errorf("standalone census fk scan: %w", err)
		}
		hit, ok := hits[table]
		if !ok {
			hit = &RetirementCensusHit{Table: table}
			hits[table] = hit
		}
		hit.ViaForeignKey = true
	}
	if err := fkRows.Err(); err != nil {
		return nil, err
	}
	partRows, err := database.QueryContext(ctx, retirementCensusPartitionParentsSQL, schema)
	if err != nil {
		return nil, fmt.Errorf("standalone census partition parents: %w", err)
	}
	defer func() { _ = partRows.Close() }()
	parents := make(map[string]string)
	for partRows.Next() {
		var child, parent string
		if err := partRows.Scan(&child, &parent); err != nil {
			return nil, fmt.Errorf("standalone census partition scan: %w", err)
		}
		parents[child] = parent
	}
	if err := partRows.Err(); err != nil {
		return nil, err
	}
	rolled := make(map[string]*RetirementCensusHit)
	for table, hit := range hits {
		if parent, ok := parents[table]; ok {
			table = parent
		}
		merged, ok := rolled[table]
		if !ok {
			merged = &RetirementCensusHit{Table: table}
			rolled[table] = merged
		}
		merged.Columns = mergeCensusColumns(merged.Columns, hit.Columns)
		merged.ViaForeignKey = merged.ViaForeignKey || hit.ViaForeignKey
	}
	return rolled, nil
}

func lockTombstoneForPurge(ctx context.Context, tx db.Transaction, retirementID string) (ScopeRetirementRecord, string, bool, error) {
	rows, err := tx.QueryContext(ctx, scopeRetirementLockTombstoneForPurgeSQL, retirementID)
	if err != nil {
		return ScopeRetirementRecord{}, "", false, fmt.Errorf("scope retirement purge lock tombstone: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return ScopeRetirementRecord{}, "", false, rows.Err()
	}
	rec, owner, err := scanScopeRetirementRowWithKey(rows)
	if err != nil {
		return ScopeRetirementRecord{}, "", false, fmt.Errorf("scope retirement purge scan tombstone: %w", err)
	}
	return rec, owner, true, rows.Err()
}

func lockScopeRowIfPresent(ctx context.Context, tx db.Transaction, scopeID string) error {
	rows, err := tx.QueryContext(ctx, scopeRetirementLockScopeForPurgeSQL, scopeID)
	if err != nil {
		return fmt.Errorf("scope retirement purge lock scope: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return fmt.Errorf("scope retirement purge lock scope scan: %w", err)
		}
	}
	return rows.Err()
}

func collectPurgeGenerationIDs(ctx context.Context, tx db.Transaction, scopeID string, captured []string) ([]string, error) {
	seen := make(map[string]struct{}, len(captured))
	add := func(id string) {
		if id != "" {
			seen[id] = struct{}{}
		}
	}
	for _, id := range captured {
		add(id)
	}
	liveGens, err := listScopeGenerations(ctx, tx, scopeID)
	if err != nil {
		return nil, err
	}
	for _, id := range liveGens {
		add(id)
	}
	relRows, err := tx.QueryContext(ctx, scopeRetirementRelGenIDsSQL, scopeID)
	if err != nil {
		return nil, fmt.Errorf("scope retirement list relationship_generations: %w", err)
	}
	defer func() { _ = relRows.Close() }()
	for relRows.Next() {
		var id string
		if err := relRows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scope retirement scan relationship_generations: %w", err)
		}
		add(id)
	}
	if err := relRows.Err(); err != nil {
		return nil, err
	}
	out := make([]string, 0, len(seen))
	for id := range seen {
		out = append(out, id)
	}
	sort.Strings(out)
	return out, nil
}

func execScopePurgeCount(ctx context.Context, tx db.Transaction, query string, arg any) (int64, error) {
	res, err := tx.ExecContext(ctx, query, arg)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func completeScopeRetirementTombstone(ctx context.Context, tx db.Transaction, retirementID, ledgerJSON string) (ScopeRetirementRecord, error) {
	rows, err := tx.QueryContext(ctx, scopeRetirementCompleteTombstoneSQL, retirementID, ledgerJSON)
	if err != nil {
		return ScopeRetirementRecord{}, fmt.Errorf("scope retirement purge complete: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return ScopeRetirementRecord{}, err
		}
		return ScopeRetirementRecord{}, ErrScopeRetirementLeaseLost
	}
	rec, err := scanScopeRetirementRow(rows)
	if err != nil {
		return ScopeRetirementRecord{}, fmt.Errorf("scope retirement purge complete scan: %w", err)
	}
	return rec, rows.Err()
}
