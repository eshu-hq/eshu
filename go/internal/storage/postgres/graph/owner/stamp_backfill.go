// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownerstore

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// CloudResourceStampBackfillKey names the graph_node_owner_backfill_state
// marker for the #12438 winning_row liveness stamps. Readers use the stamped
// summary query only once this marker exists; a future stamp shape change
// needs a new key so populated installs re-run the backfill before readers
// trust the new keys. Exported because the query package checks the marker on
// its read-only connection and the reducer maintenance runner records it.
const CloudResourceStampBackfillKey = "cloud_resource_owner_stamps:v1"

// cloudResourceStampPageSize bounds one backfill page. 43k owner rows on the
// measured live install are ~87 pages; each page is one keyset read plus one
// primary-key fact join update, so a pass never holds a long transaction or
// rewrites the ledger in a single statement.
const cloudResourceStampPageSize = 500

const cloudResourceStampBackfillCompleteSQL = `
SELECT EXISTS(
    SELECT 1
    FROM graph_node_owner_backfill_state
    WHERE backfill_key = $1
)`

const cloudResourceStampPageSQL = `
SELECT uid
FROM graph_node_owner
WHERE uid > $1
  AND winning_row->>'resource_type' IS NOT NULL
ORDER BY uid
LIMIT $2`

// cloudResourceStampRepairPageSQL pages only rows still missing stamps. A
// marker-present (repair) pass uses it so the periodic repair loop joins
// fact_records only for rows the stamp update could actually change; the
// predicate matches the update's own skip predicate exactly. The first
// (marker-absent) pass keeps the full CloudResource walk above, because
// its Pages count is the coverage evidence behind recording the marker.
const cloudResourceStampRepairPageSQL = `
SELECT uid
FROM graph_node_owner
WHERE uid > $1
  AND winning_row->>'resource_type' IS NOT NULL
  AND winning_row->>'generation_id' IS NULL
ORDER BY uid
LIMIT $2`

// cloudResourceStampUpdateSQL merges the four #12438 stamps into winning_row
// from the winning fact itself (fact_records primary-key join on the row's
// own source_fact_id, evaluated against the row version being updated, so a
// concurrent reducer upsert can never leave stamps describing a different
// contributor). The scope and generation values are trimmed with the same
// ASCII whitespace set the Go stamp writer trims (strings.TrimSpace in
// payloadcore.StampOwnerLiveness, matching the #12427 scope stamp), so both
// stamp producers write identical stamps for the same winning fact. Rows
// already carrying a generation stamp (written by a current row builder)
// are skipped, which makes every page idempotent. A row whose winning fact
// no longer exists keeps no stamps and stays uncounted by the stamped
// summary join, matching the pre-#12438 fact join.
const cloudResourceStampUpdateSQL = `
UPDATE graph_node_owner AS owner
SET winning_row = owner.winning_row || jsonb_build_object(
        'scope_id', btrim(fact.scope_id, E' \t\n\v\f\r'),
        'generation_id', btrim(fact.generation_id, E' \t\n\v\f\r'),
        'source_is_tombstone', fact.is_tombstone,
        'source_payload_appsync_key',
            COALESCE(fact.payload->>'resource_type' = 'aws_appsync_api_key'
             OR fact.payload->>'data_type' = 'aws_appsync_api_key', FALSE)
    ),
    updated_at = $2
FROM fact_records AS fact
WHERE owner.uid = ANY($1::text[])
  AND fact.domain_family = 'cloud_infra'
  AND fact.fact_id = owner.winning_row->>'source_fact_id'
  AND owner.winning_row->>'generation_id' IS NULL`

const cloudResourceStampMarkSQL = `
INSERT INTO graph_node_owner_backfill_state (backfill_key, completed_at)
VALUES ($1, $2)
ON CONFLICT (backfill_key) DO NOTHING`

