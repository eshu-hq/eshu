// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

var scanningAlertsSpec = tableSpec{
	table: TableSecurityScanningAlerts,
	keys:  []string{"scope_id", "alert_kind", "provider", "repository_id", "alert_key"},
	columns: []column{
		{"scope_id", colText},
		{"alert_kind", colText},
		{"provider", colText},
		{"repository_id", colText},
		{"alert_key", colText},
		{"generation_id", colText},
		{"fencing_token", colBigint},
		{"fact_id", colText},
		{"provider_repository_id", colText},
		{"repository_name", colText},
		{"provider_alert_id", colText},
		{"provider_alert_number", colNullBigint},
		{"state", colText},
		{"severity", colText},
		{"rule_id", colText},
		{"rule_name", colText},
		{"rule_severity", colText},
		{"cwes", colTextArray},
		{"tool_name", colText},
		{"tool_version", colText},
		{"category", colText},
		{"dismissed_reason", colText},
		{"secret_type", colText},
		{"secret_type_display_name", colText},
		{"validity", colText},
		{"resolution", colText},
		{"push_protection_bypassed", colNullBool},
		{"publicly_leaked", colNullBool},
		{"multi_repo", colNullBool},
		{"location_type", colText},
		{"file_path", colText},
		{"start_line", colNullBigint},
		{"end_line", colNullBigint},
		{"commit_sha", colText},
		{"ref", colText},
		{"source_url", colText},
		{"provider_created_at", colNullTimestamp},
		{"provider_updated_at", colNullTimestamp},
		{"closed_at", colNullTimestamp},
		{"observed_at", colTimestamp},
	},
}

// UpsertScanningAlerts applies one scope generation's code and secret
// scanning alerts in a single transaction under the scope's
// security_scanning_alerts_current lock. Alerts are provider state that
// changes in place (open, dismissed, fixed, resolved), so the write upserts
// under the fencing guard and deletes only on tombstone evidence; it never
// prunes absent rows, which keeps it correct when one generation's alerts are
// projected by several bounded reducer partitions. A write whose generation
// is no longer the scope's active generation changes nothing and reports
// Superseded.
//
// An alert the reducer canonicalized carries its pre-canonicalization
// repository_id as SupersededRepositoryID (#12784). Before the upserts, in
// the same transaction, the write deletes the alert's row under that alias
// key when the alert's fence outranks or equals the stored row's, so a row
// projected before canonicalization never survives as a duplicate and a
// stale write never deletes a newer row; those deletions count as Pruned. A
// canonicalized tombstone deletes both keys, counted as Deleted. Replaying a
// write finds no alias rows left and prunes nothing.
func (s *Store) UpsertScanningAlerts(ctx context.Context, write ScanningAlertWrite) (WriteResult, error) {
	if err := requireIdentity(TableSecurityScanningAlerts, write.ScopeID, write.GenerationID); err != nil {
		return WriteResult{}, err
	}
	alerts, err := normalizeScanningAlerts(write.Alerts, write.GenerationID)
	if err != nil {
		return WriteResult{}, err
	}
	aliases := supersededAliasRows(write.Alerts, write.GenerationID)
	deletions, err := scanningAlertDeletionRows(write.Deletions, write.GenerationID)
	if err != nil {
		return WriteResult{}, err
	}
	var table TableResult
	superseded, err := s.scopeTx(ctx, "supply_chain_read_models.upsert_scanning_alerts", TableSecurityScanningAlerts,
		write.ScopeID, write.GenerationID, func(ctx context.Context, tx db.ExecQueryer) error {
			// Aliases go first: should an alias key also be a live key of
			// this write (one fact resolved, another not), the live row the
			// upsert writes survives.
			pruned, err := execDeletes(ctx, tx, scanningAlertsSpec, write.ScopeID, aliases)
			if err != nil {
				return fmt.Errorf("prune superseded scanning alert aliases: %w", err)
			}
			table.Pruned = pruned
			rows := make([][]string, len(alerts))
			for i, a := range alerts {
				rows[i] = scanningAlertRow(write, a)
			}
			upserted, err := execUpserts(ctx, tx, scanningAlertsSpec, rows)
			if err != nil {
				return err
			}
			table.Upserted = upserted
			table.StaleSkipped = int64(len(alerts)) - upserted
			table.Deleted, err = execDeletes(ctx, tx, scanningAlertsSpec, write.ScopeID, deletions)
			return err
		})
	if err != nil {
		return WriteResult{}, err
	}
	if superseded {
		return WriteResult{Superseded: true, Tables: map[string]TableResult{
			TableSecurityScanningAlerts: {StaleSkipped: int64(len(alerts))},
		}}, nil
	}
	return WriteResult{Tables: map[string]TableResult{TableSecurityScanningAlerts: table}}, nil
}

// scanningAlertDeletionRows renders tombstones as deleteSQL rows: each
// deletion's own key, then its superseded alias key when it carries one
// distinct from RepositoryID, both under the deletion's fence.
func scanningAlertDeletionRows(in []ScanningAlertDeletion, generationID string) ([][]string, error) {
	rows := make([][]string, 0, len(in))
	for _, d := range in {
		key, err := normalizeAlertKey(d.ScanningAlertKey)
		if err != nil {
			return nil, err
		}
		if err := requireFence(TableSecurityScanningAlerts, alertKeyString(key), d.Fence); err != nil {
			return nil, err
		}
		cells := fenceCells(d.Fence, generationID)
		rows = append(rows, append([]string{key.AlertKind, key.Provider, key.RepositoryID, key.AlertKey}, cells...))
		if alias := strings.TrimSpace(d.SupersededRepositoryID); alias != "" && alias != key.RepositoryID {
			rows = append(rows, append([]string{key.AlertKind, key.Provider, alias, key.AlertKey}, cells...))
		}
	}
	return rows, nil
}

