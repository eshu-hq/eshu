// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudposture

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// FindingStore persists and queries cloud_vulnerability_findings.
type FindingStore struct {
	DB db.ExecQueryer
}

// NewFindingStore builds a FindingStore over database.
func NewFindingStore(database db.ExecQueryer) *FindingStore {
	return &FindingStore{DB: database}
}

// ReplaceScopeGeneration applies one scope generation atomically into
// cloud_vulnerability_findings with generation-aware fencing and optional
// complete-generation pruning, limited to write.PruneSourceServices when that
// is non-nil. The list is normalized first (see normalizePruneSources).
func (s *FindingStore) ReplaceScopeGeneration(ctx context.Context, write FindingGenerationWrite) (WriteResult, error) {
	if s == nil {
		return WriteResult{}, fmt.Errorf("finding store is nil")
	}
	write.ScopeID = strings.TrimSpace(write.ScopeID)
	write.GenerationID = strings.TrimSpace(write.GenerationID)
	write.PruneSourceServices = normalizePruneSources(write.PruneSourceServices)
	rows, err := normalizeFindingRows(write.ScopeID, write.GenerationID, write.Rows)
	if err != nil {
		return WriteResult{}, err
	}

	sg, err := beginScopeGenerationTx(
		ctx, s.DB,
		"cloud_vulnerability_findings.replace_scope_generation",
		"cloud_vulnerability_findings",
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

	result := WriteResult{PruneStatus: PruneStatusNotComplete}
	for start := 0; start < len(rows); start += upsertBatchSize {
		end := min(start+upsertBatchSize, len(rows))
		affected, err := execUpsertFindingsBatch(sg.ctx, sg.tx, rows[start:end])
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
			res, err := execPruneFindings(sg.ctx, sg.tx, write.ScopeID, rows, write.PruneSourceServices, fence)
			if err != nil {
				return WriteResult{}, fmt.Errorf("prune absent cloud_vulnerability_findings rows: %w", err)
			}
			pruned, err := res.RowsAffected()
			if err != nil {
				return WriteResult{}, fmt.Errorf("read cloud_vulnerability_findings prune row count: %w", err)
			}
			result.Pruned = pruned
			result.PruneStatus = PruneStatusApplied
			result.PruneFenceSource = fence.source
		}
	}

	if err := sg.tx.Commit(); err != nil {
		return WriteResult{}, fmt.Errorf("commit cloud_vulnerability_findings transaction: %w", err)
	}
	committed = true
	return result, nil
}

