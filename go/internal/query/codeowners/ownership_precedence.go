// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codeowners

import (
	"context"
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

const (
	// EffectiveOwnerSourceServiceCatalog labels an effective owner resolved
	// from a service-catalog manifest declaration.
	EffectiveOwnerSourceServiceCatalog = "service_catalog"
	// EffectiveOwnerSourceCodeowners labels an effective owner resolved from
	// a repository's CODEOWNERS rules (catch-all precedence).
	EffectiveOwnerSourceCodeowners = "codeowners"
)

// effectiveRepositoryOwnerCorrelationLimit bounds the manifest-precedence
// lookup. It reuses querycontract.ServiceCatalogCorrelationMaxLimit (200): a
// single repository can have more than one catalog provider/entity correlated
// to it, and the resolver must see every row to find an exact/derived
// declaration, not just the first page.
const effectiveRepositoryOwnerCorrelationLimit = querycontract.ServiceCatalogCorrelationMaxLimit

// EffectiveRepositoryOwner is the resolved owner_ref plus its provenance for
// GET /api/v0/codeowners/ownership's "effective_owner" field. A zero value
// (empty OwnerRef and Source) means neither source resolved an owner.
type EffectiveRepositoryOwner struct {
	OwnerRef string `json:"owner_ref,omitempty"`
	Source   string `json:"source,omitempty"`
}

// resolveEffectiveRepositoryOwner implements the manifest-vs-codeowners
// precedence contract (issue #5419 Phase 4, #12460):
//
//  1. A service-catalog manifest declaration wins when
//     ListServiceCatalogCorrelations returns a row for repoID with a
//     non-empty OwnerRef and an "exact" or "derived" reducer Outcome. Other
//     outcomes ("ambiguous", "unresolved", "stale", "rejected") are not a
//     resolved manifest declaration and are skipped even when OwnerRef is
//     non-empty, so a disputed or stale catalog claim never outranks a live
//     CODEOWNERS rule.
//  2. Otherwise, the repository's CODEOWNERS rules apply with catch-all
//     precedence: the highest-order_index catch-all rule ("*" or "/*") beats
//     narrower path overrides, falling back to the highest-order_index
//     non-wildcard rule only when no catch-all rule exists. All co-owners on
//     that winning rule are returned sorted and deduplicated in defaultOwners,
//     and effectiveOwner.OwnerRef carries the deterministic first co-owner.
//  3. If neither source resolves an owner, the zero-value
//     EffectiveRepositoryOwner and an empty slice are returned -- not an error,
//     since "no resolvable owner" is a valid, common repository state.
//
// correlations or neo4j may be nil; a nil correlations store skips step 1 and
// a nil neo4j reader skips step 2, so a caller invoking this without full
// wiring still gets whichever precedence branch it can serve.
func resolveEffectiveRepositoryOwner(
	ctx context.Context,
	neo4j querycontract.GraphQuery,
	correlations querycontract.ServiceCatalogCorrelationStore,
	repoID string,
) (EffectiveRepositoryOwner, []string, error) {
	if correlations != nil {
		rows, err := correlations.ListServiceCatalogCorrelations(ctx, querycontract.ServiceCatalogCorrelationFilter{
			RepositoryID: repoID,
			Limit:        effectiveRepositoryOwnerCorrelationLimit,
		})
		if err != nil {
			return EffectiveRepositoryOwner{}, nil, fmt.Errorf("resolve manifest owner: %w", err)
		}
		for _, row := range rows {
			if row.OwnerRef == "" {
				continue
			}
			if row.Outcome == "exact" || row.Outcome == "derived" {
				return EffectiveRepositoryOwner{
					OwnerRef: row.OwnerRef,
					Source:   EffectiveOwnerSourceServiceCatalog,
				}, []string{row.OwnerRef}, nil
			}
		}
	}

	if neo4j == nil {
		return EffectiveRepositoryOwner{}, []string{}, nil
	}
	cypher, params := LastMatchOwnerCypher(repoID)
	row, err := neo4j.RunSingle(ctx, cypher, params)
	if err != nil {
		return EffectiveRepositoryOwner{}, nil, fmt.Errorf("resolve codeowners last-match owner: %w", err)
	}
	owners := decodeEffectiveOwnerRefs(row)
	if len(owners) == 0 {
		return EffectiveRepositoryOwner{}, []string{}, nil
	}
	return EffectiveRepositoryOwner{OwnerRef: owners[0], Source: EffectiveOwnerSourceCodeowners}, owners, nil
}

// decodeEffectiveOwnerRefs extracts sorted, deduplicated co-owner refs from a
// LastMatchOwnerCypher row ("owner_refs"), falling back to a single
// "owner_ref" string for backward compatibility with single-owner rows.
func decodeEffectiveOwnerRefs(row map[string]any) []string {
	if row == nil {
		return []string{}
	}
	if raw, ok := row["owner_refs"]; ok && raw != nil {
		switch values := raw.(type) {
		case []string:
			if normalized := normalizeOwnerRefs(values); len(normalized) > 0 {
				return normalized
			}
		case []any:
			refs := make([]string, 0, len(values))
			for _, item := range values {
				if text, ok := item.(string); ok {
					refs = append(refs, text)
				}
			}
			if normalized := normalizeOwnerRefs(refs); len(normalized) > 0 {
				return normalized
			}
		}
	}
	ownerRef := querycontract.StringVal(row, "owner_ref")
	if ownerRef == "" {
		return []string{}
	}
	return normalizeOwnerRefs([]string{ownerRef})
}
