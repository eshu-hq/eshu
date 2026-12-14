// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workitem

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	pgworkitem "github.com/eshu-hq/eshu/go/internal/storage/postgres/workitem/readmodel"
)

// PostgresReadModelStore reads indexed Jira work items from work_items_current.
type PostgresReadModelStore struct {
	DB     workItemEvidenceQueryer
	reader db.Queryer
}

// NewPostgresReadModelStoreWithReadStore reads through a guarded query-only
// connection.
func NewPostgresReadModelStoreWithReadStore(reader db.Queryer) PostgresReadModelStore {
	return PostgresReadModelStore{reader: reader}
}

func (s PostgresReadModelStore) queryer() db.Queryer {
	if s.reader != nil {
		return s.reader
	}
	return legacyWorkItemQueryer{database: s.DB}
}

// ListWorkItems returns one bounded, keyset-ordered page of work_items_current
// rows.
func (s PostgresReadModelStore) ListWorkItems(ctx context.Context, filter ListFilter) ([]Item, error) {
	if s.DB == nil && s.reader == nil {
		return nil, fmt.Errorf("work items database is required")
	}
	if filter.Limit <= 0 || filter.Limit > workItemsMaxLimit+1 {
		return nil, fmt.Errorf("limit must be between 1 and %d", workItemsMaxLimit)
	}
	query, args := buildListWorkItemsSQL(filter)
	rows, err := s.queryer().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list work items: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]Item, 0, filter.Limit)
	for rows.Next() {
		item, err := scanWorkItemRow(rows)
		if err != nil {
			return nil, fmt.Errorf("list work items: %w", err)
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list work items: %w", err)
	}
	return out, nil
}

// GetWorkItemDetail returns the most recently updated matching work item row
// for WorkItemKey (or nil when no row matches or passes the repository grant).
func (s PostgresReadModelStore) GetWorkItemDetail(ctx context.Context, filter DetailFilter) (*Item, error) {
	if s.DB == nil && s.reader == nil {
		return nil, fmt.Errorf("work items database is required")
	}
	if strings.TrimSpace(filter.WorkItemKey) == "" {
		return nil, fmt.Errorf("work_item_key is required")
	}
	query, args := buildWorkItemDetailSQL(filter)
	rows, err := s.queryer().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("get work item detail: %w", err)
	}
	defer func() { _ = rows.Close() }()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("get work item detail: %w", err)
		}
		return nil, nil
	}
	item, err := scanWorkItemRow(rows)
	if err != nil {
		return nil, fmt.Errorf("get work item detail: %w", err)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("get work item detail: %w", err)
	}
	return &item, nil
}

const workItemsSelectColumns = `SELECT scope_id, provider, provider_work_item_id, work_item_key,
       generation_id, fact_id, project_key, project_name, issue_type,
       status, priority, resolution, summary, source_url, parent_key,
       epic_key, sprint_name, sprint_state, labels, components,
       fix_versions, subtask_keys, issue_links, linked_repository_ids,
       external_links, created_at, updated_at, resolved_at, observed_at
FROM work_items_current`

func buildListWorkItemsSQL(filter ListFilter) (string, []any) {
	var (
		clauses []string
		args    []any
	)
	bind := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}
	if v := strings.TrimSpace(filter.ScopeID); v != "" {
		clauses = append(clauses, "scope_id = "+bind(v))
	}
	if v := strings.TrimSpace(filter.Provider); v != "" {
		clauses = append(clauses, "provider = "+bind(v))
	}
	if v := strings.TrimSpace(filter.ProjectKey); v != "" {
		clauses = append(clauses, "project_key <> '' AND project_key = "+bind(v))
	}
	if v := strings.TrimSpace(filter.Status); v != "" {
		clauses = append(clauses, "status = "+bind(v))
	}
	if v := strings.TrimSpace(filter.IssueType); v != "" {
		clauses = append(clauses, "issue_type <> '' AND issue_type = "+bind(v))
	}
	if v := strings.TrimSpace(filter.Priority); v != "" {
		clauses = append(clauses, "priority <> '' AND priority = "+bind(v))
	}
	if v := strings.TrimSpace(filter.EpicKey); v != "" {
		clauses = append(clauses, "epic_key <> '' AND epic_key = "+bind(v))
	}
	if v := strings.TrimSpace(filter.SprintName); v != "" {
		clauses = append(clauses, "sprint_name <> '' AND sprint_name = "+bind(v))
	}
	if v := strings.TrimSpace(filter.SprintState); v != "" {
		clauses = append(clauses, "sprint_state = "+bind(v))
	}
	if v := strings.TrimSpace(filter.Label); v != "" {
		clauses = append(clauses, "labels @> ARRAY["+bind(v)+"]::text[]")
	}
	if v := strings.TrimSpace(filter.Component); v != "" {
		clauses = append(clauses, "components @> ARRAY["+bind(v)+"]::text[]")
	}
	if v := strings.TrimSpace(filter.LinkedRepositoryID); v != "" {
		clauses = append(clauses, "linked_repository_ids @> ARRAY["+bind(v)+"]::text[]")
	}
	if v := strings.TrimSpace(filter.Query); v != "" {
		clauses = append(clauses, "to_tsvector('english'::regconfig, summary || ' ' || work_item_key) @@ websearch_to_tsquery('english'::regconfig, "+bind(v)+")")
	}
	if len(filter.AllowedRepositoryIDs) > 0 {
		clauses = append(clauses, "linked_repository_ids && "+bind(array.StringArray(filter.AllowedRepositoryIDs))+"::text[]")
	}
	if filter.After != nil {
		k := bind(filter.After.WorkItemKey)
		s := bind(filter.After.ScopeID)
		p := bind(filter.After.Provider)
		id := bind(filter.After.ProviderWorkItemID)
		if filter.After.UpdatedAt != nil {
			u := bind(*filter.After.UpdatedAt)
			clauses = append(clauses, fmt.Sprintf(
				"(updated_at IS NULL OR updated_at < %s OR (updated_at = %s AND (work_item_key, scope_id, provider, provider_work_item_id) > (%s, %s, %s, %s)))",
				u, u, k, s, p, id,
			))
		} else {
			clauses = append(clauses, fmt.Sprintf(
				"(updated_at IS NULL AND (work_item_key, scope_id, provider, provider_work_item_id) > (%s, %s, %s, %s))",
				k, s, p, id,
			))
		}
	}
	where := ""
	if len(clauses) > 0 {
		where = "\nWHERE " + strings.Join(clauses, "\n  AND ")
	}
	limitParam := bind(filter.Limit)
	query := workItemsSelectColumns + where + `
ORDER BY updated_at DESC NULLS LAST, work_item_key ASC, scope_id ASC, provider ASC, provider_work_item_id ASC
LIMIT ` + limitParam
	return query, args
}

