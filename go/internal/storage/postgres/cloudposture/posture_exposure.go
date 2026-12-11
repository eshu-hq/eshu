// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudposture

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// postureExposureLockNamespace keys the advisory lock that serializes every
// exposure projection for one (account_id, region). It is deliberately
// distinct from the per-scope posture write lock. Posture writes take it too,
// after their scope lock (see lockPostureExposurePairs), so the two writers
// never interleave row locks on the same rows.
const postureExposureLockNamespace = "cloud_vulnerability_posture_exposure"

// postureExposureResolveTimeout bounds the external graph resolve call while
// ReconcileExposure holds a Postgres transaction and the per-(account, region)
// advisory lock, preventing a stalled graph backend from pinning a pooled
// connection and blocking posture writes indefinitely.
var postureExposureResolveTimeout = 2 * time.Minute

const (
	selectPostureScopeExposurePairsSQL = `
SELECT DISTINCT account_id, region
FROM cloud_vulnerability_posture_current
WHERE scope_id = $1`

	selectPostureExposureKeysSQL = `
SELECT DISTINCT resource_type, resource_id, resource_arn
FROM cloud_vulnerability_posture_current
WHERE account_id = $1
  AND region = $2
ORDER BY resource_type, resource_id, resource_arn`

	updatePostureExposureSQL = `
WITH input AS (
    SELECT *
    FROM UNNEST($3::text[], $4::text[], $5::text[], $6::text[], $7::text[])
        AS u(resource_type, resource_id, resource_arn, exposure_tier, open_internet_ports_json)
), desired AS (
    SELECT i.resource_type, i.resource_id, i.resource_arn, i.exposure_tier,
        COALESCE(ARRAY(SELECT (jsonb_array_elements_text(i.open_internet_ports_json::jsonb))::integer), '{}'::integer[]) AS open_internet_ports
    FROM input AS i
), locked AS (
    SELECT t.scope_id, t.provider, t.source_service, t.resource_type, t.resource_id,
        d.exposure_tier, d.open_internet_ports
    FROM cloud_vulnerability_posture_current AS t
    JOIN desired AS d
      ON t.resource_type = d.resource_type
     AND t.resource_id = d.resource_id
     AND t.resource_arn = d.resource_arn
    WHERE t.account_id = $1
      AND t.region = $2
      AND (t.exposure_tier IS DISTINCT FROM d.exposure_tier
           OR t.open_internet_ports IS DISTINCT FROM d.open_internet_ports)
    ORDER BY t.scope_id, t.provider, t.source_service, t.resource_type, t.resource_id
    FOR UPDATE OF t
)
UPDATE cloud_vulnerability_posture_current AS t
SET exposure_tier = l.exposure_tier,
    open_internet_ports = l.open_internet_ports,
    updated_at = NOW()
FROM locked AS l
WHERE t.scope_id = l.scope_id
  AND t.provider = l.provider
  AND t.source_service = l.source_service
  AND t.account_id = $1
  AND t.region = $2
  AND t.resource_type = l.resource_type
  AND t.resource_id = l.resource_id`
)

// ExposureResourceKey identifies the cloud resource behind one or more
// cloud_vulnerability_posture_current rows inside one (account_id, region).
// Rows from different scopes or source services that name the same resource
// share one key.
type ExposureResourceKey struct {
	ResourceType string
	ResourceID   string
	ResourceARN  string
}

// ResourceExposure is the canonical exposure classification an
// [ExposureResolver] returns for one resource. An empty ExposureTier means no
// verified exposure evidence (unclassified); it is never defaulted to a
// private tier.
type ResourceExposure struct {
	ExposureTier      string
	OpenInternetPorts []int32
}

// ExposureResolver resolves canonical exposure for the given resource keys of
// one account. Keys absent from the returned map are unresolved and project as
// unclassified (exposure_tier "", open_internet_ports {}). An error aborts the
// reconcile without writing anything.
type ExposureResolver func(ctx context.Context, accountID string, keys []ExposureResourceKey) (map[ExposureResourceKey]ResourceExposure, error)

