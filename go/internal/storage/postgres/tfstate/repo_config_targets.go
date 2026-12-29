// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	tfstatebackend "github.com/eshu-hq/eshu/go/internal/tfstate/resolver"
)

// RepoTerraformBackendTarget identifies one declared Terraform backend scope
// target in canonical state_snapshot:<backend>:<ScopeLocatorHash> form.
type RepoTerraformBackendTarget struct {
	ScopeID     string `json:"scope_id"`
	BackendKind string `json:"backend_kind"`
	LocatorHash string `json:"locator_hash"`
}

// RepoReopenFingerprintState captures one repository scope's persisted
// Terraform config fingerprint and prior declared backend targets.
type RepoReopenFingerprintState struct {
	ConfigFingerprint string
	BackendTargets    []RepoTerraformBackendTarget
}

// ScopeIDsForTargets returns the deduplicated sorted state_snapshot:* scope IDs
// in targets.
func ScopeIDsForTargets(targets []RepoTerraformBackendTarget) []string {
	normalized := NormalizeRepoBackendTargets(targets)
	if len(normalized) == 0 {
		return nil
	}
	out := make([]string, 0, len(normalized))
	for _, target := range normalized {
		out = append(out, target.ScopeID)
	}
	return out
}

// NormalizeRepoBackendTargets trims, validates, deduplicates, and sorts backend
// targets deterministically by scope_id.
func NormalizeRepoBackendTargets(targets []RepoTerraformBackendTarget) []RepoTerraformBackendTarget {
	if len(targets) == 0 {
		return nil
	}
	seen := make(map[string]RepoTerraformBackendTarget, len(targets))
	for _, target := range targets {
		norm := RepoTerraformBackendTarget{
			ScopeID:     strings.TrimSpace(target.ScopeID),
			BackendKind: strings.TrimSpace(target.BackendKind),
			LocatorHash: strings.TrimSpace(target.LocatorHash),
		}
		if norm.ScopeID == "" || norm.BackendKind == "" || norm.LocatorHash == "" {
			continue
		}
		seen[norm.ScopeID] = norm
	}
	if len(seen) == 0 {
		return nil
	}
	out := make([]RepoTerraformBackendTarget, 0, len(seen))
	for _, target := range seen {
		out = append(out, target)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].ScopeID < out[j].ScopeID
	})
	return out
}

// MergeRepoBackendTargets returns the sorted union of prior and current
// declared backend targets so deleted or moved backends are re-evaluated.
func MergeRepoBackendTargets(prior, current []RepoTerraformBackendTarget) []RepoTerraformBackendTarget {
	combined := make([]RepoTerraformBackendTarget, 0, len(prior)+len(current))
	combined = append(combined, prior...)
	combined = append(combined, current...)
	return NormalizeRepoBackendTargets(combined)
}

// EncodeRepoBackendTargets encodes normalized targets into a canonical JSON
// array suitable for config_state_drift_repo_reopen_fingerprints.backend_targets.
func EncodeRepoBackendTargets(targets []RepoTerraformBackendTarget) ([]byte, error) {
	normalized := NormalizeRepoBackendTargets(targets)
	if len(normalized) == 0 {
		return []byte("[]"), nil
	}
	return json.Marshal(normalized)
}

// DecodeRepoBackendTargets decodes persisted JSON backend targets.
func DecodeRepoBackendTargets(raw []byte) ([]RepoTerraformBackendTarget, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	var decoded []RepoTerraformBackendTarget
	if err := json.Unmarshal(trimmed, &decoded); err != nil {
		return nil, fmt.Errorf("decode repo reopen backend_targets: %w", err)
	}
	return NormalizeRepoBackendTargets(decoded), nil
}

