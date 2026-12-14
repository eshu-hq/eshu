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

var inventoryTable = fenced.Table{
	Name: Table,
	Keys: []string{"scope_id", "entity_kind", "entity_key"},
	Columns: []fenced.Column{
		{Name: "scope_id"},
		{Name: "entity_kind"},
		{Name: "entity_key"},
		{Name: "generation_id"},
		{Name: "fencing_token", Type: fenced.Bigint},
		{Name: "fact_id"},
		{Name: "vault_cluster_id"},
		{Name: "namespace"},
		{Name: "mount_path"},
		{Name: "auth_method"},
		{Name: "engine_type"},
		{Name: "role_name"},
		{Name: "policy_name"},
		{Name: "kv_path"},
		{Name: "group_name"},
		{Name: "entity_name"},
		{Name: "alias_name"},
		{Name: "capabilities", Type: fenced.TextArray},
		{Name: "policy_names", Type: fenced.TextArray},
		{Name: "bound_service_account_join_keys", Type: fenced.TextArray},
		{Name: "bound_service_accounts", Type: fenced.TextArray},
		{Name: "bound_namespaces", Type: fenced.TextArray},
		{Name: "configured_roles", Type: fenced.TextArray},
		{Name: "rules", Type: fenced.JSONB},
		{Name: "rule_count", Type: fenced.Integer},
		{Name: "metadata", Type: fenced.JSONB},
		{Name: "observed_at", Type: fenced.Timestamp},
	},
	RowUpdatedColumn: "updated_at",
}

// pruneSnapshotSQL removes the scope's rows a complete snapshot no longer
// lists. A row is pruned only when the snapshot fence ($2-$4) strictly
// outranks it under the generation-aware rule, so a late retry of an older
// snapshot never deletes rows a newer generation wrote. The primary key
// (scope_id, entity_kind, entity_key) serves the scope scan and the keep-list
// anti-join.
var pruneSnapshotSQL = `
DELETE FROM vault_inventory_current AS t
WHERE t.scope_id = $1
  AND NOT EXISTS (
      SELECT 1
      FROM UNNEST($5::text[], $6::text[]) AS k(entity_kind, entity_key)
      WHERE k.entity_kind = t.entity_kind
        AND k.entity_key = t.entity_key
  )
  AND ` + fenced.WinsSQL("t.generation_id", "t.fencing_token", "t.observed_at",
	"$2::text", "$3::text::bigint", "$4::text::timestamptz", false)

// Store persists vault_inventory_current.
type Store struct {
	DB db.ExecQueryer
}

// NewStore builds a Store over database.
func NewStore(database db.ExecQueryer) *Store {
	return &Store{DB: database}
}

