// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package progress

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	workitemv1 "github.com/eshu-hq/eshu-sdk/factschema/workitem/v1"
	workitemdecode "github.com/eshu-hq/eshu/go/internal/query/decode/workitem"
	"github.com/eshu-hq/eshu/go/internal/security/remediation"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

const (
	maxWorkItemMetadataRows       = 2000
	maxWorkItemLinkRows           = 5000
	maxWorkItemRecordRefillRounds = 16
)

// PostgresWorkItemReader implements remediation.WorkItemReader over active
// generations of fact_records (work_item.record joined with
// work_item.status_metadata and work_item.external_link via
// remediation.WorkItemFromFactEvidence).
type PostgresWorkItemReader struct {
	DB              db.Queryer
	maxMetadataRows int
	maxLinkRows     int
}

// NewPostgresWorkItemReader builds a PostgresWorkItemReader over queryer,
// returning nil when queryer is nil.
func NewPostgresWorkItemReader(queryer db.Queryer) *PostgresWorkItemReader {
	if queryer == nil {
		return nil
	}
	return &PostgresWorkItemReader{DB: queryer}
}

var _ remediation.WorkItemReader = (*PostgresWorkItemReader)(nil)

type scannedWorkItemRecord struct {
	scopeID string
	rec     workitemv1.WorkItemRecord
}

// ListWorkItems reads bounded active-generation Jira work_item.record facts
// joined with work_item.status_metadata and work_item.external_link facts.
func (r *PostgresWorkItemReader) ListWorkItems(ctx context.Context, filter remediation.WorkItemFilter) ([]remediation.WorkItem, error) {
	if r == nil || r.DB == nil {
		return nil, nil
	}
	limit := filter.Limit
	if limit <= 0 {
		limit = remediation.DefaultMaxTickets
	}
	if limit > remediation.MaxResultLimit {
		limit = remediation.MaxResultLimit
	}
	offset := filter.Offset
	if offset < 0 {
		offset = 0
	}

	records, err := r.listRecords(ctx, filter.ScopeIDs, strings.ToUpper(strings.TrimSpace(filter.ProjectKey)), limit, offset)
	if err != nil {
		return nil, err
	}
	if len(records) == 0 {
		return nil, nil
	}

	scopeSet := map[string]struct{}{}
	workItemIDSet := map[string]struct{}{}
	workItemKeySet := map[string]struct{}{}
	for _, rec := range records {
		if rec.scopeID != "" {
			scopeSet[rec.scopeID] = struct{}{}
		}
		if id := strings.TrimSpace(rec.rec.ProviderWorkItemID); id != "" {
			workItemIDSet[id] = struct{}{}
		}
		if key := strings.ToUpper(strings.TrimSpace(rec.rec.WorkItemKey)); key != "" {
			workItemKeySet[key] = struct{}{}
		}
	}
	scopes := sortedStringSet(scopeSet)
	workItemIDs := sortedStringSet(workItemIDSet)
	workItemKeys := sortedStringSet(workItemKeySet)

	statusByKey, metaClipped, err := r.listStatusMetadata(ctx, scopes)
	if err != nil {
		return nil, err
	}
	if metaClipped {
		recordWorkItemTruncation(ctx, truncationReasonWorkItemMetadata)
	}
	linkIndex, linksClipped, err := r.listExternalLinks(ctx, scopes, workItemIDs, workItemKeys)
	if err != nil {
		return nil, err
	}
	if linksClipped {
		recordWorkItemTruncation(ctx, truncationReasonWorkItemLinks)
	}

	out := make([]remediation.WorkItem, 0, len(records))
	for _, item := range records {
		var meta *workitemv1.WorkItemStatusMetadata
		if item.rec.StatusID != nil {
			if m, ok := statusByKey[item.scopeID+"|"+strings.TrimSpace(*item.rec.StatusID)]; ok {
				copyM := m
				meta = &copyM
			}
		}
		links := linkIndex.match(item.scopeID, item.rec)
		if meta == nil && len(links) == 0 {
			out = append(out, remediation.WorkItemFromFactRecord(item.rec))
		} else {
			out = append(out, remediation.WorkItemFromFactEvidence(item.rec, meta, links))
		}
	}
	return out, nil
}