func buildWorkItemDetailSQL(filter DetailFilter) (string, []any) {
	var (
		clauses []string
		args    []any
	)
	bind := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}
	clauses = append(clauses, "work_item_key = "+bind(strings.TrimSpace(filter.WorkItemKey)))
	if v := strings.TrimSpace(filter.ScopeID); v != "" {
		clauses = append(clauses, "scope_id = "+bind(v))
	}
	if v := strings.TrimSpace(filter.Provider); v != "" {
		clauses = append(clauses, "provider = "+bind(v))
	}
	if len(filter.AllowedRepositoryIDs) > 0 {
		clauses = append(clauses, "linked_repository_ids && "+bind(array.StringArray(filter.AllowedRepositoryIDs))+"::text[]")
	}
	query := workItemsSelectColumns + "\nWHERE " + strings.Join(clauses, "\n  AND ") + `
ORDER BY updated_at DESC NULLS LAST, observed_at DESC, scope_id ASC, provider ASC, provider_work_item_id ASC
LIMIT 1`
	return query, args
}

func scanWorkItemRow(rows db.Rows) (Item, error) {
	var (
		item          Item
		labels        array.StringArray
		components    array.StringArray
		fixVersions   array.StringArray
		subtaskKeys   array.StringArray
		issueLinksRaw []byte
		linkedRepos   array.StringArray
		extLinksRaw   []byte
		createdAt     sql.NullTime
		updatedAt     sql.NullTime
		resolvedAt    sql.NullTime
	)
	if err := rows.Scan(
		&item.ScopeID,
		&item.Provider,
		&item.ProviderWorkItemID,
		&item.WorkItemKey,
		&item.GenerationID,
		&item.FactID,
		&item.ProjectKey,
		&item.ProjectName,
		&item.IssueType,
		&item.Status,
		&item.Priority,
		&item.Resolution,
		&item.Summary,
		&item.SourceURL,
		&item.ParentKey,
		&item.EpicKey,
		&item.SprintName,
		&item.SprintState,
		&labels,
		&components,
		&fixVersions,
		&subtaskKeys,
		&issueLinksRaw,
		&linkedRepos,
		&extLinksRaw,
		&createdAt,
		&updatedAt,
		&resolvedAt,
		&item.ObservedAt,
	); err != nil {
		return Item{}, err
	}
	item.Labels = nonEmptyStrings([]string(labels))
	item.Components = nonEmptyStrings([]string(components))
	item.FixVersions = nonEmptyStrings([]string(fixVersions))
	item.SubtaskKeys = nonEmptyStrings([]string(subtaskKeys))
	item.LinkedRepositoryIDs = nonEmptyStrings([]string(linkedRepos))
	if len(issueLinksRaw) > 0 {
		var links []pgworkitem.IssueLink
		if err := json.Unmarshal(issueLinksRaw, &links); err != nil {
			return Item{}, fmt.Errorf("decode work item issue_links: %w", err)
		}
		if len(links) > 0 {
			item.IssueLinks = links
		}
	}
	if len(extLinksRaw) > 0 {
		var links []pgworkitem.ExternalLink
		if err := json.Unmarshal(extLinksRaw, &links); err != nil {
			return Item{}, fmt.Errorf("decode work item external_links: %w", err)
		}
		if len(links) > 0 {
			item.ExternalLinks = links
		}
	}
	if createdAt.Valid {
		t := createdAt.Time.UTC()
		item.CreatedAt = &t
	}
	if updatedAt.Valid {
		t := updatedAt.Time.UTC()
		item.UpdatedAt = &t
	}
	if resolvedAt.Valid {
		t := resolvedAt.Time.UTC()
		item.ResolvedAt = &t
	}
	return item, nil
}
