// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/collector/terraformstate"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

const repoTerraformConfigFingerprintDomain = "eshu.config_state_drift.repo_reopen.v1"

// Queries backing the repository Terraform config fingerprint gate and
// uniquely owned state_snapshot:* scope lookup (#12217).
var (
	SelectRepoActiveGenerationQuery  = `SELECT scope.active_generation_id FROM ingestion_scopes AS scope WHERE scope.scope_id = $1`
	SelectRepoReopenFingerprintQuery = `SELECT config_fingerprint FROM config_state_drift_repo_reopen_fingerprints WHERE scope_id = $1`
	SelectRepoLocalPathQuery         = `
SELECT COALESCE(repository.payload->>'local_path', repository.source_uri, '')
FROM ingestion_scopes AS scope
JOIN fact_records AS repository
  ON repository.scope_id = scope.scope_id
 AND repository.generation_id = scope.active_generation_id
WHERE scope.scope_id = $1
  AND repository.fact_kind = 'repository'
  AND repository.source_system = 'git'
  AND repository.is_tombstone = FALSE
ORDER BY repository.observed_at DESC, repository.fact_id DESC
LIMIT 1
`
	UpsertRepoReopenFingerprintQuery = `
INSERT INTO config_state_drift_repo_reopen_fingerprints (
    scope_id,
    generation_id,
    config_fingerprint,
    updated_at
)
SELECT $1, $2, $3, $4
WHERE EXISTS (
    SELECT 1
    FROM ingestion_scopes AS scope
    WHERE scope.scope_id = $1
      AND scope.active_generation_id = $2
)
ON CONFLICT (scope_id) DO UPDATE
SET generation_id = EXCLUDED.generation_id,
    config_fingerprint = EXCLUDED.config_fingerprint,
    updated_at = EXCLUDED.updated_at
WHERE EXISTS (
    SELECT 1
    FROM ingestion_scopes AS scope
    WHERE scope.scope_id = EXCLUDED.scope_id
      AND scope.active_generation_id = EXCLUDED.generation_id
)
`
	DeleteRepoReopenFingerprintQuery = `
DELETE FROM config_state_drift_repo_reopen_fingerprints
WHERE scope_id = $1
  AND EXISTS (
      SELECT 1
      FROM ingestion_scopes AS scope
      WHERE scope.scope_id = $1
        AND scope.active_generation_id = $2
  )
`
	SelectExistingConfigStateDriftWorkItemsQuery = `
SELECT work_item_id, status, cross_scope_replay_required
FROM fact_work_items
WHERE work_item_id = ANY($1::text[])
  AND stage = 'reducer'
  AND domain = 'config_state_drift'
`
	ListActiveMatchingStateSnapshotScopesQuery = fmt.Sprintf(`
SELECT scope.scope_id, scope.active_generation_id
FROM ingestion_scopes AS scope
WHERE scope.scope_id = ANY($1::text[])
  AND scope.scope_kind = '%s'
  AND scope.active_generation_id IS NOT NULL
ORDER BY scope.scope_id ASC
`, scope.KindStateSnapshot)
)

