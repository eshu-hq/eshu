// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package terraform

import (
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	projectorintent "github.com/eshu-hq/eshu/go/internal/projector/intent"
	"github.com/eshu-hq/eshu/go/internal/reducer"
)

const fileFactKind = "file"

// BuildTerraformCatalogProjectionReducerIntent enqueues one
// DomainTerraformCatalogProjection intent whenever a scope generation contains
// either an active file fact with Terraform provider/module buckets or an
// active terraform_state_provider_binding fact (#12225).
func BuildTerraformCatalogProjectionReducerIntent(
	scopeID string,
	generationID string,
	lookup projectorintent.FactLookup,
) (projectorintent.ReducerIntent, bool) {
	if env, ok := lookup.FirstOfKindMatching(fileFactKind, hasTerraformCatalogFileData); ok {
		return projectorintent.ReducerIntent{
			ScopeID:      scopeID,
			GenerationID: generationID,
			Domain:       reducer.DomainTerraformCatalogProjection,
			EntityKey:    "terraform_catalog:" + scopeID,
			Reason:       "terraform provider or module declarations observed in repository files",
			FactID:       env.FactID,
			SourceSystem: projectorintent.SourceSystem(env),
		}, true
	}
	if env, ok := lookup.FirstOfKindMatching(cloud.TerraformStateProviderBindingFactKind, isActiveEnvelope); ok {
		return projectorintent.ReducerIntent{
			ScopeID:      scopeID,
			GenerationID: generationID,
			Domain:       reducer.DomainTerraformCatalogProjection,
			EntityKey:    "terraform_catalog:" + scopeID,
			Reason:       "terraform state provider bindings observed",
			FactID:       env.FactID,
			SourceSystem: projectorintent.SourceSystem(env),
		}, true
	}
	return projectorintent.ReducerIntent{}, false
}

func isActiveEnvelope(env facts.Envelope) bool {
	return !env.IsTombstone
}

func hasTerraformCatalogFileData(env facts.Envelope) bool {
	if env.IsTombstone {
		return false
	}
	parsed, ok := env.Payload["parsed_file_data"].(map[string]any)
	if !ok || len(parsed) == 0 {
		return false
	}
	for _, key := range []string{
		"terraform_lock_providers",
		"terraform_providers",
		"terraform_blocks",
		"terraform_modules",
	} {
		if hasNonEmptySlice(parsed[key]) {
			return true
		}
	}
	return false
}

func hasNonEmptySlice(raw any) bool {
	switch s := raw.(type) {
	case []map[string]any:
		return len(s) > 0
	case []any:
		return len(s) > 0
	default:
		return false
	}
}
