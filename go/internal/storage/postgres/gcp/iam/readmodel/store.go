// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fenced"
)

var bindingsTable = fenced.Table{
	Name: Table,
	Keys: []string{"scope_id", "binding_key"},
	Columns: []fenced.Column{
		{Name: "scope_id"},
		{Name: "binding_key"},
		{Name: "generation_id"},
		{Name: "fencing_token", Type: fenced.Bigint},
		{Name: "fact_id"},
		{Name: "full_resource_name"},
		{Name: "asset_type"},
		{Name: "project_id"},
		{Name: "role"},
		{Name: "condition_present", Type: fenced.NullBool},
		{Name: "condition_fingerprint"},
		{Name: "etag_fingerprint"},
		{Name: "members", Type: fenced.JSONB},
		{Name: "member_principals", Type: fenced.TextArray},
		{Name: "observed_at", Type: fenced.Timestamp},
	},
	RowUpdatedColumn: "updated_at",
}

// pruneSnapshotSQL removes the scope's rows a complete snapshot no longer
// lists. A row is pruned only when the snapshot fence ($2-$4) strictly
// outranks it under the generation-aware rule, so a late retry of an older
// snapshot never deletes rows a newer generation wrote. The primary key
// (scope_id, binding_key) serves the scope scan and the keep-list anti-join.
var pruneSnapshotSQL = `
DELETE FROM gcp_iam_bindings_current AS t
WHERE t.scope_id = $1
  AND NOT EXISTS (
      SELECT 1
      FROM UNNEST($5::text[]) AS k(binding_key)
      WHERE k.binding_key = t.binding_key
  )
  AND ` + fenced.WinsSQL("t.generation_id", "t.fencing_token", "t.observed_at",
	"$2::text", "$3::text::bigint", "$4::text::timestamptz", false)

// Store persists gcp_iam_bindings_current.
type Store struct {
	DB db.ExecQueryer
}

// NewStore builds a Store over database.
func NewStore(database db.ExecQueryer) *Store {
	return &Store{DB: database}
}

