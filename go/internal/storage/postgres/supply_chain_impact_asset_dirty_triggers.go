// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// sqlPrefixMatch renders a literal ASCII prefix comparison without SQL LIKE
// wildcards (so '_' in oci_registry, package_registry, and security_alert is
// matched literally, mirroring Go strings.HasPrefix).
func sqlPrefixMatch(expr, prefix string) string {
	return fmt.Sprintf("LEFT(%s, %d) = '%s'", expr, len(prefix), prefix)
}

// supplyChainImpactOwnerScopeIDExpr renders the deterministic SQL expression
// deriving owner_scope_id for both supply_chain_impact_finding_supports and
// supply_chain_impact_canonical_winners (#11943 Stage 1).
//
// Asset scopes attribute to themselves; vuln-intel:// rows resolve
// unambiguously to git-repository-scope:<repository_id> when repository_id is
// non-empty; unresolved legacy vuln-intel:// rows and non-asset scopes keep ”
// so zero cross-tenant leakage occurs. BTRIM + literal LEFT(...) prefix checks
// mirror Go ResolveAssetOwnerScopeID identically.
func supplyChainImpactOwnerScopeIDExpr(scopeExpr, repoExpr string) string {
	s := "BTRIM(" + scopeExpr + ")"
	r := "BTRIM(" + repoExpr + ")"
	return `CASE` +
		` WHEN ` + sqlPrefixMatch(s, scope.GitRepositoryScopePrefix) +
		` OR ` + sqlPrefixMatch(s, "sbom://") +
		` OR ` + sqlPrefixMatch(s, "sbom_attestation:") +
		` OR ` + sqlPrefixMatch(s, "sbom-attestation:") +
		` OR ` + sqlPrefixMatch(s, "oci_registry") +
		` OR ` + sqlPrefixMatch(s, "oci-registry") +
		` OR ` + sqlPrefixMatch(s, "oci://") +
		` OR ` + sqlPrefixMatch(s, "package_registry") +
		` OR ` + sqlPrefixMatch(s, "package-registry") +
		` OR ` + sqlPrefixMatch(s, "security_alert") +
		` OR ` + sqlPrefixMatch(s, "security-alert") +
		` OR ` + sqlPrefixMatch(s, "scanner-worker:") +
		` OR ` + sqlPrefixMatch(s, "scanner_worker:") +
		` OR ` + sqlPrefixMatch(s, "aws-ssm://") +
		` OR (` + sqlPrefixMatch(s, "image:") + ` AND LEFT(` + s + `, 16) <> 'image://derived/')` +
		` THEN ` + s +
		` WHEN ` + sqlPrefixMatch(s, "vuln-intel://") + ` AND ` + r + ` <> ''` +
		` THEN CASE WHEN ` + sqlPrefixMatch(r, scope.GitRepositoryScopePrefix) + ` THEN ` + r + ` ELSE '` + scope.GitRepositoryScopePrefix + `' || ` + r + ` END` +
		` ELSE '' END`
}