func (r *PostgresWorkItemReader) listRecords(ctx context.Context, scopeIDs []string, projectKey string, limit, offset int) ([]scannedWorkItemRecord, error) {
	out := make([]scannedWorkItemRecord, 0, limit)
	curOffset := offset
	for range maxWorkItemRecordRefillRounds {
		remaining := limit - len(out)
		if remaining <= 0 {
			break
		}
		fetchLimit := remaining + 1
		batch, rawCount, err := r.listRecordBatch(ctx, scopeIDs, projectKey, fetchLimit, curOffset, remaining)
		if err != nil {
			return nil, err
		}
		out = append(out, batch...)
		if len(out) >= limit || rawCount < fetchLimit {
			break
		}
		curOffset += rawCount
	}
	return out, nil
}

func (r *PostgresWorkItemReader) listRecordBatch(
	ctx context.Context,
	scopeIDs []string,
	projectKey string,
	fetchLimit, offset, wantValid int,
) ([]scannedWorkItemRecord, int, error) {
	var b strings.Builder
	b.WriteString(`SELECT fr.fact_id, fr.scope_id, fr.schema_version, fr.payload
FROM fact_records AS fr
JOIN ingestion_scopes AS s
  ON s.scope_id = fr.scope_id
 AND s.active_generation_id = fr.generation_id
JOIN scope_generations AS g
  ON g.scope_id = fr.scope_id
 AND g.generation_id = fr.generation_id
 AND g.status = 'active'
WHERE fr.fact_kind = 'work_item.record'
  AND fr.domain_family = 'operations'
  AND fr.is_tombstone = FALSE`)
	var args []any
	if len(scopeIDs) > 0 {
		args = append(args, array.StringArray(scopeIDs))
		fmt.Fprintf(&b, " AND fr.scope_id = ANY($%d::text[])", len(args))
	}
	if projectKey != "" {
		args = append(args, projectKey)
		fmt.Fprintf(&b, " AND UPPER(COALESCE(fr.payload->>'project_key', '')) = $%d", len(args))
	}
	b.WriteString(" ORDER BY fr.scope_id ASC, fr.fact_id ASC")
	args = append(args, fetchLimit)
	fmt.Fprintf(&b, " LIMIT $%d", len(args))
	if offset > 0 {
		args = append(args, offset)
		fmt.Fprintf(&b, " OFFSET $%d", len(args))
	}

	rows, err := r.DB.QueryContext(db.WithQuerySummary(ctx, "remediation_progress.work_item_records"), b.String(), args...)
	if err != nil {
		return nil, 0, fmt.Errorf("query active work_item.record facts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []scannedWorkItemRecord
	rawCount := 0
	for rows.Next() {
		rawCount++
		var factID, scopeID, schemaVersion string
		var rawPayload []byte
		if err := rows.Scan(&factID, &scopeID, &schemaVersion, &rawPayload); err != nil {
			return nil, rawCount, fmt.Errorf("scan work_item.record fact: %w", err)
		}
		payload, err := unmarshalFactPayload(rawPayload)
		if err != nil {
			continue
		}
		rec, err := workitemdecode.DecodeRecord(workitemdecode.DecodeInput{
			FactID:        factID,
			SchemaVersion: schemaVersion,
			Payload:       payload,
		})
		if err != nil {
			continue
		}
		out = append(out, scannedWorkItemRecord{scopeID: scopeID, rec: rec})
		if len(out) >= wantValid {
			break
		}
	}
	if err := rows.Err(); err != nil {
		return nil, rawCount, fmt.Errorf("iterate work_item.record facts: %w", err)
	}
	return out, rawCount, nil
}

func (r *PostgresWorkItemReader) metadataRowCap() int {
	if r != nil && r.maxMetadataRows > 0 {
		return r.maxMetadataRows
	}
	return maxWorkItemMetadataRows
}

func (r *PostgresWorkItemReader) linkRowCap() int {
	if r != nil && r.maxLinkRows > 0 {
		return r.maxLinkRows
	}
	return maxWorkItemLinkRows
}

func (r *PostgresWorkItemReader) listStatusMetadata(ctx context.Context, scopes []string) (map[string]workitemv1.WorkItemStatusMetadata, bool, error) {
	if len(scopes) == 0 {
		return nil, false, nil
	}
	capRows := r.metadataRowCap()
	const q = `SELECT fr.fact_id, fr.scope_id, fr.schema_version, fr.payload
FROM fact_records AS fr
JOIN ingestion_scopes AS s
  ON s.scope_id = fr.scope_id
 AND s.active_generation_id = fr.generation_id
JOIN scope_generations AS g
  ON g.scope_id = fr.scope_id
 AND g.generation_id = fr.generation_id
 AND g.status = 'active'
WHERE fr.fact_kind = 'work_item.status_metadata'
  AND fr.domain_family = 'operations'
  AND fr.is_tombstone = FALSE
  AND fr.scope_id = ANY($1::text[])
ORDER BY fr.scope_id ASC, fr.fact_id ASC
LIMIT $2`
	rows, err := r.DB.QueryContext(db.WithQuerySummary(ctx, "remediation_progress.work_item_status_metadata"), q, array.StringArray(scopes), capRows+1)
	if err != nil {
		return nil, false, fmt.Errorf("query active work_item.status_metadata facts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := map[string]workitemv1.WorkItemStatusMetadata{}
	seen := 0
	clipped := false
	for rows.Next() {
		seen++
		if seen > capRows {
			clipped = true
			break
		}
		var factID, scopeID, schemaVersion string
		var rawPayload []byte
		if err := rows.Scan(&factID, &scopeID, &schemaVersion, &rawPayload); err != nil {
			return nil, false, fmt.Errorf("scan work_item.status_metadata fact: %w", err)
		}
		payload, err := unmarshalFactPayload(rawPayload)
		if err != nil {
			continue
		}
		meta, err := workitemdecode.DecodeStatusMetadata(workitemdecode.DecodeInput{
			FactID:        factID,
			SchemaVersion: schemaVersion,
			Payload:       payload,
		})
		if err != nil {
			continue
		}
		out[scopeID+"|"+strings.TrimSpace(meta.StatusID)] = meta
	}
	if err := rows.Err(); err != nil {
		return nil, false, fmt.Errorf("iterate work_item.status_metadata facts: %w", err)
	}
	return out, clipped, nil
}

type indexedExternalLink struct {
	seq  int
	id   string
	key  string
	link workitemv1.WorkItemExternalLink
}

type externalLinkIndex struct {
	byID  map[string][]indexedExternalLink
	byKey map[string][]indexedExternalLink
}

func (idx *externalLinkIndex) add(scopeID string, seq int, link workitemv1.WorkItemExternalLink) {
	linkID := strings.TrimSpace(derefString(link.ProviderWorkItemID))
	linkKey := strings.ToUpper(strings.TrimSpace(derefString(link.WorkItemKey)))
	if linkID == "" && linkKey == "" {
		return
	}
	entry := indexedExternalLink{seq: seq, id: linkID, key: linkKey, link: link}
	if linkID != "" {
		idx.byID[scopeID+"\x00"+linkID] = append(idx.byID[scopeID+"\x00"+linkID], entry)
	}
	if linkKey != "" {
		idx.byKey[scopeID+"\x00"+linkKey] = append(idx.byKey[scopeID+"\x00"+linkKey], entry)
	}
}

func (idx *externalLinkIndex) match(scopeID string, rec workitemv1.WorkItemRecord) []workitemv1.WorkItemExternalLink {
	if idx == nil {
		return nil
	}
	recID := strings.TrimSpace(rec.ProviderWorkItemID)
	recKey := strings.ToUpper(strings.TrimSpace(rec.WorkItemKey))
	var byIDList, byKeyList []indexedExternalLink
	if recID != "" {
		byIDList = idx.byID[scopeID+"\x00"+recID]
	}
	if recKey != "" {
		byKeyList = idx.byKey[scopeID+"\x00"+recKey]
	}
	if len(byIDList) == 0 && len(byKeyList) == 0 {
		return nil
	}
	seen := make(map[int]struct{}, len(byIDList)+len(byKeyList))
	matched := make([]indexedExternalLink, 0, len(byIDList)+len(byKeyList))
	appendIfCompatible := func(list []indexedExternalLink) {
		for _, entry := range list {
			if _, dup := seen[entry.seq]; dup {
				continue
			}
			if entry.id != "" && recID != "" && entry.id != recID {
				continue
			}
			if entry.key != "" && recKey != "" && entry.key != recKey {
				continue
			}
			seen[entry.seq] = struct{}{}
			matched = append(matched, entry)
		}
	}
	appendIfCompatible(byIDList)
	appendIfCompatible(byKeyList)
	if len(matched) == 0 {
		return nil
	}
	sort.Slice(matched, func(i, j int) bool { return matched[i].seq < matched[j].seq })
	out := make([]workitemv1.WorkItemExternalLink, len(matched))
	for i, m := range matched {
		out[i] = m.link
	}
	return out
}

func (r *PostgresWorkItemReader) listExternalLinks(
	ctx context.Context,
	scopes, workItemIDs, workItemKeys []string,
) (*externalLinkIndex, bool, error) {
	idx := &externalLinkIndex{
		byID:  map[string][]indexedExternalLink{},
		byKey: map[string][]indexedExternalLink{},
	}
	if len(scopes) == 0 || (len(workItemIDs) == 0 && len(workItemKeys) == 0) {
		return idx, false, nil
	}
	capRows := r.linkRowCap()
	var b strings.Builder
	b.WriteString(`SELECT fr.fact_id, fr.scope_id, fr.schema_version, fr.payload
FROM fact_records AS fr
JOIN ingestion_scopes AS s
  ON s.scope_id = fr.scope_id
 AND s.active_generation_id = fr.generation_id
JOIN scope_generations AS g
  ON g.scope_id = fr.scope_id
 AND g.generation_id = fr.generation_id
 AND g.status = 'active'
WHERE fr.fact_kind = 'work_item.external_link'
  AND fr.domain_family = 'operations'
  AND fr.is_tombstone = FALSE
  AND fr.scope_id = ANY($1::text[])`)
	args := []any{array.StringArray(scopes)}
	switch {
	case len(workItemIDs) > 0 && len(workItemKeys) > 0:
		args = append(args, array.StringArray(workItemIDs), array.StringArray(workItemKeys))
		fmt.Fprintf(&b, " AND (fr.payload->>'provider_work_item_id' = ANY($%d::text[]) OR UPPER(COALESCE(fr.payload->>'work_item_key', '')) = ANY($%d::text[]))", len(args)-1, len(args))
	case len(workItemIDs) > 0:
		args = append(args, array.StringArray(workItemIDs))
		fmt.Fprintf(&b, " AND fr.payload->>'provider_work_item_id' = ANY($%d::text[])", len(args))
	default:
		args = append(args, array.StringArray(workItemKeys))
		fmt.Fprintf(&b, " AND UPPER(COALESCE(fr.payload->>'work_item_key', '')) = ANY($%d::text[])", len(args))
	}
	args = append(args, capRows+1)
	fmt.Fprintf(&b, "\nORDER BY fr.scope_id ASC, fr.fact_id ASC\nLIMIT $%d", len(args))

	rows, err := r.DB.QueryContext(db.WithQuerySummary(ctx, "remediation_progress.work_item_external_links"), b.String(), args...)
	if err != nil {
		return nil, false, fmt.Errorf("query active work_item.external_link facts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	seq := 0
	seen := 0
	clipped := false
	for rows.Next() {
		seen++
		if seen > capRows {
			clipped = true
			break
		}
		var factID, scopeID, schemaVersion string
		var rawPayload []byte
		if err := rows.Scan(&factID, &scopeID, &schemaVersion, &rawPayload); err != nil {
			return nil, false, fmt.Errorf("scan work_item.external_link fact: %w", err)
		}
		payload, err := unmarshalFactPayload(rawPayload)
		if err != nil {
			continue
		}
		link, err := workitemdecode.DecodeExternalLink(workitemdecode.DecodeInput{
			FactID:        factID,
			SchemaVersion: schemaVersion,
			Payload:       payload,
		})
		if err != nil {
			continue
		}
		idx.add(scopeID, seq, link)
		seq++
	}
	if err := rows.Err(); err != nil {
		return nil, false, fmt.Errorf("iterate work_item.external_link facts: %w", err)
	}
	return idx, clipped, nil
}

func sortedStringSet(in map[string]struct{}) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	for s := range in {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func unmarshalFactPayload(raw []byte) (map[string]any, error) {
	if len(raw) == 0 {
		return nil, fmt.Errorf("empty payload")
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}
