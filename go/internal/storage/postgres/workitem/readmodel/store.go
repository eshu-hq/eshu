// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fenced"
)

var workItemsTable = fenced.Table{
	Name: Table,
	Keys: []string{"scope_id", "provider", "provider_work_item_id"},
	Columns: []fenced.Column{
		{Name: "scope_id"},
		{Name: "provider"},
		{Name: "provider_work_item_id"},
		{Name: "work_item_key"},
		{Name: "generation_id"},
		{Name: "fencing_token", Type: fenced.Bigint},
		{Name: "fact_id"},
		{Name: "project_key"},
		{Name: "project_name"},
		{Name: "issue_type"},
		{Name: "status"},
		{Name: "priority"},
		{Name: "resolution"},
		{Name: "summary"},
		{Name: "source_url"},
		{Name: "parent_key"},
		{Name: "epic_key"},
		{Name: "sprint_name"},
		{Name: "sprint_state"},
		{Name: "labels", Type: fenced.TextArray},
		{Name: "components", Type: fenced.TextArray},
		{Name: "fix_versions", Type: fenced.TextArray},
		{Name: "subtask_keys", Type: fenced.TextArray},
		{Name: "issue_links", Type: fenced.JSONB},
		{Name: "linked_repository_ids", Type: fenced.TextArray},
		{Name: "external_links", Type: fenced.JSONB},
		{Name: "created_at", Type: fenced.NullTimestamp},
		{Name: "updated_at", Type: fenced.NullTimestamp},
		{Name: "resolved_at", Type: fenced.NullTimestamp},
		{Name: "observed_at", Type: fenced.Timestamp},
	},
	RowUpdatedColumn: "row_updated_at",
}

// Store persists work_items_current.
type Store struct {
	DB db.ExecQueryer
}

// NewStore builds a Store over database.
func NewStore(database db.ExecQueryer) *Store {
	return &Store{DB: database}
}

// Upsert applies one scope generation's work item changes in a single
// transaction under the scope's work_items_current advisory lock. Every item
// is upserted under the generation-aware fencing guard and every tombstone
// deletes under the same guard; absent rows are never pruned because the
// collector is incremental. A write whose generation is no longer the scope's
// active generation changes nothing and reports Superseded. Retrying the same
// write converges to the same rows.
func (s *Store) Upsert(ctx context.Context, write Write) (Result, error) {
	if err := fenced.RequireIdentity(Table, write.ScopeID, write.GenerationID); err != nil {
		return Result{}, err
	}
	items, err := normalizeItems(write.Items, write.GenerationID)
	if err != nil {
		return Result{}, err
	}
	deletions, err := deletionRows(write.Deletions, write.GenerationID)
	if err != nil {
		return Result{}, err
	}
	rows := make([][]string, len(items))
	for i, item := range items {
		if rows[i], err = itemRow(write, item); err != nil {
			return Result{}, err
		}
	}
	if s == nil || s.DB == nil {
		return Result{}, fmt.Errorf("%s store database is required", Table)
	}
	var result Result
	superseded, err := fenced.ScopeTx(ctx, s.DB, "work_items_current.upsert", Table,
		write.ScopeID, write.GenerationID, func(ctx context.Context, tx db.ExecQueryer) error {
			upserted, err := fenced.ExecUpserts(ctx, tx, workItemsTable, rows)
			if err != nil {
				return err
			}
			result.Upserted = upserted
			result.StaleSkipped = int64(len(rows)) - upserted
			result.Deleted, err = fenced.ExecDeletes(ctx, tx, workItemsTable, write.ScopeID, deletions)
			return err
		})
	if err != nil {
		return Result{}, err
	}
	if superseded {
		return Result{Superseded: true, StaleSkipped: int64(len(rows))}, nil
	}
	return result, nil
}

func validateKey(k Key) error {
	if strings.TrimSpace(k.Provider) == "" || strings.TrimSpace(k.ProviderWorkItemID) == "" {
		return fmt.Errorf("%s row requires provider and provider_work_item_id", Table)
	}
	return nil
}

func keyString(k Key) string { return k.Provider + "\x00" + k.ProviderWorkItemID }

// normalizeItems validates every item and keeps, per key, the item with the
// winning fence, so one statement never touches the same row twice (which
// Postgres rejects for ON CONFLICT DO UPDATE). The result is sorted by key.
// Each fence's empty GenerationID resolves to generationID (the write's own)
// before fences are ranked, so the dedupe picks the winner the SQL fencing
// guard would: an unresolved empty generation ranks as a different
// generation and inverts the order.
func normalizeItems(items []WorkItem, generationID string) ([]WorkItem, error) {
	byKey := make(map[string]WorkItem, len(items))
	for _, item := range items {
		if err := validateKey(item.Key); err != nil {
			return nil, err
		}
		if strings.TrimSpace(item.WorkItemKey) == "" {
			return nil, fmt.Errorf("%s row %q requires work_item_key", Table, item.ProviderWorkItemID)
		}
		if err := fenced.RequireFence(Table, item.ProviderWorkItemID, item.Fence); err != nil {
			return nil, err
		}
		item.Fence = item.OrGeneration(generationID)
		k := keyString(item.Key)
		if prior, ok := byKey[k]; ok && !item.After(prior.Fence) {
			continue
		}
		byKey[k] = item
	}
	out := make([]WorkItem, 0, len(byKey))
	for _, item := range byKey {
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool { return keyString(out[i].Key) < keyString(out[j].Key) })
	return out, nil
}

func deletionRows(deletions []Deletion, generationID string) ([][]string, error) {
	rows := make([][]string, 0, len(deletions))
	for _, d := range deletions {
		if err := validateKey(d.Key); err != nil {
			return nil, err
		}
		if err := fenced.RequireFence(Table, d.ProviderWorkItemID, d.Fence); err != nil {
			return nil, err
		}
		rows = append(rows, append([]string{d.Provider, d.ProviderWorkItemID}, d.Cells(generationID)...))
	}
	return rows, nil
}

func itemRow(write Write, item WorkItem) ([]string, error) {
	issueLinks, err := fenced.JSONValue(nonNilLinks(item.IssueLinks), "[]")
	if err != nil {
		return nil, err
	}
	externalLinks, err := fenced.JSONValue(nonNilExternal(item.ExternalLinks), "[]")
	if err != nil {
		return nil, err
	}
	fence := item.OrGeneration(write.GenerationID)
	return []string{
		write.ScopeID, item.Provider, item.ProviderWorkItemID,
		item.WorkItemKey, fence.GenerationID, fenced.FormatInt(fence.Token),
		item.FactID, item.ProjectKey, item.ProjectName,
		item.IssueType, item.Status, item.Priority,
		item.Resolution, item.Summary, item.SourceURL,
		item.ParentKey, item.EpicKey, item.SprintName,
		item.SprintState, fenced.JSONStrings(item.Labels), fenced.JSONStrings(item.Components),
		fenced.JSONStrings(item.FixVersions), fenced.JSONStrings(item.SubtaskKeys), issueLinks,
		fenced.JSONStrings(item.LinkedRepositoryIDs), externalLinks, fenced.FormatOptionalTime(item.CreatedAt),
		fenced.FormatOptionalTime(item.UpdatedAt), fenced.FormatOptionalTime(item.ResolvedAt), fenced.FormatTime(fence.ObservedAt),
	}, nil
}

func nonNilLinks(v []IssueLink) []IssueLink {
	if v == nil {
		return []IssueLink{}
	}
	return v
}

func nonNilExternal(v []ExternalLink) []ExternalLink {
	if v == nil {
		return []ExternalLink{}
	}
	return v
}