const (
	// enqueueAssetDirtyTriggersSQL coalesces bursts of triggers into one row per
	// asset_scope_id. Input arrays are deduplicated and sorted by asset_scope_id
	// ASC in Go and ordered again in SQL so concurrent writers always acquire row
	// locks in one canonical order (zero deadlocks). Every conflict strictly
	// increments dirty_version and coalesced_count so CAS completion never drops
	// an intervening wake.
	enqueueAssetDirtyTriggersSQL = `
INSERT INTO supply_chain_impact_asset_dirty_triggers (
    asset_scope_id,
    dirty_version,
    trigger_reason,
    source_scope_id,
    enqueued_at,
    updated_at,
    coalesced_count
)
SELECT
    t.asset_scope_id,
    t.batch_count,
    t.trigger_reason,
    t.source_scope_id,
    NOW(),
    NOW(),
    t.batch_count
FROM unnest($1::text[], $2::text[], $3::text[], $4::text[]::bigint[])
    AS t(asset_scope_id, trigger_reason, source_scope_id, batch_count)
ORDER BY asset_scope_id ASC
ON CONFLICT (asset_scope_id) DO UPDATE SET
    dirty_version   = supply_chain_impact_asset_dirty_triggers.dirty_version + EXCLUDED.dirty_version,
    coalesced_count = supply_chain_impact_asset_dirty_triggers.coalesced_count + EXCLUDED.coalesced_count,
    trigger_reason  = CASE
        WHEN supply_chain_impact_asset_dirty_triggers.trigger_reason = '` + supplychaincore.TriggerReasonStage2B1Backfill + `'
             OR EXCLUDED.trigger_reason = '` + supplychaincore.TriggerReasonStage2B1Backfill + `'
        THEN '` + supplychaincore.TriggerReasonStage2B1Backfill + `'
        WHEN EXCLUDED.trigger_reason <> '' THEN EXCLUDED.trigger_reason
        ELSE supply_chain_impact_asset_dirty_triggers.trigger_reason
    END,
    source_scope_id = CASE WHEN EXCLUDED.source_scope_id <> '' THEN EXCLUDED.source_scope_id ELSE supply_chain_impact_asset_dirty_triggers.source_scope_id END,
    updated_at      = NOW()
RETURNING asset_scope_id, (xmax = 0) AS inserted`

	// listAssetDirtyTriggersSQL drains the coalesced dirty-trigger queue oldest-first
	// using supply_chain_impact_asset_dirty_triggers_updated_idx.
	listAssetDirtyTriggersSQL = `
SELECT
    asset_scope_id,
    dirty_version,
    trigger_reason,
    source_scope_id,
    enqueued_at,
    updated_at,
    coalesced_count
FROM supply_chain_impact_asset_dirty_triggers
ORDER BY updated_at ASC, asset_scope_id ASC
LIMIT $1`

	// completeAssetDirtyTriggerCASSQL deletes a dirty-trigger row only when its
	// dirty_version still equals the version observed before evaluation. If a
	// concurrent vuln-intel:// update bumped dirty_version mid-evaluation, 0 rows
	// are deleted and the row survives for the next pass.
	completeAssetDirtyTriggerCASSQL = `
DELETE FROM supply_chain_impact_asset_dirty_triggers
WHERE asset_scope_id = $1
  AND dirty_version = $2`

	// completeClaimedAssetDirtyTriggerCASSQL deletes a claimed dirty-trigger row
	// only when both its dirty_version and claim_owner still match the worker's
	// lease. Fencing on claim_owner prevents an expired worker's late delete from
	// clobbering either a takeover worker's lease or a freshly reinserted
	// dirty_version=1 row (claim_owner IS NULL).
	completeClaimedAssetDirtyTriggerCASSQL = `
DELETE FROM supply_chain_impact_asset_dirty_triggers
WHERE asset_scope_id = $1
  AND dirty_version = $2
  AND claim_owner = $3`

	countAssetDirtyTriggersSQL = `
SELECT count(*) FROM supply_chain_impact_asset_dirty_triggers`
)

// SupplyChainImpactAssetDirtyTriggerStore maintains the coalesced per-asset
// dirty-trigger queue (#11943 Stage 1) with CAS dirty_version completion.
type SupplyChainImpactAssetDirtyTriggerStore struct {
	DB          db.Queryer
	Instruments *telemetry.Instruments
}

var _ supplychaincore.SupplyChainImpactAssetDirtyTriggerEnqueuer = SupplyChainImpactAssetDirtyTriggerStore{}

// NewSupplyChainImpactAssetDirtyTriggerStore wraps database for coalesced asset
// dirty-trigger persistence.
func NewSupplyChainImpactAssetDirtyTriggerStore(database db.Queryer) SupplyChainImpactAssetDirtyTriggerStore {
	return SupplyChainImpactAssetDirtyTriggerStore{DB: database}
}

// WithInstruments wires OTel metrics for enqueue, CAS completion, and backlog
// depth observation. It leaves the receiver unchanged.
func (s SupplyChainImpactAssetDirtyTriggerStore) WithInstruments(inst *telemetry.Instruments) SupplyChainImpactAssetDirtyTriggerStore {
	s.Instruments = inst
	return s
}

