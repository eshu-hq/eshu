// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// currentColumns is the projection both reads scan, in scanCurrentItem
// order. Arrays and JSONB columns come back as JSON text so one decoder
// serves every column shape.
const currentColumns = `w.scope_id, w.provider, w.provider_work_item_id, w.work_item_key,
    w.generation_id, w.fencing_token, w.observed_at, w.fact_id,
    w.project_key, w.project_name, w.issue_type, w.status, w.priority,
    w.resolution, w.summary, w.source_url, w.parent_key, w.epic_key,
    w.sprint_name, w.sprint_state, to_jsonb(w.labels)::text, to_jsonb(w.components)::text,
    to_jsonb(w.fix_versions)::text, to_jsonb(w.subtask_keys)::text, w.issue_links::text,
    to_jsonb(w.linked_repository_ids)::text, w.external_links::text,
    w.created_at, w.updated_at, w.resolved_at`

// listCurrentByKeysSQL reads the stored rows of one scope for the given
// (provider, provider_work_item_id) keys. Each key is one primary-key seek.
const listCurrentByKeysSQL = `SELECT ` + currentColumns + `
FROM unnest($2::text[], $3::text[]) AS k(provider, provider_work_item_id)
JOIN work_items_current AS w
  ON w.scope_id = $1
 AND w.provider = k.provider
 AND w.provider_work_item_id = k.provider_work_item_id
ORDER BY w.provider, w.provider_work_item_id`

// listCurrentByLinkFingerprintsSQL reads every stored row, in any scope,
// with an external link whose url_fingerprint is one of $1. Each fingerprint
// is one containment probe of the work_items_current_external_links_gin
// index (migration 503); DISTINCT folds a row two fingerprints reach.
const listCurrentByLinkFingerprintsSQL = `SELECT DISTINCT ` + currentColumns + `
FROM unnest($1::text[]) AS fp(value)
JOIN work_items_current AS w
  ON w.external_links @> jsonb_build_array(jsonb_build_object('url_fingerprint', fp.value))
ORDER BY w.scope_id, w.provider, w.provider_work_item_id`

// ListCurrent returns the stored rows of scopeID for keys, each with its own
// stored fence: the rows that won the fenced upsert, whichever generation
// wrote them. Keys with no stored row are absent from the result.
func (s *Store) ListCurrent(ctx context.Context, scopeID string, keys []Key) ([]CurrentItem, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	if s == nil || s.DB == nil {
		return nil, fmt.Errorf("%s store database is required", Table)
	}
	seen := make(map[string]struct{}, len(keys))
	providers := make([]string, 0, len(keys))
	ids := make([]string, 0, len(keys))
	for _, k := range keys {
		if err := validateKey(k); err != nil {
			return nil, err
		}
		if _, dup := seen[keyString(k)]; dup {
			continue
		}
		seen[keyString(k)] = struct{}{}
		providers = append(providers, k.Provider)
		ids = append(ids, k.ProviderWorkItemID)
	}
	return s.queryCurrent(ctx, listCurrentByKeysSQL, scopeID, array.StringArray(providers), array.StringArray(ids))
}

// ListByLinkFingerprints returns every stored row, across scopes, that holds
// an external link whose URLFingerprint is one of fingerprints. Blank and
// repeated fingerprints are dropped before the query.
func (s *Store) ListByLinkFingerprints(ctx context.Context, fingerprints []string) ([]CurrentItem, error) {
	clean := make([]string, 0, len(fingerprints))
	seen := make(map[string]struct{}, len(fingerprints))
	for _, fp := range fingerprints {
		fp = strings.TrimSpace(fp)
		if _, dup := seen[fp]; fp == "" || dup {
			continue
		}
		seen[fp] = struct{}{}
		clean = append(clean, fp)
	}
	if len(clean) == 0 {
		return nil, nil
	}
	if s == nil || s.DB == nil {
		return nil, fmt.Errorf("%s store database is required", Table)
	}
	sort.Strings(clean)
	return s.queryCurrent(ctx, listCurrentByLinkFingerprintsSQL, array.StringArray(clean))
}

func (s *Store) queryCurrent(ctx context.Context, query string, args ...any) ([]CurrentItem, error) {
	rows, err := s.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", Table, err)
	}
	defer func() { _ = rows.Close() }()
	var out []CurrentItem
	for rows.Next() {
		item, err := scanCurrentItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read %s: %w", Table, err)
	}
	return out, nil
}

func scanCurrentItem(rows db.Rows) (CurrentItem, error) {
	var (
		item                                     CurrentItem
		observed                                 time.Time
		labels, components, fixVersions, subtask string
		repos, issueLinks, externalLinks         string
		created, updated, resolved               sql.NullTime
	)
	w := &item.WorkItem
	if err := rows.Scan(
		&item.ScopeID, &w.Provider, &w.ProviderWorkItemID, &w.WorkItemKey,
		&w.GenerationID, &w.Token, &observed, &w.FactID,
		&w.ProjectKey, &w.ProjectName, &w.IssueType, &w.Status, &w.Priority,
		&w.Resolution, &w.Summary, &w.SourceURL, &w.ParentKey, &w.EpicKey,
		&w.SprintName, &w.SprintState, &labels, &components,
		&fixVersions, &subtask, &issueLinks,
		&repos, &externalLinks,
		&created, &updated, &resolved,
	); err != nil {
		return CurrentItem{}, fmt.Errorf("scan %s row: %w", Table, err)
	}
	w.ObservedAt = observed.UTC()
	for _, col := range []struct {
		name string
		raw  string
		dst  any
	}{
		{"labels", labels, &w.Labels},
		{"components", components, &w.Components},
		{"fix_versions", fixVersions, &w.FixVersions},
		{"subtask_keys", subtask, &w.SubtaskKeys},
		{"issue_links", issueLinks, &w.IssueLinks},
		{"linked_repository_ids", repos, &w.LinkedRepositoryIDs},
		{"external_links", externalLinks, &w.ExternalLinks},
	} {
		if err := json.Unmarshal([]byte(col.raw), col.dst); err != nil {
			return CurrentItem{}, fmt.Errorf("decode %s %s for %q: %w", Table, col.name, w.ProviderWorkItemID, err)
		}
	}
	w.CreatedAt, w.UpdatedAt, w.ResolvedAt = optionalTime(created), optionalTime(updated), optionalTime(resolved)
	return item, nil
}

func optionalTime(v sql.NullTime) *time.Time {
	if !v.Valid {
		return nil
	}
	t := v.Time.UTC()
	return &t
}
