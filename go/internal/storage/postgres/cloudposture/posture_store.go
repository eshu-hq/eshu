// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudposture

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// PostureStore persists and queries cloud_vulnerability_posture_current.
type PostureStore struct {
	DB db.ExecQueryer
}

// NewPostureStore builds a PostureStore over database.
func NewPostureStore(database db.ExecQueryer) *PostureStore {
	return &PostureStore{DB: database}
}

// ReplaceScopeGeneration applies one scope generation atomically into
// cloud_vulnerability_posture_current with generation-aware fencing and optional
// complete-generation pruning.
func (s *PostureStore) ReplaceScopeGeneration(ctx context.Context, write PostureGenerationWrite) (WriteResult, error) {
	if s == nil {
		return WriteResult{}, fmt.Errorf("posture store is nil")
	}
	write.ScopeID = strings.TrimSpace(write.ScopeID)
	write.GenerationID = strings.TrimSpace(write.GenerationID)
	rows, err := normalizePostureRows(write.ScopeID, write.GenerationID, write.Rows)
	if err != nil {
		return WriteResult{}, err
	}

	sg, err := beginScopeGenerationTx(
		ctx, s.DB,
		"cloud_vulnerability_posture.replace_scope_generation",
		"cloud_vulnerability_posture_current",
		write.ScopeID, write.GenerationID,
	)
	if err != nil {
		return WriteResult{}, err
	}
	if sg.superseded {
		return WriteResult{
			Superseded:   true,
			PruneStatus:  PruneStatusSuperseded,
			StaleSkipped: int64(len(rows)),
		}, nil
	}
	committed := false
	defer func() {
		if !committed {
			_ = sg.tx.Rollback()
		}
	}()

	if err := lockPostureExposurePairs(sg.ctx, sg.tx, write.ScopeID, rows); err != nil {
		return WriteResult{}, err
	}

	result := WriteResult{PruneStatus: PruneStatusNotComplete}
	for start := 0; start < len(rows); start += upsertBatchSize {
		end := min(start+upsertBatchSize, len(rows))
		affected, err := execUpsertPostureBatch(sg.ctx, sg.tx, rows[start:end])
		if err != nil {
			return WriteResult{}, err
		}
		result.Upserted += affected
	}
	result.StaleSkipped = int64(len(rows)) - result.Upserted

	if write.Complete {
		fence, err := resolvePruneFence(
			sg.ctx, sg.tx, write.ScopeID, write.GenerationID,
			write.HasFencingToken, write.FencingToken, write.PruneWatermark,
			sg.activeID == write.GenerationID,
		)
		if err != nil {
			return WriteResult{}, err
		}
		if fence.skip {
			result.PruneStatus = PruneStatusSkipped
		} else {
			res, err := execPrunePosture(sg.ctx, sg.tx, write.ScopeID, rows, fence)
			if err != nil {
				return WriteResult{}, fmt.Errorf("prune absent cloud_vulnerability_posture_current rows: %w", err)
			}
			pruned, err := res.RowsAffected()
			if err != nil {
				return WriteResult{}, fmt.Errorf("read cloud_vulnerability_posture_current prune row count: %w", err)
			}
			result.Pruned = pruned
			result.PruneStatus = PruneStatusApplied
			result.PruneFenceSource = fence.source
		}
	}

	if err := sg.tx.Commit(); err != nil {
		return WriteResult{}, fmt.Errorf("commit cloud_vulnerability_posture_current transaction: %w", err)
	}
	committed = true
	return result, nil
}