// EnqueueAssetDirtyTriggers coalesces triggers into
// supply_chain_impact_asset_dirty_triggers using sorted asset_scope_id lock
// ordering and records enqueued/coalesced OTel counters.
func (s SupplyChainImpactAssetDirtyTriggerStore) EnqueueAssetDirtyTriggers(
	ctx context.Context,
	triggers []supplychaincore.AssetDirtyTrigger,
) (inserted, coalesced int64, err error) {
	inserted, coalesced, err = EnqueueAssetDirtyTriggers(ctx, s.DB, triggers)
	if err != nil {
		s.Instruments.RecordSupplyChainImpactAssetDirtyTriggersEnqueued(
			ctx, telemetry.SupplyChainImpactAssetDirtyTriggerOutcomeError, 1,
		)
		return 0, 0, err
	}
	s.Instruments.RecordSupplyChainImpactAssetDirtyTriggersEnqueued(
		ctx, telemetry.SupplyChainImpactAssetDirtyTriggerOutcomeInserted, inserted,
	)
	s.Instruments.RecordSupplyChainImpactAssetDirtyTriggersEnqueued(
		ctx, telemetry.SupplyChainImpactAssetDirtyTriggerOutcomeCoalesced, coalesced,
	)
	return inserted, coalesced, nil
}

// ListAssetDirtyTriggers returns up to limit pending coalesced dirty triggers
// ordered oldest-first by (updated_at ASC, asset_scope_id ASC).
func (s SupplyChainImpactAssetDirtyTriggerStore) ListAssetDirtyTriggers(
	ctx context.Context,
	limit int,
) ([]supplychaincore.AssetDirtyTriggerRow, error) {
	return ListAssetDirtyTriggers(ctx, s.DB, limit)
}

func (s SupplyChainImpactAssetDirtyTriggerStore) recordCompleteOutcome(ctx context.Context, deleted, recordMissAsRequeued bool, err error) (bool, error) {
	if err != nil {
		s.Instruments.RecordSupplyChainImpactAssetDirtyTriggersCompleted(
			ctx, telemetry.SupplyChainImpactAssetDirtyTriggerCompleteOutcomeError, 1,
		)
		return false, err
	}
	if deleted {
		s.Instruments.RecordSupplyChainImpactAssetDirtyTriggersCompleted(
			ctx, telemetry.SupplyChainImpactAssetDirtyTriggerCompleteOutcomeCompleted, 1,
		)
	} else if recordMissAsRequeued {
		s.Instruments.RecordSupplyChainImpactAssetDirtyTriggersCompleted(
			ctx, telemetry.SupplyChainImpactAssetDirtyTriggerCompleteOutcomeRequeued, 1,
		)
	}
	return deleted, nil
}

// CompleteAssetDirtyTrigger deletes assetScopeID only if its dirty_version
// matches observedVersion, returning deleted=false when a concurrent enqueue
// bumped dirty_version mid-evaluation.
func (s SupplyChainImpactAssetDirtyTriggerStore) CompleteAssetDirtyTrigger(
	ctx context.Context,
	assetScopeID string,
	observedVersion int64,
) (bool, error) {
	deleted, err := CompleteAssetDirtyTrigger(ctx, s.DB, assetScopeID, observedVersion)
	return s.recordCompleteOutcome(ctx, deleted, true, err)
}

// CompleteClaimedAssetDirtyTrigger deletes assetScopeID only when both its
// dirty_version and claim_owner still match, returning deleted=false without
// recording requeued on a CAS miss so the caller can distinguish a genuine
// dirty_version bump (ReleaseAssetDirtyTriggerClaim == true -> outcome="requeued")
// from a stolen/expired lease (ReleaseAssetDirtyTriggerClaim == false -> outcome="lease_lost").
func (s SupplyChainImpactAssetDirtyTriggerStore) CompleteClaimedAssetDirtyTrigger(
	ctx context.Context,
	assetScopeID, claimOwner string,
	observedVersion int64,
) (bool, error) {
	deleted, err := CompleteClaimedAssetDirtyTrigger(ctx, s.DB, assetScopeID, claimOwner, observedVersion)
	return s.recordCompleteOutcome(ctx, deleted, false, err)
}

