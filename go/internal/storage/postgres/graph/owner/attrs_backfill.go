// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownerstore

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	cloudinventory "github.com/eshu-hq/eshu/go/internal/contract/cloud/inventory"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	payloadstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/payload"
)

// CloudResourceAttributesBackfillKey names the graph_node_owner_backfill_state
// marker for the #12976 winning_row->'attributes' backfill. A future allowlist
// expansion that requires re-populating existing rows bumps this key version.
const CloudResourceAttributesBackfillKey = "cloud_resource_owner_attributes:v1"

// cloudResourceAttrsPageSize bounds one attributes backfill page so each pass
// runs short keyset reads and bounded batch updates without holding long locks.
const cloudResourceAttrsPageSize = 500

const cloudResourceAttrsBackfillCompleteSQL = `
SELECT EXISTS(
    SELECT 1
    FROM graph_node_owner_backfill_state
    WHERE backfill_key = $1
)`

// cloudResourceAttrsPageSQL pages CloudResource owner rows for resource types
// that have allowlisted attributes and do not yet carry winning_row->'attributes'.
const cloudResourceAttrsPageSQL = `
SELECT owner.uid,
       COALESCE(owner.winning_row->>'resource_type', ''),
       COALESCE(owner.winning_row->>'source_fact_id', ''),
       fact.payload->'attributes'
FROM graph_node_owner AS owner
JOIN fact_records AS fact
  ON fact.domain_family = 'cloud_infra'
 AND fact.fact_id = owner.winning_row->>'source_fact_id'
JOIN ingestion_scopes AS scope
  ON scope.scope_id = fact.scope_id
 AND scope.active_generation_id = fact.generation_id
JOIN scope_generations AS generation
  ON generation.scope_id = scope.scope_id
 AND generation.generation_id = fact.generation_id
 AND generation.status = 'active'
WHERE owner.uid > $1
  AND owner.winning_row->>'resource_type' = ANY($2::text[])
  AND NOT (owner.winning_row ? 'attributes')
  AND fact.is_tombstone = FALSE
  AND fact.fact_kind IN ('aws_resource', 'ec2_instance_posture', 's3_bucket_posture', 'rds_instance_posture')
  AND fact.payload ? 'attributes'
ORDER BY owner.uid
LIMIT $3`

// cloudResourceAttrsUpdateSQL merges strictly allowlisted attributes into
// winning_row for one page of owner rows, guarded by both the source_fact_id
// CAS and NOT (winning_row ? 'attributes') so concurrent reducer upserts and
// repeated backfill runs stay strictly idempotent.
const cloudResourceAttrsUpdateSQL = `
UPDATE graph_node_owner AS owner
SET winning_row = owner.winning_row || jsonb_build_object('attributes', batch.attrs),
    updated_at = $4
FROM unnest($1::text[], $2::text[], $3::jsonb[]) AS batch(uid, source_fact_id, attrs)
WHERE owner.uid = batch.uid
  AND owner.winning_row->>'source_fact_id' = batch.source_fact_id
  AND NOT (owner.winning_row ? 'attributes')`

const cloudResourceAttrsMarkSQL = `
INSERT INTO graph_node_owner_backfill_state (backfill_key, completed_at)
VALUES ($1, $2)
ON CONFLICT (backfill_key) DO NOTHING`