// List returns bounded posture rows matching filter in deterministic order.
func (s *PostureStore) List(ctx context.Context, filter PostureFilter) ([]PostureRow, error) {
	if s == nil || s.DB == nil {
		return nil, fmt.Errorf("posture store database is required")
	}
	query, args := buildPostureListSQL(filter)
	rows, err := s.DB.QueryContext(db.WithQuerySummary(ctx, "cloud_vulnerability_posture.list"), query, args...)
	if err != nil {
		return nil, fmt.Errorf("query cloud_vulnerability_posture_current: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []PostureRow
	for rows.Next() {
		var r PostureRow
		var tagsRaw, portsRaw []byte
		var lastScanned sql.NullTime
		if err := rows.Scan(
			&r.ScopeID, &r.Provider, &r.SourceService, &r.AccountID, &r.Region,
			&r.ResourceType, &r.ResourceID, &r.GenerationID, &r.FencingToken, &r.ResourceARN,
			&r.ImageDigest, &tagsRaw, &r.RepositoryName, &r.Platform, &r.EOLStatus,
			&r.ExposureTier, &portsRaw, &r.ScanStatus, &r.ScanStatusReason, &r.Truncated,
			&r.CriticalCount, &r.HighCount, &r.MediumCount, &r.LowCount, &r.InformationalCount,
			&r.TotalFindingsCount, &r.PublicExploitCount, &r.CriticalWithExploitAndFixCount,
			&r.FixOSUpdate, &r.FixKernelReboot, &r.FixAppDep, &r.NoFixYet,
			&lastScanned, &r.ObservedAt, &r.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan cloud_vulnerability_posture_current row: %w", err)
		}
		imageTags, err := parseJSONStringSlice(tagsRaw)
		if err != nil {
			return nil, fmt.Errorf("decode cloud_vulnerability_posture_current image_tags for %s: %w", r.ResourceID, err)
		}
		openPorts, err := parseJSONInt32Slice(portsRaw)
		if err != nil {
			return nil, fmt.Errorf("decode cloud_vulnerability_posture_current open_internet_ports for %s: %w", r.ResourceID, err)
		}
		r.ImageTags = imageTags
		r.OpenInternetPorts = openPorts
		r.LastScannedAt = nullTimePtr(lastScanned)
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate cloud_vulnerability_posture_current rows: %w", err)
	}
	return out, nil
}

func buildPostureListSQL(f PostureFilter) (string, []any) {
	joinEnv := strings.TrimSpace(f.Environment) != ""
	var b strings.Builder
	if joinEnv {
		b.WriteString(`SELECT p.scope_id, p.provider, p.source_service, p.account_id, p.region,
    p.resource_type, p.resource_id, p.generation_id, p.fencing_token, p.resource_arn,
    p.image_digest, to_json(p.image_tags), p.repository_name, p.platform, p.eol_status,
    p.exposure_tier, to_json(p.open_internet_ports), p.scan_status, p.scan_status_reason, p.truncated,
    p.critical_count, p.high_count, p.medium_count, p.low_count, p.informational_count,
    p.total_findings_count, p.public_exploit_count, p.critical_with_exploit_and_fix_count,
    p.fix_os_update, p.fix_kernel_reboot, p.fix_app_dep, p.no_fix_yet,
    p.last_scanned_at, p.observed_at, p.updated_at`)
	} else {
		b.WriteString(`SELECT scope_id, provider, source_service, account_id, region,
    resource_type, resource_id, generation_id, fencing_token, resource_arn,
    image_digest, to_json(image_tags), repository_name, platform, eol_status,
    exposure_tier, to_json(open_internet_ports), scan_status, scan_status_reason, truncated,
    critical_count, high_count, medium_count, low_count, informational_count,
    total_findings_count, public_exploit_count, critical_with_exploit_and_fix_count,
    fix_os_update, fix_kernel_reboot, fix_app_dep, no_fix_yet,
    last_scanned_at, observed_at, updated_at`)
	}
	args := appendPostureFromAndWhere(&b, f, joinEnv)
	if joinEnv {
		b.WriteString(" ORDER BY p.critical_count DESC, p.high_count DESC, p.resource_id, p.account_id, p.resource_type, p.provider, p.source_service, p.region, p.scope_id")
	} else {
		b.WriteString(" ORDER BY critical_count DESC, high_count DESC, resource_id, account_id, resource_type, provider, source_service, region, scope_id")
	}
	args = append(args, clampLimit(f.Limit))
	fmt.Fprintf(&b, " LIMIT $%d", len(args))
	if off := clampOffset(f.Offset); off > 0 {
		args = append(args, off)
		fmt.Fprintf(&b, " OFFSET $%d", len(args))
	}
	return b.String(), args
}

type postureKey struct {
	provider      string
	sourceService string
	accountID     string
	region        string
	resourceType  string
	resourceID    string
}

func execPrunePosture(ctx context.Context, tx db.Transaction, scopeID string, keep []PostureRow, fence pruneFence) (sql.Result, error) {
	n := len(keep)
	providers := make([]string, n)
	sources := make([]string, n)
	accounts := make([]string, n)
	regions := make([]string, n)
	types := make([]string, n)
	ids := make([]string, n)
	for i, r := range keep {
		providers[i] = r.Provider
		sources[i] = r.SourceService
		accounts[i] = r.AccountID
		regions[i] = r.Region
		types[i] = r.ResourceType
		ids[i] = r.ResourceID
	}
	if fence.hasToken {
		return tx.ExecContext(ctx, pruneAbsentPostureSQL,
			scopeID, array.StringArray(providers), array.StringArray(sources),
			array.StringArray(accounts), array.StringArray(regions),
			array.StringArray(types), array.StringArray(ids),
			fence.generationID, fence.token, fence.watermark,
		)
	}
	return tx.ExecContext(ctx, pruneAbsentPostureByWatermarkSQL,
		scopeID, array.StringArray(providers), array.StringArray(sources),
		array.StringArray(accounts), array.StringArray(regions),
		array.StringArray(types), array.StringArray(ids),
		fence.watermark,
	)
}

func normalizePostureRows(scopeID, generationID string, in []PostureRow) ([]PostureRow, error) {
	byKey := make(map[postureKey]PostureRow, len(in))
	for i, r := range in {
		r.ScopeID = scopeID
		r.GenerationID = rowFence(r.GenerationID, r.FencingToken, r.ObservedAt, generationID).GenerationID
		r.Provider = strings.TrimSpace(r.Provider)
		r.SourceService = strings.TrimSpace(r.SourceService)
		r.AccountID = strings.TrimSpace(r.AccountID)
		r.Region = strings.TrimSpace(r.Region)
		r.ResourceType = strings.TrimSpace(r.ResourceType)
		r.ResourceID = strings.TrimSpace(r.ResourceID)
		r.ScanStatus = strings.TrimSpace(r.ScanStatus)
		if r.Provider == "" || r.SourceService == "" || r.AccountID == "" || r.Region == "" || r.ResourceType == "" || r.ResourceID == "" || r.ScanStatus == "" {
			return nil, fmt.Errorf("posture row %d missing required identity or scan_status", i)
		}
		if r.ObservedAt.IsZero() {
			return nil, fmt.Errorf("posture row %d missing observed_at", i)
		}
		r.ObservedAt = r.ObservedAt.UTC()
		key := postureKey{r.Provider, r.SourceService, r.AccountID, r.Region, r.ResourceType, r.ResourceID}
		if prev, ok := byKey[key]; ok && !fenceWinsOrEqual(
			rowFence(r.GenerationID, r.FencingToken, r.ObservedAt, generationID),
			rowFence(prev.GenerationID, prev.FencingToken, prev.ObservedAt, generationID)) {
			continue
		}
		byKey[key] = r
	}
	out := make([]PostureRow, 0, len(byKey))
	for _, r := range byKey {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Provider != b.Provider {
			return a.Provider < b.Provider
		}
		if a.SourceService != b.SourceService {
			return a.SourceService < b.SourceService
		}
		if a.AccountID != b.AccountID {
			return a.AccountID < b.AccountID
		}
		if a.Region != b.Region {
			return a.Region < b.Region
		}
		if a.ResourceType != b.ResourceType {
			return a.ResourceType < b.ResourceType
		}
		return a.ResourceID < b.ResourceID
	})
	return out, nil
}

func execUpsertPostureBatch(ctx context.Context, tx db.Transaction, batch []PostureRow) (int64, error) {
	n := len(batch)
	scopeIDs := make([]string, n)
	providers := make([]string, n)
	sourceServices := make([]string, n)
	accountIDs := make([]string, n)
	regions := make([]string, n)
	resourceTypes := make([]string, n)
	resourceIDs := make([]string, n)
	generationIDs := make([]string, n)
	fencingTokens := make([]string, n)
	resourceARNs := make([]string, n)
	imageDigests := make([]string, n)
	imageTagsJSON := make([]string, n)
	repoNames := make([]string, n)
	platforms := make([]string, n)
	eolStatuses := make([]string, n)
	exposureTiers := make([]string, n)
	openPortsJSON := make([]string, n)
	scanStatuses := make([]string, n)
	scanReasons := make([]string, n)
	truncated := make([]string, n)
	crit := make([]string, n)
	high := make([]string, n)
	med := make([]string, n)
	low := make([]string, n)
	info := make([]string, n)
	total := make([]string, n)
	pubExploit := make([]string, n)
	critExploitFix := make([]string, n)
	fixOS := make([]string, n)
	fixKernel := make([]string, n)
	fixApp := make([]string, n)
	noFix := make([]string, n)
	lastScanned := make([]string, n)
	observedAt := make([]string, n)

	for i, r := range batch {
		scopeIDs[i] = r.ScopeID
		providers[i] = r.Provider
		sourceServices[i] = r.SourceService
		accountIDs[i] = r.AccountID
		regions[i] = r.Region
		resourceTypes[i] = r.ResourceType
		resourceIDs[i] = r.ResourceID
		generationIDs[i] = r.GenerationID
		fencingTokens[i] = strconv.FormatInt(r.FencingToken, 10)
		resourceARNs[i] = r.ResourceARN
		imageDigests[i] = r.ImageDigest
		imageTagsJSON[i] = marshalStringSliceJSON(r.ImageTags)
		repoNames[i] = r.RepositoryName
		platforms[i] = r.Platform
		eolStatuses[i] = r.EOLStatus
		exposureTiers[i] = r.ExposureTier
		openPortsJSON[i] = marshalInt32SliceJSON(r.OpenInternetPorts)
		scanStatuses[i] = r.ScanStatus
		scanReasons[i] = r.ScanStatusReason
		truncated[i] = strconv.FormatBool(r.Truncated)
		crit[i] = strconv.FormatInt(r.CriticalCount, 10)
		high[i] = strconv.FormatInt(r.HighCount, 10)
		med[i] = strconv.FormatInt(r.MediumCount, 10)
		low[i] = strconv.FormatInt(r.LowCount, 10)
		info[i] = strconv.FormatInt(r.InformationalCount, 10)
		total[i] = strconv.FormatInt(r.TotalFindingsCount, 10)
		pubExploit[i] = strconv.FormatInt(r.PublicExploitCount, 10)
		critExploitFix[i] = strconv.FormatInt(r.CriticalWithExploitAndFixCount, 10)
		fixOS[i] = strconv.FormatInt(r.FixOSUpdate, 10)
		fixKernel[i] = strconv.FormatInt(r.FixKernelReboot, 10)
		fixApp[i] = strconv.FormatInt(r.FixAppDep, 10)
		noFix[i] = strconv.FormatInt(r.NoFixYet, 10)
		lastScanned[i] = nullableTimeString(r.LastScannedAt)
		observedAt[i] = r.ObservedAt.UTC().Format(time.RFC3339Nano)
	}

	res, err := tx.ExecContext(ctx, upsertPostureSQL,
		array.StringArray(scopeIDs), array.StringArray(providers), array.StringArray(sourceServices),
		array.StringArray(accountIDs), array.StringArray(regions), array.StringArray(resourceTypes),
		array.StringArray(resourceIDs), array.StringArray(generationIDs), array.StringArray(fencingTokens),
		array.StringArray(resourceARNs), array.StringArray(imageDigests), array.StringArray(imageTagsJSON),
		array.StringArray(repoNames), array.StringArray(platforms), array.StringArray(eolStatuses),
		array.StringArray(exposureTiers), array.StringArray(openPortsJSON), array.StringArray(scanStatuses),
		array.StringArray(scanReasons), array.StringArray(truncated),
		array.StringArray(crit), array.StringArray(high), array.StringArray(med),
		array.StringArray(low), array.StringArray(info), array.StringArray(total),
		array.StringArray(pubExploit), array.StringArray(critExploitFix),
		array.StringArray(fixOS), array.StringArray(fixKernel), array.StringArray(fixApp),
		array.StringArray(noFix), array.StringArray(lastScanned), array.StringArray(observedAt),
	)
	if err != nil {
		return 0, fmt.Errorf("upsert cloud_vulnerability_posture_current batch (%d rows): %w", n, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("read cloud_vulnerability_posture_current upsert row count: %w", err)
	}
	return affected, nil
}