// List returns bounded finding rows matching filter in deterministic order.
func (s *FindingStore) List(ctx context.Context, filter FindingFilter) ([]FindingRow, error) {
	if s == nil || s.DB == nil {
		return nil, fmt.Errorf("finding store database is required")
	}
	query, args := buildFindingListSQL(filter)
	rows, err := s.DB.QueryContext(db.WithQuerySummary(ctx, "cloud_vulnerability_findings.list"), query, args...)
	if err != nil {
		return nil, fmt.Errorf("query cloud_vulnerability_findings: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []FindingRow
	for rows.Next() {
		var r FindingRow
		var tagsRaw []byte
		var sevScore, epssScore sql.NullFloat64
		var fixAvail, exploitAvail sql.NullBool
		var firstSeen, lastSeen sql.NullTime
		if err := rows.Scan(
			&r.ScopeID, &r.Provider, &r.SourceService, &r.DedupKey, &r.FindingID,
			&r.FindingType, &r.Title, &r.AccountID, &r.Region, &r.ResourceType,
			&r.ResourceID, &r.ResourceARN, &r.ImageDigest, &tagsRaw, &r.RepositoryName,
			&r.Platform, &r.CVEID, &r.PackageName, &r.InstalledVersion, &r.FixedVersion,
			&r.RemediationAction, &r.SeverityLabel, &sevScore, &fixAvail, &exploitAvail,
			&epssScore, &r.RecordState, &r.ArchivedCount, &firstSeen, &lastSeen,
			&r.GenerationID, &r.FencingToken, &r.ObservedAt, &r.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan cloud_vulnerability_findings row: %w", err)
		}
		imageTags, err := parseJSONStringSlice(tagsRaw)
		if err != nil {
			return nil, fmt.Errorf("decode cloud_vulnerability_findings image_tags for %s: %w", r.DedupKey, err)
		}
		r.ImageTags = imageTags
		r.SeverityScore = nullFloat64Ptr(sevScore)
		r.FixAvailable = nullBoolPtr(fixAvail)
		r.ExploitAvailable = nullBoolPtr(exploitAvail)
		r.EPSSScore = nullFloat64Ptr(epssScore)
		r.FirstSeenAt = nullTimePtr(firstSeen)
		r.LastSeenAt = nullTimePtr(lastSeen)
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate cloud_vulnerability_findings rows: %w", err)
	}
	return out, nil
}

func buildFindingListSQL(f FindingFilter) (string, []any) {
	var b strings.Builder
	b.WriteString(`SELECT scope_id, provider, source_service, dedup_key, finding_id,
    finding_type, title, account_id, region, resource_type,
    resource_id, resource_arn, image_digest, to_json(image_tags), repository_name,
    platform, cve_id, package_name, installed_version, fixed_version,
    remediation_action, severity_label, severity_score, fix_available, exploit_available,
    epss_score, record_state, archived_count, first_seen_at, last_seen_at,
    generation_id, fencing_token, observed_at, updated_at
FROM cloud_vulnerability_findings
WHERE TRUE`)
	var args []any
	if len(f.ScopeIDs) > 0 {
		args = append(args, array.StringArray(f.ScopeIDs))
		fmt.Fprintf(&b, " AND scope_id = ANY($%d::text[])", len(args))
	}
	appendEqCond(&b, &args, "account_id", f.AccountID)
	appendEqCond(&b, &args, "region", f.Region)
	appendEqCond(&b, &args, "resource_type", f.ResourceType)
	appendPartialEqCond(&b, &args, "resource_id", f.ResourceID)
	appendPartialEqCond(&b, &args, "image_digest", f.ImageDigest)
	appendPartialEqCond(&b, &args, "cve_id", f.CVEID)
	appendPartialEqCond(&b, &args, "package_name", f.PackageName)
	appendEqCond(&b, &args, "severity_label", f.SeverityLabel)
	appendEqCond(&b, &args, "record_state", f.RecordState)

	b.WriteString(" ORDER BY account_id, record_state, severity_label, dedup_key, provider, source_service, scope_id")
	args = append(args, clampLimit(f.Limit))
	fmt.Fprintf(&b, " LIMIT $%d", len(args))
	if off := clampOffset(f.Offset); off > 0 {
		args = append(args, off)
		fmt.Fprintf(&b, " OFFSET $%d", len(args))
	}
	return b.String(), args
}

type findingKey struct {
	provider      string
	sourceService string
	dedupKey      string
}

// normalizePruneSources returns a trimmed, lower-cased, sorted, deduplicated
// copy of sources without blank entries. Nil stays nil, which prunes the whole
// scope. A non-nil input stays non-nil even when nothing is left, which prunes
// nothing. normalizeFindingRows stores source_service in the same lower case.
func normalizePruneSources(sources []string) []string {
	if sources == nil {
		return nil
	}
	out := make([]string, 0, len(sources))
	for _, source := range sources {
		if source = strings.ToLower(strings.TrimSpace(source)); source != "" {
			out = append(out, source)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// execPruneFindings deletes the scope's fenced rows absent from keep. A non-nil
// pruneSources limits the delete to rows of those source services.
func execPruneFindings(
	ctx context.Context,
	tx db.Transaction,
	scopeID string,
	keep []FindingRow,
	pruneSources []string,
	fence pruneFence,
) (sql.Result, error) {
	n := len(keep)
	providers := make([]string, n)
	sources := make([]string, n)
	dedups := make([]string, n)
	for i, r := range keep {
		providers[i] = r.Provider
		sources[i] = r.SourceService
		dedups[i] = r.DedupKey
	}
	if fence.hasToken {
		return tx.ExecContext(ctx, pruneAbsentFindingsSQL,
			scopeID, array.StringArray(providers), array.StringArray(sources), array.StringArray(dedups),
			fence.generationID, fence.token, fence.watermark, array.StringArray(pruneSources),
		)
	}
	return tx.ExecContext(ctx, pruneAbsentFindingsByWatermarkSQL,
		scopeID, array.StringArray(providers), array.StringArray(sources), array.StringArray(dedups),
		fence.watermark, array.StringArray(pruneSources),
	)
}

func normalizeFindingRows(scopeID, generationID string, in []FindingRow) ([]FindingRow, error) {
	byKey := make(map[findingKey]FindingRow, len(in))
	for i, r := range in {
		r.ScopeID = scopeID
		r.GenerationID = rowFence(r.GenerationID, r.FencingToken, r.ObservedAt, generationID).GenerationID
		r.Provider = strings.TrimSpace(r.Provider)
		r.SourceService = strings.ToLower(strings.TrimSpace(r.SourceService))
		r.DedupKey = strings.TrimSpace(r.DedupKey)
		r.AccountID = strings.TrimSpace(r.AccountID)
		r.Region = strings.TrimSpace(r.Region)
		r.SeverityLabel = strings.TrimSpace(r.SeverityLabel)
		r.RecordState = strings.TrimSpace(r.RecordState)
		if r.Provider == "" || r.SourceService == "" || r.DedupKey == "" || r.AccountID == "" || r.Region == "" || r.SeverityLabel == "" || r.RecordState == "" {
			return nil, fmt.Errorf("finding row %d missing required identity, severity_label, or record_state", i)
		}
		if r.ObservedAt.IsZero() {
			return nil, fmt.Errorf("finding row %d missing observed_at", i)
		}
		r.ObservedAt = r.ObservedAt.UTC()
		key := findingKey{r.Provider, r.SourceService, r.DedupKey}
		if prev, ok := byKey[key]; ok && !fenceWinsOrEqual(
			rowFence(r.GenerationID, r.FencingToken, r.ObservedAt, generationID),
			rowFence(prev.GenerationID, prev.FencingToken, prev.ObservedAt, generationID)) {
			continue
		}
		byKey[key] = r
	}
	out := make([]FindingRow, 0, len(byKey))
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
		return a.DedupKey < b.DedupKey
	})
	return out, nil
}

func execUpsertFindingsBatch(ctx context.Context, tx db.Transaction, batch []FindingRow) (int64, error) {
	n := len(batch)
	scopeIDs := make([]string, n)
	providers := make([]string, n)
	sourceServices := make([]string, n)
	dedupKeys := make([]string, n)
	findingIDs := make([]string, n)
	findingTypes := make([]string, n)
	titles := make([]string, n)
	accountIDs := make([]string, n)
	regions := make([]string, n)
	resourceTypes := make([]string, n)
	resourceIDs := make([]string, n)
	resourceARNs := make([]string, n)
	imageDigests := make([]string, n)
	imageTagsJSON := make([]string, n)
	repoNames := make([]string, n)
	platforms := make([]string, n)
	cveIDs := make([]string, n)
	packageNames := make([]string, n)
	installedVersions := make([]string, n)
	fixedVersions := make([]string, n)
	remediationActions := make([]string, n)
	severityLabels := make([]string, n)
	severityScores := make([]string, n)
	fixAvails := make([]string, n)
	exploitAvails := make([]string, n)
	epssScores := make([]string, n)
	recordStates := make([]string, n)
	archivedCounts := make([]string, n)
	firstSeenAt := make([]string, n)
	lastSeenAt := make([]string, n)
	generationIDs := make([]string, n)
	fencingTokens := make([]string, n)
	observedAt := make([]string, n)

	for i, r := range batch {
		scopeIDs[i] = r.ScopeID
		providers[i] = r.Provider
		sourceServices[i] = r.SourceService
		dedupKeys[i] = r.DedupKey
		findingIDs[i] = r.FindingID
		findingTypes[i] = r.FindingType
		titles[i] = r.Title
		accountIDs[i] = r.AccountID
		regions[i] = r.Region
		resourceTypes[i] = r.ResourceType
		resourceIDs[i] = r.ResourceID
		resourceARNs[i] = r.ResourceARN
		imageDigests[i] = r.ImageDigest
		imageTagsJSON[i] = marshalStringSliceJSON(r.ImageTags)
		repoNames[i] = r.RepositoryName
		platforms[i] = r.Platform
		cveIDs[i] = r.CVEID
		packageNames[i] = r.PackageName
		installedVersions[i] = r.InstalledVersion
		fixedVersions[i] = r.FixedVersion
		remediationActions[i] = r.RemediationAction
		severityLabels[i] = r.SeverityLabel
		severityScores[i] = nullableFloat64String(r.SeverityScore)
		fixAvails[i] = nullableBoolString(r.FixAvailable)
		exploitAvails[i] = nullableBoolString(r.ExploitAvailable)
		epssScores[i] = nullableFloat64String(r.EPSSScore)
		recordStates[i] = r.RecordState
		archivedCounts[i] = strconv.FormatInt(r.ArchivedCount, 10)
		firstSeenAt[i] = nullableTimeString(r.FirstSeenAt)
		lastSeenAt[i] = nullableTimeString(r.LastSeenAt)
		generationIDs[i] = r.GenerationID
		fencingTokens[i] = strconv.FormatInt(r.FencingToken, 10)
		observedAt[i] = r.ObservedAt.UTC().Format(time.RFC3339Nano)
	}

	res, err := tx.ExecContext(ctx, upsertFindingsSQL,
		array.StringArray(scopeIDs), array.StringArray(providers), array.StringArray(sourceServices),
		array.StringArray(dedupKeys), array.StringArray(findingIDs), array.StringArray(findingTypes),
		array.StringArray(titles), array.StringArray(accountIDs), array.StringArray(regions),
		array.StringArray(resourceTypes), array.StringArray(resourceIDs), array.StringArray(resourceARNs),
		array.StringArray(imageDigests), array.StringArray(imageTagsJSON), array.StringArray(repoNames),
		array.StringArray(platforms), array.StringArray(cveIDs), array.StringArray(packageNames),
		array.StringArray(installedVersions), array.StringArray(fixedVersions), array.StringArray(remediationActions),
		array.StringArray(severityLabels), array.StringArray(severityScores), array.StringArray(fixAvails),
		array.StringArray(exploitAvails), array.StringArray(epssScores), array.StringArray(recordStates),
		array.StringArray(archivedCounts), array.StringArray(firstSeenAt), array.StringArray(lastSeenAt),
		array.StringArray(generationIDs), array.StringArray(fencingTokens), array.StringArray(observedAt),
	)
	if err != nil {
		return 0, fmt.Errorf("upsert cloud_vulnerability_findings batch (%d rows): %w", n, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("read cloud_vulnerability_findings upsert row count: %w", err)
	}
	return affected, nil
}