// Replace applies one scope generation's Vault inventory in a single
// transaction under the scope's vault_inventory_current advisory lock: it
// upserts every entry under the generation-aware fence, deletes tombstoned
// entries under the same fence, and, when the write is a complete snapshot,
// prunes the scope's rows the snapshot no longer lists. A write whose
// generation is no longer the scope's active generation changes nothing and
// reports Superseded. Retrying the same write converges to the same rows.
func (s *Store) Replace(ctx context.Context, write Write) (Result, error) {
	if err := fenced.RequireIdentity(Table, write.ScopeID, write.GenerationID); err != nil {
		return Result{}, err
	}
	entries, err := normalizeEntries(write.Entries, write.GenerationID)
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
	rows := make([][]string, len(entries))
	for i, e := range entries {
		if rows[i], err = entryRow(write, e); err != nil {
			return Result{}, err
		}
	}
	if s == nil || s.DB == nil {
		return Result{}, fmt.Errorf("%s store database is required", Table)
	}
	var result Result
	superseded, err := fenced.ScopeTx(ctx, s.DB, "vault_inventory_current.replace", Table,
		write.ScopeID, write.GenerationID, func(ctx context.Context, tx db.ExecQueryer) error {
			upserted, err := fenced.ExecUpserts(ctx, tx, inventoryTable, rows)
			if err != nil {
				return err
			}
			result.Upserted = upserted
			result.StaleSkipped = int64(len(rows)) - upserted
			if result.Deleted, err = fenced.ExecDeletes(ctx, tx, inventoryTable, write.ScopeID, deletions); err != nil {
				return err
			}
			if write.Snapshot == nil {
				return nil
			}
			result.Pruned, err = execPrune(ctx, tx, write, entries)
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
	if !k.EntityKind.Known() {
		return fmt.Errorf("%s row has unknown entity_kind %q", Table, k.EntityKind)
	}
	if strings.TrimSpace(k.EntityKey) == "" {
		return fmt.Errorf("%s %s row requires entity_key", Table, k.EntityKind)
	}
	return nil
}

func keyString(k Key) string { return string(k.EntityKind) + "\x00" + k.EntityKey }

// normalizeEntries validates every entry and keeps, per key, the entry with
// the winning fence, so one statement never touches the same row twice. The
// result is sorted by key. Each fence's empty GenerationID resolves to
// generationID (the write's own) before fences are ranked, so the dedupe
// picks the winner the SQL fencing guard would.
func normalizeEntries(entries []Entry, generationID string) ([]Entry, error) {
	byKey := make(map[string]Entry, len(entries))
	for _, e := range entries {
		if err := validateKey(e.Key); err != nil {
			return nil, err
		}
		if err := fenced.RequireFence(Table, e.EntityKey, e.Fence); err != nil {
			return nil, err
		}
		e.Fence = e.OrGeneration(generationID)
		k := keyString(e.Key)
		if prior, ok := byKey[k]; ok && !e.After(prior.Fence) {
			continue
		}
		byKey[k] = e
	}
	out := make([]Entry, 0, len(byKey))
	for _, e := range byKey {
		out = append(out, e)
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
		if err := fenced.RequireFence(Table, d.EntityKey, d.Fence); err != nil {
			return nil, err
		}
		rows = append(rows, append([]string{string(d.EntityKind), d.EntityKey}, d.Cells(generationID)...))
	}
	return rows, nil
}

func entryRow(write Write, e Entry) ([]string, error) {
	rules := e.Rules
	if rules == nil {
		rules = []Rule{}
	}
	rulesJSON, err := fenced.JSONValue(rules, "[]")
	if err != nil {
		return nil, err
	}
	metadataJSON, err := fenced.JSONValue(e.Metadata, "{}")
	if err != nil {
		return nil, err
	}
	fence := e.OrGeneration(write.GenerationID)
	return []string{
		write.ScopeID, string(e.EntityKind), e.EntityKey,
		fence.GenerationID, fenced.FormatInt(fence.Token), e.FactID,
		e.VaultClusterID, e.Namespace, e.MountPath,
		e.AuthMethod, e.EngineType, e.RoleName,
		e.PolicyName, e.KVPath, e.GroupName,
		e.EntityName, e.AliasName, fenced.JSONStrings(e.Capabilities),
		fenced.JSONStrings(e.PolicyNames), fenced.JSONStrings(e.BoundServiceAccountJoinKeys), fenced.JSONStrings(e.BoundServiceAccounts),
		fenced.JSONStrings(e.BoundNamespaces), fenced.JSONStrings(e.ConfiguredRoles), rulesJSON,
		fenced.FormatInt(int64(e.RuleCount)), metadataJSON, fenced.FormatTime(fence.ObservedAt),
	}, nil
}

func execPrune(ctx context.Context, exec db.Executor, write Write, entries []Entry) (int64, error) {
	cells := write.Snapshot.Cells(write.GenerationID)
	kinds := make([]string, len(entries))
	keys := make([]string, len(entries))
	for i, e := range entries {
		kinds[i], keys[i] = string(e.EntityKind), e.EntityKey
	}
	res, err := exec.ExecContext(ctx, pruneSnapshotSQL, write.ScopeID, cells[0], cells[1], cells[2],
		array.StringArray(kinds), array.StringArray(keys))
	if err != nil {
		return 0, fmt.Errorf("prune %s snapshot: %w", Table, err)
	}
	pruned, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("read %s prune row count: %w", Table, err)
	}
	return pruned, nil
}
