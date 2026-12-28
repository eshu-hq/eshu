// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	coretfstate "github.com/eshu-hq/eshu/go/internal/tfstate"
)

// Port assertion: the active-only canonical reader also answers the
// terraform_remote_state unique-key fallback (issue #12701).
var _ tfstatebackend.StateKeyBackendQuery = PostgresTerraformBackendQuery{}

// StateKeyLocatorHash is the locator hash a unique-key fallback match carries
// when the owner's bucket did not resolve, so no exact s3://bucket/key
// locator exists. It hashes "key:<state key>" under the backend kind: it can
// never equal an exact locator hash (those hash "s3://..."), and the
// remote-state edge row marks it with resolution_mode=unique_key_fallback.
func StateKeyLocatorHash(backendKind, stateKey string) string {
	return coretfstate.ScopeLocatorHash(coretfstate.BackendKind(backendKind), "key:"+stateKey)
}

type stateKeyFactContext struct {
	Backends         []map[string]any `json:"terraform_backends"`
	Variables        []map[string]any `json:"terraform_variables"`
	Locals           []map[string]any `json:"terraform_locals"`
	Tfvars           []map[string]any `json:"terraform_tfvars"`
	TerragruntInputs []map[string]any `json:"terragrunt_inputs"`
}

type stateKeyCanonicalGroup struct {
	repoID        string
	scopeID       string
	generationID  string
	observedAt    time.Time
	repoLocalPath string
	context       stateKeyFactContext
}

// ListTerraformBackendsByStateKeys scans the active canonical backend rows
// once (the same statement ListTerraformBackendsByLocators runs), loads
// *.tfvars and Terragrunt inputs for any repo generation that still has an
// unresolved S3 backend bucket or key expression, and returns per requested
// (backend_kind, key) every backend block declaring that key. Self rows are
// kept: the resolver excludes the consumer repository.
func (q PostgresTerraformBackendQuery) ListTerraformBackendsByStateKeys(
	ctx context.Context,
	keys []tfstatebackend.BackendStateKey,
) (map[tfstatebackend.BackendStateKey][]tfstatebackend.StateKeyOwner, error) {
	if q.DB == nil {
		return nil, fmt.Errorf("terraform backend canonical database is required")
	}
	keySet := normalizeStateKeySet(keys)
	out := make(map[tfstatebackend.BackendStateKey][]tfstatebackend.StateKeyOwner, len(keySet))
	if len(keySet) == 0 {
		return out, nil
	}
	start := time.Now()
	groups, err := q.loadStateKeyContexts(ctx)
	if err != nil {
		recordBackendRead(ctx, q.Instruments, terraformBackendReadCanonical, q.Caller, start, true)
		return nil, err
	}
	if err := q.enrichUnresolvedStateKeyVarInputs(ctx, groups); err != nil {
		recordBackendRead(ctx, q.Instruments, terraformBackendReadCanonical, q.Caller, start, true)
		return nil, err
	}
	for _, group := range groups {
		appendStateKeyOwnersFromExtendedContext(
			out, group.repoID, group.scopeID, group.generationID, group.observedAt,
			group.repoLocalPath, group.context, keySet,
		)
	}
	recordBackendRead(ctx, q.Instruments, terraformBackendReadCanonical, q.Caller, start, false)
	return out, nil
}