// ObserveAssetDirtyTriggerBacklogDepth reads the pending row count and records
// it on eshu_dp_supply_chain_impact_asset_dirty_triggers_backlog_depth.
func (s SupplyChainImpactAssetDirtyTriggerStore) ObserveAssetDirtyTriggerBacklogDepth(
	ctx context.Context,
) (int64, error) {
	depth, err := CountAssetDirtyTriggers(ctx, s.DB)
	if err != nil {
		return 0, err
	}
	s.Instruments.RecordSupplyChainImpactAssetDirtyTriggersBacklogDepth(ctx, depth)
	return depth, nil
}

type foldedAssetDirtyTrigger struct {
	assetScopeID  string
	triggerReason string
	sourceScopeID string
	batchCount    int64
}

func foldAndSortAssetDirtyTriggers(triggers []supplychaincore.AssetDirtyTrigger) []foldedAssetDirtyTrigger {
	byScope := make(map[string]foldedAssetDirtyTrigger, len(triggers))
	for _, tr := range triggers {
		scope := strings.TrimSpace(tr.AssetScopeID)
		if scope == "" {
			continue
		}
		cur := byScope[scope]
		cur.assetScopeID = scope
		if reason := strings.TrimSpace(tr.TriggerReason); reason != "" && cur.triggerReason != supplychaincore.TriggerReasonStage2B1Backfill {
			cur.triggerReason = reason
		}
		if src := strings.TrimSpace(tr.SourceScopeID); src != "" {
			cur.sourceScopeID = src
		}
		cur.batchCount++
		byScope[scope] = cur
	}
	if len(byScope) == 0 {
		return nil
	}
	out := make([]foldedAssetDirtyTrigger, 0, len(byScope))
	for _, item := range byScope {
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].assetScopeID < out[j].assetScopeID
	})
	return out
}