// ReadRepoReopenFingerprint reads the persisted fingerprint and backend targets
// for scopeID, returning ok=false when no row exists.
func ReadRepoReopenFingerprint(ctx context.Context, q db.Queryer, scopeID string) (RepoReopenFingerprintState, bool, error) {
	rows, err := q.QueryContext(ctx, SelectRepoReopenFingerprintQuery, scopeID)
	if err != nil {
		return RepoReopenFingerprintState{}, false, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return RepoReopenFingerprintState{}, false, rows.Err()
	}
	var state RepoReopenFingerprintState
	var rawTargets []byte
	if err := rows.Scan(&state.ConfigFingerprint, &rawTargets); err != nil {
		return RepoReopenFingerprintState{}, false, err
	}
	if err := rows.Err(); err != nil {
		return RepoReopenFingerprintState{}, false, err
	}
	targets, err := DecodeRepoBackendTargets(rawTargets)
	if err != nil {
		return RepoReopenFingerprintState{}, false, err
	}
	state.BackendTargets = targets
	return state, true, nil
}

// RepoReopenTargetEvaluation holds the active state_snapshot:* scopes selected
// for reopen/enqueue plus counts of ambiguous or foreign-unowned targets skipped.
type RepoReopenTargetEvaluation struct {
	Selected         []ActiveStateSnapshotTarget
	AmbiguousSkipped int
	UnownedSkipped   int
}

type preloadedBatchBackendQuery struct {
	grouped map[tfstatebackend.BackendLocatorKey][]tfstatebackend.TerraformBackendRow
}

func (q preloadedBatchBackendQuery) ListTerraformBackendsByLocator(
	_ context.Context,
	backendKind string,
	locatorHash string,
) ([]tfstatebackend.TerraformBackendRow, error) {
	return q.grouped[tfstatebackend.BackendLocatorKey{BackendKind: backendKind, LocatorHash: locatorHash}], nil
}

func (q preloadedBatchBackendQuery) ListTerraformBackendsByLocators(
	_ context.Context,
	keys []tfstatebackend.BackendLocatorKey,
) (map[tfstatebackend.BackendLocatorKey][]tfstatebackend.TerraformBackendRow, error) {
	out := make(map[tfstatebackend.BackendLocatorKey][]tfstatebackend.TerraformBackendRow, len(keys))
	for _, key := range keys {
		out[key] = q.grouped[key]
	}
	return out, nil
}

// EvaluateRepoReopenTargets resolves unique ownership for active state_snapshot
// targets using one preloaded canonical map and selects uniquely owned targets
// plus targets previously declared by repoScopeID that were just removed.
func EvaluateRepoReopenTargets(
	ctx context.Context,
	repoScopeID string,
	activeTargets []ActiveStateSnapshotTarget,
	priorTargets []RepoTerraformBackendTarget,
	currentTargets []RepoTerraformBackendTarget,
	groupedCanonical map[tfstatebackend.BackendLocatorKey][]tfstatebackend.TerraformBackendRow,
) (RepoReopenTargetEvaluation, error) {
	unionTargets := MergeRepoBackendTargets(priorTargets, currentTargets)
	targetByScope := make(map[string]RepoTerraformBackendTarget, len(unionTargets))
	for _, t := range unionTargets {
		targetByScope[t.ScopeID] = t
	}
	currentByScope := make(map[string]struct{}, len(currentTargets))
	for _, t := range currentTargets {
		currentByScope[t.ScopeID] = struct{}{}
	}
	priorByScope := make(map[string]struct{}, len(priorTargets))
	for _, t := range priorTargets {
		priorByScope[t.ScopeID] = struct{}{}
	}

	keys := make([]tfstatebackend.BackendLocatorKey, 0, len(activeTargets))
	for _, active := range activeTargets {
		if b, ok := targetByScope[active.ScopeID]; ok {
			keys = append(keys, tfstatebackend.BackendLocatorKey{BackendKind: b.BackendKind, LocatorHash: b.LocatorHash})
		}
	}
	resolutions, err := tfstatebackend.NewResolver(preloadedBatchBackendQuery{grouped: groupedCanonical}).ResolveConfigCommitsForBackends(ctx, keys)
	if err != nil {
		return RepoReopenTargetEvaluation{}, fmt.Errorf("resolve batch ownership for state snapshots: %w", err)
	}

	var out RepoReopenTargetEvaluation
	for _, active := range activeTargets {
		b, ok := targetByScope[active.ScopeID]
		if !ok {
			continue
		}
		res := resolutions[tfstatebackend.BackendLocatorKey{BackendKind: b.BackendKind, LocatorHash: b.LocatorHash}]
		_, inCurrent := currentByScope[active.ScopeID]
		_, inPrior := priorByScope[active.ScopeID]
		removedByRepo := inPrior && !inCurrent

		switch {
		case res.Err == nil && strings.TrimSpace(res.Anchor.ScopeID) == repoScopeID:
		case removedByRepo && (res.Err == nil || errors.Is(res.Err, tfstatebackend.ErrNoConfigRepoOwnsBackend)):
		case errors.Is(res.Err, tfstatebackend.ErrAmbiguousBackendOwner):
			out.AmbiguousSkipped++
			continue
		case res.Err == nil || errors.Is(res.Err, tfstatebackend.ErrNoConfigRepoOwnsBackend):
			out.UnownedSkipped++
			continue
		default:
			return RepoReopenTargetEvaluation{}, fmt.Errorf("resolve unique ownership for state snapshot %q: %w", active.ScopeID, res.Err)
		}
		out.Selected = append(out.Selected, active)
	}
	return out, nil
}