func (q PostgresTerraformBackendQuery) loadStateKeyContexts(
	ctx context.Context,
) ([]*stateKeyCanonicalGroup, error) {
	ctx = db.WithQuerySummary(ctx, terraformBackendReadCanonical)
	rows, err := q.DB.QueryContext(ctx, listTerraformBackendCanonicalRowsQuery)
	if err != nil {
		return nil, fmt.Errorf("list terraform backend canonical rows: %w", err)
	}
	defer func() { _ = rows.Close() }()

	contexts := map[terraformBackendCanonicalContextKey]*stateKeyCanonicalGroup{}
	order := make([]*stateKeyCanonicalGroup, 0)
	for rows.Next() {
		var repoID, scopeID, generationID, repoLocalPath string
		var observedAt time.Time
		var rawContext []byte
		if err := rows.Scan(&repoID, &scopeID, &generationID, &observedAt, &repoLocalPath, &rawContext); err != nil {
			return nil, fmt.Errorf("scan terraform backend canonical row: %w", err)
		}
		contextValue, err := decodeStateKeyFactContext(rawContext)
		if err != nil {
			return nil, err
		}
		key := terraformBackendCanonicalContextKey{
			repoID:       strings.TrimSpace(repoID),
			scopeID:      strings.TrimSpace(scopeID),
			generationID: strings.TrimSpace(generationID),
		}
		if key.repoID == "" || key.scopeID == "" || key.generationID == "" {
			continue
		}
		group, seen := contexts[key]
		if !seen {
			group = &stateKeyCanonicalGroup{
				repoID:        key.repoID,
				scopeID:       key.scopeID,
				generationID:  key.generationID,
				observedAt:    observedAt.UTC(),
				repoLocalPath: strings.TrimSpace(repoLocalPath),
			}
			contexts[key] = group
			order = append(order, group)
		}
		group.context.Backends = append(group.context.Backends, contextValue.Backends...)
		group.context.Variables = append(group.context.Variables, contextValue.Variables...)
		group.context.Locals = append(group.context.Locals, contextValue.Locals...)
		group.context.Tfvars = append(group.context.Tfvars, contextValue.Tfvars...)
		group.context.TerragruntInputs = append(group.context.TerragruntInputs, contextValue.TerragruntInputs...)
		if observedAt.Before(group.observedAt) {
			group.observedAt = observedAt.UTC()
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate terraform backend canonical rows: %w", err)
	}
	return order, nil
}

func decodeStateKeyFactContext(rawContext []byte) (stateKeyFactContext, error) {
	trimmed := strings.TrimSpace(string(rawContext))
	if trimmed == "" {
		return stateKeyFactContext{}, nil
	}
	if strings.HasPrefix(trimmed, "[") {
		var backends []map[string]any
		if err := json.Unmarshal(rawContext, &backends); err != nil {
			return stateKeyFactContext{}, err
		}
		return stateKeyFactContext{Backends: backends}, nil
	}
	var contextValue stateKeyFactContext
	if err := json.Unmarshal(rawContext, &contextValue); err != nil {
		return stateKeyFactContext{}, err
	}
	return contextValue, nil
}

func groupNeedsBackendVarInputs(group *stateKeyCanonicalGroup) bool {
	if group == nil || len(group.context.Backends) == 0 {
		return false
	}
	if len(group.context.Tfvars) > 0 || len(group.context.TerragruntInputs) > 0 {
		return false
	}
	baseCandidates := coretfstate.EvaluateBackendStateKeys(group.repoID, coretfstate.BackendConfigContext{
		Backends:      group.context.Backends,
		Variables:     group.context.Variables,
		Locals:        group.context.Locals,
		RepoLocalPath: group.repoLocalPath,
	})
	exactByBackendCount := 0
	s3BackendCount := 0
	for _, b := range group.context.Backends {
		kind, _ := b["backend_kind"].(string)
		if strings.TrimSpace(kind) == "" {
			kind, _ = b["name"].(string)
		}
		if strings.TrimSpace(kind) != string(coretfstate.BackendS3) {
			continue
		}
		if wsp, _ := b["workspace_key_prefix"].(string); strings.TrimSpace(wsp) != "" {
			continue
		}
		s3BackendCount++
	}
	for _, cand := range baseCandidates {
		if cand.BucketExact {
			exactByBackendCount++
		}
	}
	return s3BackendCount > 0 && exactByBackendCount < s3BackendCount
}

func (q PostgresTerraformBackendQuery) enrichUnresolvedStateKeyVarInputs(
	ctx context.Context,
	groups []*stateKeyCanonicalGroup,
) error {
	type scopeGenKey struct {
		scopeID string
		genID   string
	}
	needed := make(map[scopeGenKey][]*stateKeyCanonicalGroup)
	for _, g := range groups {
		if !groupNeedsBackendVarInputs(g) {
			continue
		}
		k := scopeGenKey{scopeID: g.scopeID, genID: g.generationID}
		needed[k] = append(needed[k], g)
	}
	if len(needed) == 0 {
		return nil
	}

	keys := make([]scopeGenKey, 0, len(needed))
	for k := range needed {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].scopeID != keys[j].scopeID {
			return keys[i].scopeID < keys[j].scopeID
		}
		return keys[i].genID < keys[j].genID
	})
	scopeIDs := make([]string, len(keys))
	genIDs := make([]string, len(keys))
	for i, k := range keys {
		scopeIDs[i] = k.scopeID
		genIDs[i] = k.genID
	}

	rows, err := q.DB.QueryContext(
		db.WithQuerySummary(ctx, "terraform_backend_var_inputs"),
		listBackendVarInputFilesForGenerationsQuery,
		array.StringArray(scopeIDs),
		array.StringArray(genIDs),
	)
	if err != nil {
		return fmt.Errorf("list terraform backend var input files: %w", err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var scopeID, genID, repoID, relPath, content string
		var rawTG []byte
		if scanErr := rows.Scan(&scopeID, &genID, &repoID, &relPath, &content, &rawTG); scanErr != nil {
			return fmt.Errorf("scan terraform backend var input row: %w", scanErr)
		}
		scopeID = strings.TrimSpace(scopeID)
		genID = strings.TrimSpace(genID)
		repoID = strings.TrimSpace(repoID)
		relPath = strings.TrimSpace(relPath)

		targets := needed[scopeGenKey{scopeID: scopeID, genID: genID}]
		if len(targets) == 0 {
			continue
		}
		lowerPath := strings.ToLower(relPath)
		var tfvarRow map[string]any
		if (strings.HasSuffix(lowerPath, ".tfvars") || strings.HasSuffix(lowerPath, ".tfvars.json")) && strings.TrimSpace(content) != "" {
			tfvarRow = map[string]any{"path": relPath, "content": content}
		}
		var tgRows []map[string]any
		if trimmedTG := strings.TrimSpace(string(rawTG)); trimmedTG != "" && trimmedTG != "[]" && trimmedTG != "null" {
			var decoded []map[string]any
			if decErr := json.Unmarshal(rawTG, &decoded); decErr == nil {
				for _, item := range decoded {
					if _, hasPath := item["path"]; !hasPath && relPath != "" {
						item["path"] = relPath
					}
					tgRows = append(tgRows, item)
				}
			}
		}
		for _, g := range targets {
			if repoID != "" && g.repoID != "" && repoID != g.repoID {
				continue
			}
			if tfvarRow != nil {
				g.context.Tfvars = append(g.context.Tfvars, tfvarRow)
			}
			if len(tgRows) > 0 {
				g.context.TerragruntInputs = append(g.context.TerragruntInputs, tgRows...)
			}
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate terraform backend var input rows: %w", err)
	}
	return nil
}

// loadCanonicalContexts runs listTerraformBackendCanonicalRowsQuery and
// merges the rows into one backend/variable/local context per (repo, scope,
// generation), in first-seen order.
func (q PostgresTerraformBackendQuery) loadCanonicalContexts(
	ctx context.Context,
) ([]*terraformBackendCanonicalContext, error) {
	ctx = db.WithQuerySummary(ctx, terraformBackendReadCanonical)
	rows, err := q.DB.QueryContext(ctx, listTerraformBackendCanonicalRowsQuery)
	if err != nil {
		return nil, fmt.Errorf("list terraform backend canonical rows: %w", err)
	}
	defer func() { _ = rows.Close() }()

	contexts := map[terraformBackendCanonicalContextKey]*terraformBackendCanonicalContext{}
	order := make([]*terraformBackendCanonicalContext, 0)
	for rows.Next() {
		var repoID, scopeID, generationID, repoLocalPath string
		var observedAt time.Time
		var rawContext []byte
		if err := rows.Scan(&repoID, &scopeID, &generationID, &observedAt, &repoLocalPath, &rawContext); err != nil {
			return nil, fmt.Errorf("scan terraform backend canonical row: %w", err)
		}
		contextValue, err := decodeTerraformBackendFactContext(rawContext)
		if err != nil {
			return nil, err
		}
		key := terraformBackendCanonicalContextKey{
			repoID:       strings.TrimSpace(repoID),
			scopeID:      strings.TrimSpace(scopeID),
			generationID: strings.TrimSpace(generationID),
		}
		if key.repoID == "" || key.scopeID == "" || key.generationID == "" {
			continue
		}
		group, seen := contexts[key]
		if !seen {
			group = &terraformBackendCanonicalContext{
				repoID:        key.repoID,
				scopeID:       key.scopeID,
				generationID:  key.generationID,
				observedAt:    observedAt.UTC(),
				repoLocalPath: strings.TrimSpace(repoLocalPath),
			}
			contexts[key] = group
			order = append(order, group)
		}
		group.context = mergeTerraformBackendFactContext(group.context, contextValue)
		if observedAt.Before(group.observedAt) {
			group.observedAt = observedAt.UTC()
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate terraform backend canonical rows: %w", err)
	}
	return order, nil
}

func normalizeStateKeySet(keys []tfstatebackend.BackendStateKey) map[tfstatebackend.BackendStateKey]struct{} {
	keySet := make(map[tfstatebackend.BackendStateKey]struct{}, len(keys))
	for _, key := range keys {
		kind := strings.TrimSpace(key.BackendKind)
		stateKey := strings.TrimSpace(key.StateKey)
		if kind == "" || stateKey == "" {
			continue
		}
		keySet[tfstatebackend.BackendStateKey{BackendKind: kind, StateKey: stateKey}] = struct{}{}
	}
	return keySet
}

// appendStateKeyOwnersFromContext converts one repo-generation context into
// StateKeyOwner rows for every requested key it declares.
func appendStateKeyOwnersFromContext(
	out map[tfstatebackend.BackendStateKey][]tfstatebackend.StateKeyOwner,
	repoID, scopeID, generationID string,
	observedAt time.Time,
	repoLocalPath string,
	contextValue terraformBackendFactContext,
	keySet map[tfstatebackend.BackendStateKey]struct{},
) {
	appendStateKeyOwnersFromExtendedContext(
		out, repoID, scopeID, generationID, observedAt, repoLocalPath,
		stateKeyFactContext{
			Backends:  contextValue.Backends,
			Variables: contextValue.Variables,
			Locals:    contextValue.Locals,
		},
		keySet,
	)
}

func appendStateKeyOwnersFromExtendedContext(
	out map[tfstatebackend.BackendStateKey][]tfstatebackend.StateKeyOwner,
	repoID, scopeID, generationID string,
	observedAt time.Time,
	repoLocalPath string,
	contextValue stateKeyFactContext,
	keySet map[tfstatebackend.BackendStateKey]struct{},
) {
	candidates := coretfstate.EvaluateBackendStateKeys(repoID, coretfstate.BackendConfigContext{
		Backends:         contextValue.Backends,
		Variables:        contextValue.Variables,
		Locals:           contextValue.Locals,
		Tfvars:           contextValue.Tfvars,
		TerragruntInputs: contextValue.TerragruntInputs,
		RepoLocalPath:    repoLocalPath,
	})
	for _, candidate := range candidates {
		kind := string(candidate.BackendKind)
		key := tfstatebackend.BackendStateKey{BackendKind: kind, StateKey: candidate.StateKey}
		if _, wanted := keySet[key]; !wanted {
			continue
		}
		locatorHash := StateKeyLocatorHash(kind, candidate.StateKey)
		if candidate.BucketExact {
			locatorHash = coretfstate.ScopeLocatorHash(candidate.BackendKind, "s3://"+candidate.Bucket+"/"+candidate.StateKey)
		}
		out[key] = append(out[key], tfstatebackend.StateKeyOwner{
			Row: tfstatebackend.TerraformBackendRow{
				RepoID:           strings.TrimSpace(repoID),
				ScopeID:          strings.TrimSpace(scopeID),
				CommitID:         strings.TrimSpace(generationID),
				CommitObservedAt: observedAt.UTC(),
				BackendKind:      kind,
				LocatorHash:      locatorHash,
				BackendUID:       strings.TrimSpace(candidate.BackendUID),
			},
			StateKey:    candidate.StateKey,
			Bucket:      candidate.Bucket,
			BucketExact: candidate.BucketExact,
			Account:     candidate.Account,
			Environment: candidate.Environment,
		})
	}
}