// EnqueueAssetDirtyTriggers coalesces triggers into
// supply_chain_impact_asset_dirty_triggers using sorted asset_scope_id lock
// ordering so concurrent bursts never deadlock.
func EnqueueAssetDirtyTriggers(
	ctx context.Context,
	database db.Queryer,
	triggers []supplychaincore.AssetDirtyTrigger,
) (inserted, coalesced int64, err error) {
	if database == nil {
		return 0, 0, fmt.Errorf("asset dirty trigger database is required")
	}
	folded := foldAndSortAssetDirtyTriggers(triggers)
	if len(folded) == 0 {
		return 0, 0, nil
	}
	n := len(folded)
	scopes := make([]string, n)
	reasons := make([]string, n)
	sources := make([]string, n)
	counts := make([]string, n)
	countByScope := make(map[string]int64, n)
	for i, item := range folded {
		scopes[i] = item.assetScopeID
		reasons[i] = item.triggerReason
		sources[i] = item.sourceScopeID
		counts[i] = strconv.FormatInt(item.batchCount, 10)
		countByScope[item.assetScopeID] = item.batchCount
	}
	rows, err := database.QueryContext(
		ctx,
		enqueueAssetDirtyTriggersSQL,
		array.Of(scopes),
		array.Of(reasons),
		array.Of(sources),
		array.Of(counts),
	)
	if err != nil {
		return 0, 0, fmt.Errorf("enqueue supply chain impact asset dirty triggers: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var scopeID string
		var wasInserted bool
		if err := rows.Scan(&scopeID, &wasInserted); err != nil {
			return 0, 0, fmt.Errorf("scan enqueued supply chain impact asset dirty trigger: %w", err)
		}
		batchCount := countByScope[scopeID]
		if batchCount <= 0 {
			batchCount = 1
		}
		if wasInserted {
			inserted++
			if batchCount > 1 {
				coalesced += batchCount - 1
			}
		} else {
			coalesced += batchCount
		}
	}
	if err := rows.Err(); err != nil {
		return 0, 0, fmt.Errorf("enqueue supply chain impact asset dirty triggers: %w", err)
	}
	return inserted, coalesced, nil
}

// ListAssetDirtyTriggers returns up to limit pending coalesced dirty triggers
// ordered oldest-first by (updated_at ASC, asset_scope_id ASC).
func ListAssetDirtyTriggers(
	ctx context.Context,
	database db.Queryer,
	limit int,
) ([]supplychaincore.AssetDirtyTriggerRow, error) {
	if database == nil {
		return nil, fmt.Errorf("asset dirty trigger database is required")
	}
	if limit <= 0 {
		return nil, nil
	}
	rows, err := database.QueryContext(ctx, listAssetDirtyTriggersSQL, limit)
	if err != nil {
		return nil, fmt.Errorf("list supply chain impact asset dirty triggers: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []supplychaincore.AssetDirtyTriggerRow
	for rows.Next() {
		var row supplychaincore.AssetDirtyTriggerRow
		if err := rows.Scan(
			&row.AssetScopeID,
			&row.DirtyVersion,
			&row.TriggerReason,
			&row.SourceScopeID,
			&row.EnqueuedAt,
			&row.UpdatedAt,
			&row.CoalescedCount,
		); err != nil {
			return nil, fmt.Errorf("scan supply chain impact asset dirty trigger: %w", err)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list supply chain impact asset dirty triggers: %w", err)
	}
	return out, nil
}

// CompleteAssetDirtyTrigger deletes the dirty trigger for assetScopeID only if
// its dirty_version still equals observedVersion (CAS delete).
func CompleteAssetDirtyTrigger(
	ctx context.Context,
	database db.Queryer,
	assetScopeID string,
	observedVersion int64,
) (bool, error) {
	if database == nil {
		return false, fmt.Errorf("asset dirty trigger database is required")
	}
	scope := strings.TrimSpace(assetScopeID)
	if scope == "" {
		return false, fmt.Errorf("asset_scope_id is required")
	}
	if observedVersion <= 0 {
		return false, fmt.Errorf("observedVersion must be positive, got %d", observedVersion)
	}
	execer, ok := database.(db.Executor)
	if !ok {
		return false, fmt.Errorf("asset dirty trigger database does not support ExecContext")
	}
	res, err := execer.ExecContext(ctx, completeAssetDirtyTriggerCASSQL, scope, observedVersion)
	if err != nil {
		return false, fmt.Errorf("complete supply chain impact asset dirty trigger: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("count completed supply chain impact asset dirty trigger: %w", err)
	}
	return affected > 0, nil
}

// CompleteClaimedAssetDirtyTrigger deletes the dirty trigger for assetScopeID
// only when both dirty_version == observedVersion and claim_owner == claimOwner.
func CompleteClaimedAssetDirtyTrigger(
	ctx context.Context,
	database db.Queryer,
	assetScopeID, claimOwner string,
	observedVersion int64,
) (bool, error) {
	if database == nil {
		return false, fmt.Errorf("asset dirty trigger database is required")
	}
	scope := strings.TrimSpace(assetScopeID)
	owner := strings.TrimSpace(claimOwner)
	if scope == "" || owner == "" {
		return false, fmt.Errorf("asset_scope_id and claim_owner are required")
	}
	if observedVersion <= 0 {
		return false, fmt.Errorf("observedVersion must be positive, got %d", observedVersion)
	}
	execer, ok := database.(db.Executor)
	if !ok {
		return false, fmt.Errorf("asset dirty trigger database does not support ExecContext")
	}
	res, err := execer.ExecContext(ctx, completeClaimedAssetDirtyTriggerCASSQL, scope, observedVersion, owner)
	if err != nil {
		return false, fmt.Errorf("complete claimed supply chain impact asset dirty trigger: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("count completed claimed supply chain impact asset dirty trigger: %w", err)
	}
	return affected > 0, nil
}

// CountAssetDirtyTriggers returns the number of pending rows in
// supply_chain_impact_asset_dirty_triggers.
func CountAssetDirtyTriggers(ctx context.Context, database db.Queryer) (int64, error) {
	if database == nil {
		return 0, fmt.Errorf("asset dirty trigger database is required")
	}
	rows, err := database.QueryContext(ctx, countAssetDirtyTriggersSQL)
	if err != nil {
		return 0, fmt.Errorf("count supply chain impact asset dirty triggers: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var count int64
	if rows.Next() {
		if err := rows.Scan(&count); err != nil {
			return 0, fmt.Errorf("scan asset dirty triggers count: %w", err)
		}
	}
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("count supply chain impact asset dirty triggers: %w", err)
	}
	return count, nil
}