// supersededAliasRows renders one deleteSQL row per pre-canonicalization
// alias key among alerts (already validated by normalizeScanningAlerts):
// the alert's kind, provider, SupersededRepositoryID, and alert key, under
// the alert's fence. Alerts without an alias, or whose alias is their own
// repository_id, yield none. Rows are deduplicated by alias key keeping the
// fencing winner and sorted for a stable row-lock order.
func supersededAliasRows(alerts []ScanningAlert, generationID string) [][]string {
	type alias struct {
		key   ScanningAlertKey
		fence Fence
	}
	byKey := map[string]alias{}
	for _, a := range alerts {
		repo := strings.TrimSpace(a.SupersededRepositoryID)
		if repo == "" || repo == strings.TrimSpace(a.RepositoryID) {
			continue
		}
		key := ScanningAlertKey{
			AlertKind: strings.TrimSpace(a.AlertKind), Provider: strings.TrimSpace(a.Provider),
			RepositoryID: repo, AlertKey: strings.TrimSpace(a.AlertKey),
		}
		f := a.orGeneration(generationID)
		k := alertKeyString(key)
		if existing, ok := byKey[k]; ok && !f.newerOrEqual(existing.fence) {
			continue
		}
		byKey[k] = alias{key: key, fence: f}
	}
	keys := make([]string, 0, len(byKey))
	for k := range byKey {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	rows := make([][]string, 0, len(keys))
	for _, k := range keys {
		a := byKey[k]
		rows = append(rows, append([]string{a.key.AlertKind, a.key.Provider, a.key.RepositoryID, a.key.AlertKey},
			fenceCells(a.fence, generationID)...))
	}
	return rows
}

func scanningAlertRow(write ScanningAlertWrite, a ScanningAlert) []string {
	return []string{
		write.ScopeID, a.AlertKind, a.Provider,
		a.RepositoryID, a.AlertKey, a.orGeneration(write.GenerationID).GenerationID,
		formatToken(a.Token), a.FactID, a.ProviderRepositoryID,
		a.RepositoryName, a.ProviderAlertID, formatOptionalInt(a.ProviderAlertNumber),
		a.State, a.Severity, a.RuleID,
		a.RuleName, a.RuleSeverity, jsonStrings(a.CWEs),
		a.ToolName, a.ToolVersion, a.Category,
		a.DismissedReason, a.SecretType, a.SecretTypeDisplayName,
		a.Validity, a.Resolution, formatOptionalBool(a.PushProtectionBypassed),
		formatOptionalBool(a.PubliclyLeaked), formatOptionalBool(a.MultiRepo), a.LocationType,
		a.FilePath, formatOptionalInt(a.StartLine), formatOptionalInt(a.EndLine),
		a.CommitSHA, a.Ref, a.SourceURL,
		formatOptionalTime(a.ProviderCreatedAt), formatOptionalTime(a.ProviderUpdatedAt),
		formatOptionalTime(a.ClosedAt), formatTime(a.ObservedAt),
	}
}

func alertKeyString(k ScanningAlertKey) string {
	return k.AlertKind + "\x00" + k.Provider + "\x00" + k.RepositoryID + "\x00" + k.AlertKey
}

func normalizeAlertKey(k ScanningAlertKey) (ScanningAlertKey, error) {
	k.AlertKind = strings.TrimSpace(k.AlertKind)
	k.Provider = strings.TrimSpace(k.Provider)
	k.RepositoryID = strings.TrimSpace(k.RepositoryID)
	k.AlertKey = strings.TrimSpace(k.AlertKey)
	if k.AlertKind != AlertKindCodeScanning && k.AlertKind != AlertKindSecretScanning {
		return k, fmt.Errorf("%s alert_kind %q is not %q or %q", TableSecurityScanningAlerts, k.AlertKind, AlertKindCodeScanning, AlertKindSecretScanning)
	}
	if k.RepositoryID == "" || k.AlertKey == "" {
		return k, fmt.Errorf("%s row requires repository_id and alert_key", TableSecurityScanningAlerts)
	}
	return k, nil
}

// normalizeScanningAlerts validates identity, deduplicates by key keeping the
// fencing winner (an empty fence generation is generationID), and sorts by
// key for a stable row-lock order.
func normalizeScanningAlerts(in []ScanningAlert, generationID string) ([]ScanningAlert, error) {
	byKey := make(map[string]ScanningAlert, len(in))
	for _, a := range in {
		key, err := normalizeAlertKey(ScanningAlertKey{AlertKind: a.AlertKind, Provider: a.Provider, RepositoryID: a.RepositoryID, AlertKey: a.AlertKey})
		if err != nil {
			return nil, err
		}
		a.AlertKind, a.Provider, a.RepositoryID, a.AlertKey = key.AlertKind, key.Provider, key.RepositoryID, key.AlertKey
		k := alertKeyString(key)
		if err := requireFence(TableSecurityScanningAlerts, k, a.Fence); err != nil {
			return nil, err
		}
		a.Fence = a.orGeneration(generationID)
		if existing, ok := byKey[k]; ok && !a.newerOrEqual(existing.Fence) {
			continue
		}
		byKey[k] = a
	}
	keys := make([]string, 0, len(byKey))
	for k := range byKey {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]ScanningAlert, 0, len(keys))
	for _, k := range keys {
		out = append(out, byKey[k])
	}
	return out, nil
}