// CloudResourceStampBackfillComplete reports whether the #12438 stamp
// backfill marker exists. It is a primary-key lookup, cheap enough for the
// summary reader to check on every request.
func CloudResourceStampBackfillComplete(ctx context.Context, queryer db.Queryer) (bool, error) {
	if queryer == nil {
		return false, fmt.Errorf("cloud resource stamp backfill queryer is required")
	}
	rows, err := queryer.QueryContext(ctx, cloudResourceStampBackfillCompleteSQL, CloudResourceStampBackfillKey)
	if err != nil {
		return false, fmt.Errorf("check cloud resource stamp backfill completion: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return false, rows.Err()
	}
	var complete bool
	if err := rows.Scan(&complete); err != nil {
		return false, fmt.Errorf("scan cloud resource stamp backfill completion: %w", err)
	}
	return complete, nil
}

// CloudResourceStampBackfillResult reports what one Run did.
type CloudResourceStampBackfillResult struct {
	// AlreadyComplete is true when the marker existed before Run started.
	AlreadyComplete bool
	// RowsStamped counts owner rows whose winning_row gained stamps.
	RowsStamped int64
	// Pages counts keyset pages scanned, including the final short page.
	Pages int
	// Duration is the wall time of the pass.
	Duration time.Duration
}

// CloudResourceStampBackfiller stamps every pre-#12438 CloudResource owner
// row from its winning fact, then records CloudResourceStampBackfillKey. It
// mirrors inventory.Backfiller's run-until-marker shape: the reducer's
// maintenance lane hosts it, several processes may run it at once (every
// page update is idempotent and the marker insert is ON CONFLICT DO
// NOTHING), and a failure leaves no marker so the next Run resumes safely.
type CloudResourceStampBackfiller struct {
	// DB executes the page reads, stamp updates, and marker insert.
	DB db.ExecQueryer
	// Logger receives the completion summary; nil uses slog.Default().
	Logger *slog.Logger
	// Now supplies updated_at and the marker time; nil uses time.Now.
	Now func() time.Time
}

// Run stamps every unstamped CloudResource owner row in uid keyset pages and
// records the completion marker only after a full pass. A marker-present run
// pages only rows still missing stamps and skips the marker insert, so it
// self-heals winning rows written without stamps after the marker (old
// reducer replicas during rollout, the graph seed) or behind the cursor
// during the first pass. Rows written by current builders already carry
// stamps and are skipped by the update predicate, so re-running after the
// marker (or concurrently with live reducer writes) rewrites nothing else.
// The production runner repeats Run on its repair interval (see
// RunStampBackfillBackground), so post-marker repair lands at a later
// repair pass, not on the next reducer boot.
func (b CloudResourceStampBackfiller) Run(ctx context.Context) (CloudResourceStampBackfillResult, error) {
	if b.DB == nil {
		return CloudResourceStampBackfillResult{}, fmt.Errorf("cloud resource stamp backfill database is required")
	}
	started := time.Now()
	complete, err := CloudResourceStampBackfillComplete(ctx, b.DB)
	if err != nil {
		return CloudResourceStampBackfillResult{}, err
	}
	now := time.Now().UTC()
	if b.Now != nil {
		now = b.Now().UTC()
	}
	result := CloudResourceStampBackfillResult{AlreadyComplete: complete}
	afterUID := ""
	for {
		uids, err := b.pageUIDs(ctx, afterUID, complete)
		if err != nil {
			return CloudResourceStampBackfillResult{}, err
		}
		if len(uids) == 0 {
			break
		}
		stamped, err := b.stampPage(ctx, uids, now)
		if err != nil {
			return CloudResourceStampBackfillResult{}, err
		}
		result.Pages++
		result.RowsStamped += stamped
		afterUID = uids[len(uids)-1]
		if len(uids) < cloudResourceStampPageSize {
			break
		}
	}
	if !complete {
		if _, err := b.DB.ExecContext(ctx, cloudResourceStampMarkSQL, CloudResourceStampBackfillKey, now); err != nil {
			return CloudResourceStampBackfillResult{}, fmt.Errorf("mark cloud resource stamp backfill complete: %w", err)
		}
	}
	result.Duration = time.Since(started)
	logger := b.Logger
	if logger == nil {
		logger = slog.Default()
	}
	if complete {
		if result.RowsStamped > 0 {
			logger.InfoContext(ctx, "cloud resource owner stamp backfill repaired post-marker rows",
				"event_name", "cloud_resource_owner.stamp_backfill.post_marker_repair",
				"pages", result.Pages,
				"rows_stamped", result.RowsStamped,
				"duration_seconds", result.Duration.Seconds(),
			)
		}
		return result, nil
	}
	logger.InfoContext(ctx, "cloud resource owner stamp backfill complete",
		"event_name", "cloud_resource_owner.stamp_backfill",
		"pages", result.Pages,
		"rows_stamped", result.RowsStamped,
		"duration_seconds", result.Duration.Seconds(),
	)
	return result, nil
}

// pageUIDs reads one uid keyset page of CloudResource owner rows after
// afterUID (empty reads the first page). unstampedOnly (a marker-present
// repair pass) pages only rows still missing a generation stamp.
func (b CloudResourceStampBackfiller) pageUIDs(ctx context.Context, afterUID string, unstampedOnly bool) ([]string, error) {
	pageSQL := cloudResourceStampPageSQL
	if unstampedOnly {
		pageSQL = cloudResourceStampRepairPageSQL
	}
	rows, err := b.DB.QueryContext(ctx, pageSQL, afterUID, cloudResourceStampPageSize)
	if err != nil {
		return nil, fmt.Errorf("page cloud resource owner uids after %q: %w", afterUID, err)
	}
	defer func() { _ = rows.Close() }()
	uids := make([]string, 0, cloudResourceStampPageSize)
	for rows.Next() {
		var uid string
		if err := rows.Scan(&uid); err != nil {
			return nil, fmt.Errorf("scan cloud resource owner uid: %w", err)
		}
		uids = append(uids, uid)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate cloud resource owner uids: %w", err)
	}
	return uids, nil
}

// stampPage merges stamps into one page of owner rows from their winning
// facts and returns how many rows changed.
func (b CloudResourceStampBackfiller) stampPage(ctx context.Context, uids []string, now time.Time) (int64, error) {
	res, err := b.DB.ExecContext(ctx, cloudResourceStampUpdateSQL, uids, now)
	if err != nil {
		return 0, fmt.Errorf("stamp cloud resource owner page after %q: %w", uids[0], err)
	}
	stamped, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("count stamped cloud resource owner rows: %w", err)
	}
	return stamped, nil
}