// Replace applies one scope generation's IAM bindings in a single transaction
// under the scope's gcp_iam_bindings_current advisory lock: it upserts every
// binding under the generation-aware fence, deletes tombstoned bindings under
// the same fence, and, when the write is a complete snapshot, prunes the
// scope's rows the snapshot no longer lists. A write whose generation is no
// longer the scope's active generation changes nothing and reports
// Superseded. Retrying the same write converges to the same rows.
func (s *Store) Replace(ctx context.Context, write Write) (Result, error) {
	if err := fenced.RequireIdentity(Table, write.ScopeID, write.GenerationID); err != nil {
		return Result{}, err
	}
	bindings, err := normalizeBindings(write.Bindings, write.GenerationID)
	if err != nil {
		return Result{}, err
	}
	deletions, err := deletionRows(write.Deletions, write.GenerationID)
	if err != nil {
		return Result{}, err
	}
	if write.Snapshot != nil {
		if err := fenced.RequireFence(Table, "snapshot", *write.Snapshot); err != nil {
			return Result{}, err
		}
	}
	rows := make([][]string, len(bindings))
	for i, b := range bindings {
		if rows[i], err = bindingRow(write, b); err != nil {
			return Result{}, err
		}
	}
	if s == nil || s.DB == nil {
		return Result{}, fmt.Errorf("%s store database is required", Table)
	}
	var result Result
	superseded, err := fenced.ScopeTx(ctx, s.DB, "gcp_iam_bindings_current.replace", Table,
		write.ScopeID, write.GenerationID, func(ctx context.Context, tx db.ExecQueryer) error {
			upserted, err := fenced.ExecUpserts(ctx, tx, bindingsTable, rows)
			if err != nil {
				return err
			}
			result.Upserted = upserted
			result.StaleSkipped = int64(len(rows)) - upserted
			if result.Deleted, err = fenced.ExecDeletes(ctx, tx, bindingsTable, write.ScopeID, deletions); err != nil {
				return err
			}
			if write.Snapshot == nil {
				return nil
			}
			result.Pruned, err = execPrune(ctx, tx, write, bindings)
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

func validateBinding(b Binding) error {
	switch {
	case strings.TrimSpace(b.BindingKey) == "":
		return fmt.Errorf("%s row requires binding_key", Table)
	case strings.TrimSpace(b.FullResourceName) == "":
		return fmt.Errorf("%s row %s requires full_resource_name", Table, b.BindingKey)
	case strings.TrimSpace(b.AssetType) == "":
		return fmt.Errorf("%s row %s requires asset_type", Table, b.BindingKey)
	case strings.TrimSpace(b.Role) == "":
		return fmt.Errorf("%s row %s requires role", Table, b.BindingKey)
	case len(b.Members) == 0:
		return fmt.Errorf("%s row %s requires at least one member", Table, b.BindingKey)
	}
	for _, p := range b.MemberPrincipals {
		if PersonalPrincipal(p) {
			return fmt.Errorf("%s row %s carries a personal member principal; only non-personal principals may be stored", Table, b.BindingKey)
		}
	}
	return fenced.RequireFence(Table, b.BindingKey, b.Fence)
}

// normalizeBindings validates every binding and keeps, per key, the binding
// with the winning fence, so one statement never touches the same row twice.
// The result is sorted by key. Each fence's empty GenerationID resolves to
// generationID (the write's own) before fences are ranked, so the dedupe
// picks the winner the SQL fencing guard would.
func normalizeBindings(bindings []Binding, generationID string) ([]Binding, error) {
	byKey := make(map[string]Binding, len(bindings))
	for _, b := range bindings {
		if err := validateBinding(b); err != nil {
			return nil, err
		}
		b.Fence = b.OrGeneration(generationID)
		if prior, ok := byKey[b.BindingKey]; ok && !b.After(prior.Fence) {
			continue
		}
		byKey[b.BindingKey] = b
	}
	out := make([]Binding, 0, len(byKey))
	for _, b := range byKey {
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].BindingKey < out[j].BindingKey })
	return out, nil
}

func deletionRows(deletions []Deletion, generationID string) ([][]string, error) {
	rows := make([][]string, 0, len(deletions))
	for _, d := range deletions {
		if strings.TrimSpace(d.BindingKey) == "" {
			return nil, fmt.Errorf("%s deletion requires binding_key", Table)
		}
		if err := fenced.RequireFence(Table, d.BindingKey, d.Fence); err != nil {
			return nil, err
		}
		rows = append(rows, append([]string{d.BindingKey}, d.Cells(generationID)...))
	}
	return rows, nil
}

// sortedDistinct trims, drops blanks, dedupes, and sorts values, so the
// stored array is stable across replays.
func sortedDistinct(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, v := range values {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		if _, dup := seen[v]; dup {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

func bindingRow(write Write, b Binding) ([]string, error) {
	members := append([]Member(nil), b.Members...)
	sort.Slice(members, func(i, j int) bool {
		if members[i].MemberFingerprint != members[j].MemberFingerprint {
			return members[i].MemberFingerprint < members[j].MemberFingerprint
		}
		return members[i].MemberClass < members[j].MemberClass
	})
	membersJSON, err := fenced.JSONValue(members, "[]")
	if err != nil {
		return nil, err
	}
	fence := b.OrGeneration(write.GenerationID)
	return []string{
		write.ScopeID, b.BindingKey, fence.GenerationID,
		fenced.FormatInt(fence.Token), b.FactID, strings.TrimSpace(b.FullResourceName),
		strings.TrimSpace(b.AssetType), strings.TrimSpace(b.ProjectID), strings.TrimSpace(b.Role),
		fenced.FormatOptionalBool(b.ConditionPresent), strings.TrimSpace(b.ConditionFingerprint), strings.TrimSpace(b.EtagFingerprint),
		membersJSON, fenced.JSONStrings(sortedDistinct(b.MemberPrincipals)), fenced.FormatTime(fence.ObservedAt),
	}, nil
}

func execPrune(ctx context.Context, exec db.Executor, write Write, bindings []Binding) (int64, error) {
	cells := write.Snapshot.Cells(write.GenerationID)
	keys := make([]string, len(bindings))
	for i, b := range bindings {
		keys[i] = b.BindingKey
	}
	res, err := exec.ExecContext(ctx, pruneSnapshotSQL, write.ScopeID, cells[0], cells[1], cells[2], array.StringArray(keys))
	if err != nil {
		return 0, fmt.Errorf("prune %s snapshot: %w", Table, err)
	}
	pruned, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("read %s prune row count: %w", Table, err)
	}
	return pruned, nil
}