// ExposureReconcileResult reports one [PostureStore.ReconcileExposure] pass.
type ExposureReconcileResult struct {
	// Candidates is the number of distinct posture resource keys read.
	Candidates int
	// Classified is the number of candidates resolved to a non-empty tier.
	Classified int
	// Updated is the number of posture rows whose exposure columns changed.
	Updated int64
}

// ReconcileExposure projects canonical exposure into the exposure_tier and
// open_internet_ports columns of every cloud_vulnerability_posture_current row
// in (accountID, region), across all scopes and source services. It never
// inserts or deletes posture rows and never touches posture-owned columns or
// the posture fencing columns.
//
// The pass runs in one transaction under an advisory lock keyed by
// (account_id, region), and calls resolve while holding that lock. Two
// reconciles for the same account and region therefore read the canonical
// source and write in the same order, so a later reconcile always lands last
// and a stale read can never overwrite a fresher one. Rows whose resolved
// value already matches are left untouched, and changed rows are locked in
// primary-key order.
func (s *PostureStore) ReconcileExposure(ctx context.Context, accountID, region string, resolve ExposureResolver) (ExposureReconcileResult, error) {
	if s == nil || s.DB == nil {
		return ExposureReconcileResult{}, fmt.Errorf("posture store database is required")
	}
	accountID = strings.TrimSpace(accountID)
	region = strings.TrimSpace(region)
	if accountID == "" || region == "" {
		return ExposureReconcileResult{}, fmt.Errorf("posture exposure reconcile requires account_id and region")
	}
	if resolve == nil {
		return ExposureReconcileResult{}, fmt.Errorf("posture exposure reconcile requires a resolver")
	}
	beginner, ok := s.DB.(db.Beginner)
	if !ok {
		return ExposureReconcileResult{}, ErrTransactionRequired
	}
	txCtx := db.WithQuerySummary(ctx, "cloud_vulnerability_posture.reconcile_exposure")
	tx, err := beginner.Begin(txCtx)
	if err != nil {
		return ExposureReconcileResult{}, fmt.Errorf("begin cloud_vulnerability_posture_current exposure transaction: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	lockKey := postureExposureLockNamespace + "|" + accountID + "|" + region
	if _, err := tx.ExecContext(txCtx, lockScopeSQL, lockKey); err != nil {
		return ExposureReconcileResult{}, fmt.Errorf("lock cloud_vulnerability_posture_current exposure for account %q region %q: %w", accountID, region, err)
	}
	keys, err := selectPostureExposureKeys(txCtx, tx, accountID, region)
	if err != nil {
		return ExposureReconcileResult{}, err
	}
	result := ExposureReconcileResult{Candidates: len(keys)}
	if len(keys) == 0 {
		if err := tx.Commit(); err != nil {
			return ExposureReconcileResult{}, fmt.Errorf("commit cloud_vulnerability_posture_current exposure transaction: %w", err)
		}
		committed = true
		return result, nil
	}

	resolveCtx, cancelResolve := context.WithTimeout(txCtx, postureExposureResolveTimeout)
	resolved, err := resolve(resolveCtx, accountID, keys)
	cancelResolve()
	if err != nil {
		return ExposureReconcileResult{}, fmt.Errorf("resolve canonical exposure for account %q region %q: %w", accountID, region, err)
	}
	for start := 0; start < len(keys); start += upsertBatchSize {
		end := min(start+upsertBatchSize, len(keys))
		batch := keys[start:end]
		types := make([]string, len(batch))
		ids := make([]string, len(batch))
		arns := make([]string, len(batch))
		tiers := make([]string, len(batch))
		ports := make([]string, len(batch))
		for i, k := range batch {
			exp := resolved[k]
			tier := strings.TrimSpace(exp.ExposureTier)
			if tier != "" {
				result.Classified++
			}
			types[i], ids[i], arns[i] = k.ResourceType, k.ResourceID, k.ResourceARN
			tiers[i] = tier
			ports[i] = marshalInt32SliceJSON(normalizeExposurePorts(exp.OpenInternetPorts))
		}
		res, err := tx.ExecContext(txCtx, updatePostureExposureSQL,
			accountID, region,
			array.StringArray(types), array.StringArray(ids), array.StringArray(arns),
			array.StringArray(tiers), array.StringArray(ports),
		)
		if err != nil {
			return ExposureReconcileResult{}, fmt.Errorf("update cloud_vulnerability_posture_current exposure batch (%d keys): %w", len(batch), err)
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return ExposureReconcileResult{}, fmt.Errorf("read cloud_vulnerability_posture_current exposure update row count: %w", err)
		}
		result.Updated += affected
	}
	if err := tx.Commit(); err != nil {
		return ExposureReconcileResult{}, fmt.Errorf("commit cloud_vulnerability_posture_current exposure transaction: %w", err)
	}
	committed = true
	return result, nil
}

// lockPostureExposurePairs takes the exposure advisory lock for every
// (account_id, region) a posture write can touch: the pairs of its incoming
// rows and of the scope's existing rows (which the complete-generation prune
// may delete). Locks are taken in sorted order after the per-scope posture
// lock. ReconcileExposure takes only one exposure lock and never the scope
// lock, so the order is acyclic, and a posture write and a reconcile for the
// same pair never interleave row locks (the conflict-update and prune-delete
// lock order differs from the reconcile's primary-key order, which deadlocked
// with 40P01 before this lock existed).
func lockPostureExposurePairs(ctx context.Context, tx db.Transaction, scopeID string, rows []PostureRow) error {
	pairs := make(map[[2]string]struct{}, 1)
	for _, r := range rows {
		pairs[[2]string{r.AccountID, r.Region}] = struct{}{}
	}
	existing, err := tx.QueryContext(ctx, selectPostureScopeExposurePairsSQL, scopeID)
	if err != nil {
		return fmt.Errorf("select cloud_vulnerability_posture_current exposure pairs for scope %q: %w", scopeID, err)
	}
	for existing.Next() {
		var pair [2]string
		if err := existing.Scan(&pair[0], &pair[1]); err != nil {
			_ = existing.Close()
			return fmt.Errorf("scan cloud_vulnerability_posture_current exposure pair: %w", err)
		}
		pairs[pair] = struct{}{}
	}
	if err := existing.Err(); err != nil {
		_ = existing.Close()
		return fmt.Errorf("iterate cloud_vulnerability_posture_current exposure pairs: %w", err)
	}
	_ = existing.Close()

	sorted := make([][2]string, 0, len(pairs))
	for pair := range pairs {
		sorted = append(sorted, pair)
	}
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i][0] != sorted[j][0] {
			return sorted[i][0] < sorted[j][0]
		}
		return sorted[i][1] < sorted[j][1]
	})
	for _, pair := range sorted {
		key := postureExposureLockNamespace + "|" + pair[0] + "|" + pair[1]
		if _, err := tx.ExecContext(ctx, lockScopeSQL, key); err != nil {
			return fmt.Errorf("lock cloud_vulnerability_posture_current exposure for account %q region %q: %w", pair[0], pair[1], err)
		}
	}
	return nil
}

func selectPostureExposureKeys(ctx context.Context, tx db.Transaction, accountID, region string) ([]ExposureResourceKey, error) {
	rows, err := tx.QueryContext(ctx, selectPostureExposureKeysSQL, accountID, region)
	if err != nil {
		return nil, fmt.Errorf("select cloud_vulnerability_posture_current exposure keys: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var keys []ExposureResourceKey
	for rows.Next() {
		var k ExposureResourceKey
		if err := rows.Scan(&k.ResourceType, &k.ResourceID, &k.ResourceARN); err != nil {
			return nil, fmt.Errorf("scan cloud_vulnerability_posture_current exposure key: %w", err)
		}
		keys = append(keys, k)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate cloud_vulnerability_posture_current exposure keys: %w", err)
	}
	return keys, nil
}

// normalizeExposurePorts returns a non-nil sorted, deduplicated slice of valid
// ports in [1, 65535].
func normalizeExposurePorts(ports []int32) []int32 {
	out := make([]int32, 0, len(ports))
	seen := make(map[int32]struct{}, len(ports))
	for _, p := range ports {
		if p < 1 || p > 65535 {
			continue
		}
		if _, dup := seen[p]; dup {
			continue
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}