// ActiveRepoTerraformConfigForOverlayQuery reads one repository scope's active
// Terraform HCL config fact rows (backends, resources, variables, locals),
// following the deriveDeltaOverlayBaseQuery shape contract so the parent
// postgres package overlays delta-active generations over their base full
// generation (#12217). Scope ID binds at $1; base generation IDs bind at $2
// on the derived base query.
const ActiveRepoTerraformConfigForOverlayQuery = `
SELECT
    fact.fact_id AS fact_id,
    fact.scope_id AS scope_id,
    fact.generation_id AS generation_id,
    fact.stable_fact_key AS stable_fact_key,
    fact.is_tombstone AS is_tombstone,
    COALESCE(fact.payload->>'repo_id', '') AS repo_id,
    COALESCE(fact.payload->>'relative_path', '') AS relative_path,
    jsonb_build_object(
        'terraform_backends', COALESCE(fact.payload->'parsed_file_data'->'terraform_backends', '[]'::jsonb),
        'terraform_resources', COALESCE(fact.payload->'parsed_file_data'->'terraform_resources', '[]'::jsonb),
        'terraform_variables', COALESCE(fact.payload->'parsed_file_data'->'terraform_variables', '[]'::jsonb),
        'terraform_locals', COALESCE(fact.payload->'parsed_file_data'->'terraform_locals', '[]'::jsonb)
    ) AS terraform_config_context,
    fact.observed_at AS observed_at
FROM fact_records AS fact
JOIN ingestion_scopes AS scope
  ON scope.scope_id = fact.scope_id
 AND scope.active_generation_id = fact.generation_id
JOIN scope_generations AS generation
  ON generation.scope_id = fact.scope_id
 AND generation.generation_id = fact.generation_id
WHERE fact.scope_id = $1
  AND fact.fact_kind = 'file'
  AND fact.source_system = 'git'
  AND fact.is_tombstone = FALSE
  AND generation.status = 'active'
  AND (
      CASE
        WHEN jsonb_typeof(fact.payload->'parsed_file_data'->'terraform_backends') = 'array'
        THEN jsonb_array_length(fact.payload->'parsed_file_data'->'terraform_backends')
        ELSE 0
      END
    + CASE
        WHEN jsonb_typeof(fact.payload->'parsed_file_data'->'terraform_resources') = 'array'
        THEN jsonb_array_length(fact.payload->'parsed_file_data'->'terraform_resources')
        ELSE 0
      END
    + CASE
        WHEN jsonb_typeof(fact.payload->'parsed_file_data'->'terraform_variables') = 'array'
        THEN jsonb_array_length(fact.payload->'parsed_file_data'->'terraform_variables')
        ELSE 0
      END
    + CASE
        WHEN jsonb_typeof(fact.payload->'parsed_file_data'->'terraform_locals') = 'array'
        THEN jsonb_array_length(fact.payload->'parsed_file_data'->'terraform_locals')
        ELSE 0
      END
  ) > 0
ORDER BY fact.observed_at ASC, fact.fact_id ASC
`

// RepoTerraformConfigRow carries one surviving Terraform-bearing file fact row
// from ActiveRepoTerraformConfigForOverlayQuery (after delta overlay merge).
type RepoTerraformConfigRow struct {
	RepoID        string
	RelativePath  string
	StableFactKey string
	Payload       []byte
}

// RepoTerraformBackendTarget identifies one declared Terraform backend scope
// target in canonical state_snapshot:<backend>:<ScopeLocatorHash> form.
type RepoTerraformBackendTarget struct {
	ScopeID     string
	BackendKind string
	LocatorHash string
}

// RepoTerraformConfigSummary summarizes one repository snapshot's effective
// TerraformBackend and TerraformResource fingerprint plus declared backend
// targets.
type RepoTerraformConfigSummary struct {
	HasTerraformConfig bool
	ConfigFingerprint  string
	Backends           []RepoTerraformBackendTarget
}

// ScopeIDs returns the deduplicated sorted state_snapshot:* scope IDs declared
// in this repository snapshot.
func (s RepoTerraformConfigSummary) ScopeIDs() []string {
	if len(s.Backends) == 0 {
		return nil
	}
	out := make([]string, 0, len(s.Backends))
	for _, target := range s.Backends {
		out = append(out, target.ScopeID)
	}
	return out
}

type repoTerraformConfigPayload struct {
	TerraformBackends  json.RawMessage `json:"terraform_backends"`
	TerraformResources json.RawMessage `json:"terraform_resources"`
	TerraformVariables json.RawMessage `json:"terraform_variables"`
	TerraformLocals    json.RawMessage `json:"terraform_locals"`
}

type repoTerraformFingerprintEntry struct {
	fileKey       string
	backendsJSON  string
	resourcesJSON string
}

