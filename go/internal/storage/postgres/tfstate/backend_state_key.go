// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/collector/terraformstate"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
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
	return terraformstate.ScopeLocatorHash(terraformstate.BackendKind(backendKind), "key:"+stateKey)
}

// ListTerraformBackendsByStateKeys scans the active canonical backend rows
// once (the same statement ListTerraformBackendsByLocators runs) and returns,
// per requested (backend_kind, key), every backend block declaring that key,
// bucket resolved or not. Self rows are kept: the resolver excludes the
// consumer repository.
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
	groups, err := q.loadCanonicalContexts(ctx)
	if err != nil {
		recordBackendRead(ctx, q.Instruments, terraformBackendReadCanonical, q.Caller, start, true)
		return nil, err
	}
	for _, group := range groups {
		appendStateKeyOwnersFromContext(
			out, group.repoID, group.scopeID, group.generationID, group.observedAt,
			group.repoLocalPath, group.context, keySet,
		)
	}
	recordBackendRead(ctx, q.Instruments, terraformBackendReadCanonical, q.Caller, start, false)
	return out, nil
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
	candidates := terraformstate.EvaluateBackendStateKeys(repoID, terraformstate.BackendConfigContext{
		Backends:      contextValue.Backends,
		Variables:     contextValue.Variables,
		Locals:        contextValue.Locals,
		RepoLocalPath: repoLocalPath,
	})
	for _, candidate := range candidates {
		kind := string(candidate.BackendKind)
		key := tfstatebackend.BackendStateKey{BackendKind: kind, StateKey: candidate.StateKey}
		if _, wanted := keySet[key]; !wanted {
			continue
		}
		locatorHash := StateKeyLocatorHash(kind, candidate.StateKey)
		if candidate.BucketExact {
			locatorHash = terraformstate.ScopeLocatorHash(candidate.BackendKind, "s3://"+candidate.Bucket+"/"+candidate.StateKey)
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
		})
	}
}