// CloudResourceAttributesBackfillComplete reports whether the #12976
// winning_row->'attributes' backfill completion marker exists.
func CloudResourceAttributesBackfillComplete(ctx context.Context, queryer db.Queryer) (bool, error) {
	if queryer == nil {
		return false, fmt.Errorf("cloud resource attributes backfill queryer is required")
	}
	rows, err := queryer.QueryContext(ctx, cloudResourceAttrsBackfillCompleteSQL, CloudResourceAttributesBackfillKey)
	if err != nil {
		return false, fmt.Errorf("check cloud resource attributes backfill completion: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return false, rows.Err()
	}
	var complete bool
	if err := rows.Scan(&complete); err != nil {
		return false, fmt.Errorf("scan cloud resource attributes backfill completion: %w", err)
	}
	return complete, nil
}

// CloudResourceAttributesBackfillResult reports what one attributes backfill Run did.
type CloudResourceAttributesBackfillResult struct {
	// AlreadyComplete is true when the marker existed before Run started.
	AlreadyComplete bool
	// RowsUpdated counts owner rows whose winning_row gained allowlisted attributes.
	RowsUpdated int64
	// Pages counts keyset pages scanned, including the final short page.
	Pages int
	// Duration is the wall time of the pass.
	Duration time.Duration
}

// CloudResourceAttributesBackfiller populates winning_row->'attributes' on
// existing graph_node_owner rows from active fact_records without re-ingestion.
// It uses cloudinventory.ExtractAllowlistedCloudResourceAttributes so secrets,
// tags, and environment variables are never persisted, following the
// run-until-marker + post-marker-repair pattern.
type CloudResourceAttributesBackfiller struct {
	// DB executes the page reads, attribute updates, and marker insert.
	DB db.ExecQueryer
	// Logger receives the completion summary; nil uses slog.Default().
	Logger *slog.Logger
	// Now supplies updated_at and the marker time; nil uses time.Now.
	Now func() time.Time
}

type attrsBackfillCandidate struct {
	uid          string
	resourceType string
	sourceFactID string
	rawAttrs     []byte
}

// Run backfills strictly non-secret allowlisted attributes onto existing
// CloudResource owner rows in uid keyset pages and records
// CloudResourceAttributesBackfillKey only after a full pass. A marker-present
// Run scans only rows still missing winning_row->'attributes' and skips the
// marker insert so post-marker rows written by older replicas self-heal.
func (b CloudResourceAttributesBackfiller) Run(ctx context.Context) (CloudResourceAttributesBackfillResult, error) {
	if b.DB == nil {
		return CloudResourceAttributesBackfillResult{}, fmt.Errorf("cloud resource attributes backfill database is required")
	}
	started := time.Now()
	complete, err := CloudResourceAttributesBackfillComplete(ctx, b.DB)
	if err != nil {
		return CloudResourceAttributesBackfillResult{}, err
	}
	now := time.Now().UTC()
	if b.Now != nil {
		now = b.Now().UTC()
	}
	result := CloudResourceAttributesBackfillResult{AlreadyComplete: complete}
	resourceTypes := cloudinventory.AllowlistedCloudResourceResourceTypes()
	afterUID := ""
	for {
		candidates, err := b.pageCandidates(ctx, afterUID, resourceTypes)
		if err != nil {
			return CloudResourceAttributesBackfillResult{}, err
		}
		if len(candidates) == 0 {
			break
		}
		updated, err := b.updatePage(ctx, candidates, now)
		if err != nil {
			return CloudResourceAttributesBackfillResult{}, err
		}
		result.Pages++
		result.RowsUpdated += updated
		afterUID = candidates[len(candidates)-1].uid
		if len(candidates) < cloudResourceAttrsPageSize {
			break
		}
	}
	if !complete {
		if _, err := b.DB.ExecContext(ctx, cloudResourceAttrsMarkSQL, CloudResourceAttributesBackfillKey, now); err != nil {
			return CloudResourceAttributesBackfillResult{}, fmt.Errorf("mark cloud resource attributes backfill complete: %w", err)
		}
	}
	result.Duration = time.Since(started)
	logger := b.Logger
	if logger == nil {
		logger = slog.Default()
	}
	if complete {
		if result.RowsUpdated > 0 {
			logger.InfoContext(ctx, "cloud resource owner attributes backfill repaired post-marker rows",
				"event_name", "cloud_resource_owner.attrs_backfill.post_marker_repair",
				"pages", result.Pages,
				"rows_updated", result.RowsUpdated,
				"duration_seconds", result.Duration.Seconds(),
			)
		}
		return result, nil
	}
	logger.InfoContext(ctx, "cloud resource owner attributes backfill complete",
		"event_name", "cloud_resource_owner.attrs_backfill",
		"pages", result.Pages,
		"rows_updated", result.RowsUpdated,
		"duration_seconds", result.Duration.Seconds(),
	)
	return result, nil
}

func (b CloudResourceAttributesBackfiller) pageCandidates(
	ctx context.Context,
	afterUID string,
	resourceTypes []string,
) ([]attrsBackfillCandidate, error) {
	rows, err := b.DB.QueryContext(ctx, cloudResourceAttrsPageSQL, afterUID, resourceTypes, cloudResourceAttrsPageSize)
	if err != nil {
		return nil, fmt.Errorf("page cloud resource owner attributes candidates after %q: %w", afterUID, err)
	}
	defer func() { _ = rows.Close() }()
	candidates := make([]attrsBackfillCandidate, 0, cloudResourceAttrsPageSize)
	for rows.Next() {
		var c attrsBackfillCandidate
		if err := rows.Scan(&c.uid, &c.resourceType, &c.sourceFactID, &c.rawAttrs); err != nil {
			return nil, fmt.Errorf("scan cloud resource owner attributes candidate: %w", err)
		}
		candidates = append(candidates, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate cloud resource owner attributes candidates: %w", err)
	}
	return candidates, nil
}

func (b CloudResourceAttributesBackfiller) updatePage(
	ctx context.Context,
	candidates []attrsBackfillCandidate,
	now time.Time,
) (int64, error) {
	uids := make([]string, 0, len(candidates))
	sourceFactIDs := make([]string, 0, len(candidates))
	encodedAttrs := make([]string, 0, len(candidates))
	for _, c := range candidates {
		if len(c.rawAttrs) == 0 || strings.TrimSpace(c.uid) == "" || strings.TrimSpace(c.sourceFactID) == "" {
			continue
		}
		raw, err := payloadstore.UnmarshalFactPayload(c.rawAttrs)
		if err != nil {
			continue
		}
		allowlisted := cloudinventory.ExtractAllowlistedCloudResourceAttributes(c.resourceType, raw)
		if len(allowlisted) == 0 {
			continue
		}
		encoded, err := encodeAllowlistedAttrs(c.uid, allowlisted, json.Marshal)
		if err != nil {
			return 0, err
		}
		uids = append(uids, c.uid)
		sourceFactIDs = append(sourceFactIDs, c.sourceFactID)
		encodedAttrs = append(encodedAttrs, encoded)
	}
	if len(uids) == 0 {
		return 0, nil
	}
	res, err := b.DB.ExecContext(ctx, cloudResourceAttrsUpdateSQL, uids, sourceFactIDs, encodedAttrs, now)
	if err != nil {
		return 0, fmt.Errorf("update cloud resource owner attributes page after %q: %w", uids[0], err)
	}
	updated, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("count updated cloud resource owner attributes rows: %w", err)
	}
	return updated, nil
}

func encodeAllowlistedAttrs(uid string, allowlisted map[string]any, marshal func(any) ([]byte, error)) (string, error) {
	encoded, err := marshal(allowlisted)
	if err != nil {
		return "", fmt.Errorf("marshal allowlisted cloud resource attributes for %q: %w", uid, err)
	}
	return string(encoded), nil
}