// SummarizeRepoTerraformConfig deterministically fingerprints a repository
// snapshot's surviving TerraformBackend and TerraformResource facts and
// extracts its version-agnostic state_snapshot:* backend targets.
func SummarizeRepoTerraformConfig(
	repoLocalPath string,
	rows []RepoTerraformConfigRow,
) (RepoTerraformConfigSummary, error) {
	if len(rows) == 0 {
		return RepoTerraformConfigSummary{}, nil
	}

	contexts := map[string]TerraformBackendFactContext{}
	entries := make([]repoTerraformFingerprintEntry, 0, len(rows))

	for _, row := range rows {
		var payload repoTerraformConfigPayload
		if err := json.Unmarshal(row.Payload, &payload); err != nil {
			return RepoTerraformConfigSummary{}, fmt.Errorf("decode repo terraform config payload: %w", err)
		}

		backends, err := decodeNormalizedTerraformFactArray(payload.TerraformBackends)
		if err != nil {
			return RepoTerraformConfigSummary{}, fmt.Errorf("decode terraform_backends: %w", err)
		}
		resources, err := decodeNormalizedTerraformFactArray(payload.TerraformResources)
		if err != nil {
			return RepoTerraformConfigSummary{}, fmt.Errorf("decode terraform_resources: %w", err)
		}
		if len(backends) > 0 || len(resources) > 0 {
			backendsJSON, err := json.Marshal(backends)
			if err != nil {
				return RepoTerraformConfigSummary{}, fmt.Errorf("canonicalize terraform_backends: %w", err)
			}
			resourcesJSON, err := json.Marshal(resources)
			if err != nil {
				return RepoTerraformConfigSummary{}, fmt.Errorf("canonicalize terraform_resources: %w", err)
			}
			fileKey := strings.TrimSpace(row.RelativePath)
			if fileKey == "" {
				fileKey = strings.TrimSpace(row.StableFactKey)
			}
			entries = append(entries, repoTerraformFingerprintEntry{
				fileKey:       fileKey,
				backendsJSON:  string(backendsJSON),
				resourcesJSON: string(resourcesJSON),
			})
		}

		repoID := strings.TrimSpace(row.RepoID)
		if repoID != "" {
			backendCtx, err := DecodeTerraformBackendFactContext(row.Payload)
			if err != nil {
				return RepoTerraformConfigSummary{}, fmt.Errorf("decode terraform backend context for %q: %w", repoID, err)
			}
			contexts[repoID] = MergeTerraformBackendFactContext(contexts[repoID], backendCtx)
		}
	}

	repos := make([]string, 0, len(contexts))
	for repoID := range contexts {
		repos = append(repos, repoID)
	}
	sort.Strings(repos)

	backendsByScope := map[string]RepoTerraformBackendTarget{}
	for _, repoID := range repos {
		candidates := TerraformBackendCandidatesFromContext(repoID, strings.TrimSpace(repoLocalPath), contexts[repoID])
		for _, candidate := range candidates {
			backendKind := strings.ToLower(strings.TrimSpace(string(candidate.State.BackendKind)))
			locator := strings.TrimSpace(candidate.State.Locator)
			if backendKind == "" || locator == "" {
				continue
			}
			scopeValue, err := scope.NewTerraformStateSnapshotScope("", backendKind, locator, nil)
			if err != nil {
				continue
			}
			locatorHash := terraformstate.ScopeLocatorHash(candidate.State.BackendKind, locator)
			backendsByScope[scopeValue.ScopeID] = RepoTerraformBackendTarget{
				ScopeID:     scopeValue.ScopeID,
				BackendKind: backendKind,
				LocatorHash: locatorHash,
			}
		}
	}

	if len(entries) == 0 && len(backendsByScope) == 0 {
		return RepoTerraformConfigSummary{}, nil
	}

	sort.Slice(entries, func(i, j int) bool {
		if entries[i].fileKey != entries[j].fileKey {
			return entries[i].fileKey < entries[j].fileKey
		}
		if entries[i].backendsJSON != entries[j].backendsJSON {
			return entries[i].backendsJSON < entries[j].backendsJSON
		}
		return entries[i].resourcesJSON < entries[j].resourcesJSON
	})

	scopeIDs := make([]string, 0, len(backendsByScope))
	for scopeID := range backendsByScope {
		scopeIDs = append(scopeIDs, scopeID)
	}
	sort.Strings(scopeIDs)

	targets := make([]RepoTerraformBackendTarget, 0, len(scopeIDs))
	for _, scopeID := range scopeIDs {
		targets = append(targets, backendsByScope[scopeID])
	}

	hasher := sha256.New()
	_, _ = hasher.Write([]byte(repoTerraformConfigFingerprintDomain))
	_, _ = hasher.Write([]byte("\n"))
	for _, entry := range entries {
		_, _ = fmt.Fprintf(hasher, "file:%s\nbackends:%s\nresources:%s\n", entry.fileKey, entry.backendsJSON, entry.resourcesJSON)
	}
	for _, target := range targets {
		_, _ = fmt.Fprintf(hasher, "backend:%s:%s\n", target.BackendKind, target.LocatorHash)
	}

	return RepoTerraformConfigSummary{
		HasTerraformConfig: true,
		ConfigFingerprint:  hex.EncodeToString(hasher.Sum(nil)),
		Backends:           targets,
	}, nil
}