// PersistRepoReopenFingerprintInTx upserts or clears the repository fingerprint
// row fenced on ingestion_scopes.active_generation_id = generationID.
func PersistRepoReopenFingerprintInTx(
	ctx context.Context,
	tx db.ExecQueryer,
	scopeID string,
	generationID string,
	summary RepoTerraformConfigSummary,
	now time.Time,
) (int64, error) {
	if !summary.HasTerraformConfig {
		return ExecTxRowsAffected(ctx, tx, fmt.Sprintf("clear config_state_drift repo reopen fingerprint for %q", scopeID), DeleteRepoReopenFingerprintQuery, scopeID, generationID)
	}
	targetsJSON, err := EncodeRepoBackendTargets(summary.Backends)
	if err != nil {
		return 0, fmt.Errorf("encode config_state_drift repo backend_targets for %q: %w", scopeID, err)
	}
	return ExecTxRowsAffected(ctx, tx, fmt.Sprintf("upsert config_state_drift repo reopen fingerprint for %q", scopeID), UpsertRepoReopenFingerprintQuery, scopeID, generationID, summary.ConfigFingerprint, string(targetsJSON), now)
}

// ExecTxRowsAffected executes one DML statement and always propagates RowsAffected errors.
func ExecTxRowsAffected(ctx context.Context, tx db.ExecQueryer, action string, query string, args ...any) (int64, error) {
	res, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", action, err)
	}
	affected, rowsErr := res.RowsAffected()
	if rowsErr != nil {
		return 0, fmt.Errorf("%s: rows affected: %w", action, rowsErr)
	}
	return affected, nil
}

// LocatorKeysForActiveTargets extracts the (backend_kind, locator_hash) keys
// matching activeTargets from unionTargets.
func LocatorKeysForActiveTargets(unionTargets []RepoTerraformBackendTarget, activeTargets []ActiveStateSnapshotTarget) []tfstatebackend.BackendLocatorKey {
	byScope := make(map[string]RepoTerraformBackendTarget, len(unionTargets))
	for _, target := range unionTargets {
		byScope[target.ScopeID] = target
	}
	keys := make([]tfstatebackend.BackendLocatorKey, 0, len(activeTargets))
	for _, active := range activeTargets {
		if b, ok := byScope[active.ScopeID]; ok {
			keys = append(keys, tfstatebackend.BackendLocatorKey{BackendKind: b.BackendKind, LocatorHash: b.LocatorHash})
		}
	}
	return keys
}