func decodeNormalizedTerraformFactArray(raw json.RawMessage) ([]any, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var parsed []any
	if err := dec.Decode(&parsed); err != nil {
		return nil, err
	}
	if len(parsed) == 0 {
		return nil, nil
	}
	return parsed, nil
}

// ActiveStateSnapshotTarget pairs an active state_snapshot:* scope ID with its
// active generation ID.
type ActiveStateSnapshotTarget struct {
	ScopeID      string
	GenerationID string
}

// ConfigStateDriftWorkItemState captures the current queue state of an existing
// config_state_drift reducer work item.
type ConfigStateDriftWorkItemState struct {
	Status                   string
	CrossScopeReplayRequired bool
}

// ReadRepoActiveGeneration reads ingestion_scopes.active_generation_id for one
// scope, reporting whether an active generation exists.
func ReadRepoActiveGeneration(ctx context.Context, q db.Queryer, scopeID string) (string, bool, error) {
	rows, err := q.QueryContext(ctx, SelectRepoActiveGenerationQuery, scopeID)
	if err != nil {
		return "", false, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return "", false, rows.Err()
	}
	var val sql.NullString
	if err := rows.Scan(&val); err != nil {
		return "", false, err
	}
	if err := rows.Err(); err != nil {
		return "", false, err
	}
	if !val.Valid {
		return "", false, nil
	}
	return val.String, true, nil
}

// ReadSingleStringRow reads the first single-column string row returned by
// query, returning ok=false when no row exists.
func ReadSingleStringRow(ctx context.Context, q db.Queryer, query string, arg any) (string, bool, error) {
	rows, err := q.QueryContext(ctx, query, arg)
	if err != nil {
		return "", false, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return "", false, rows.Err()
	}
	var val string
	if err := rows.Scan(&val); err != nil {
		return "", false, err
	}
	if err := rows.Err(); err != nil {
		return "", false, err
	}
	return val, true, nil
}

// ListActiveStateSnapshotTargets returns every active state_snapshot:* scope in
// scopeIDs alongside its active_generation_id.
func ListActiveStateSnapshotTargets(
	ctx context.Context,
	q db.Queryer,
	scopeIDs []string,
) ([]ActiveStateSnapshotTarget, error) {
	rows, err := q.QueryContext(ctx, ListActiveMatchingStateSnapshotScopesQuery, array.StringArray(scopeIDs))
	if err != nil {
		return nil, fmt.Errorf("list active matching state_snapshot scopes: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var targets []ActiveStateSnapshotTarget
	for rows.Next() {
		var scopeID, genID string
		if err := rows.Scan(&scopeID, &genID); err != nil {
			return nil, fmt.Errorf("scan active matching state_snapshot scope: %w", err)
		}
		targets = append(targets, ActiveStateSnapshotTarget{ScopeID: scopeID, GenerationID: genID})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate active matching state_snapshot scopes: %w", err)
	}
	return targets, nil
}

// LoadConfigStateDriftWorkItems reads the current queue status and replay flag
// for existing config_state_drift reducer work items.
func LoadConfigStateDriftWorkItems(
	ctx context.Context,
	q db.Queryer,
	workItemIDs []string,
) (map[string]ConfigStateDriftWorkItemState, error) {
	rows, err := q.QueryContext(ctx, SelectExistingConfigStateDriftWorkItemsQuery, array.StringArray(workItemIDs))
	if err != nil {
		return nil, fmt.Errorf("query existing config_state_drift work items: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make(map[string]ConfigStateDriftWorkItemState, len(workItemIDs))
	for rows.Next() {
		var id, status string
		var flagged bool
		if err := rows.Scan(&id, &status, &flagged); err != nil {
			return nil, fmt.Errorf("scan existing config_state_drift work item: %w", err)
		}
		out[id] = ConfigStateDriftWorkItemState{Status: status, CrossScopeReplayRequired: flagged}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate existing config_state_drift work items: %w", err)
	}
	return out, nil
}
