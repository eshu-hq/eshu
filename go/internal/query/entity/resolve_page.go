// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package entity

import (
	"fmt"
	"net/http"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

const (
	resolveEntityDefaultLimit = 10
	resolveEntityMaxLimit     = 100
	resolveEntityMaxOffset    = 10000
)

// NormalizeResolveEntityLimit clamps a resolve limit to the sane range. Exported for the staying queryplan execution test via the root forwarder; see #6060.
func NormalizeResolveEntityLimit(limit int) int {
	if limit <= 0 {
		return resolveEntityDefaultLimit
	}
	if limit > resolveEntityMaxLimit {
		return resolveEntityMaxLimit
	}
	return limit
}

// acceptResolveEntityOffset answers 400 for an offset outside
// [0, resolveEntityMaxOffset] and reports whether the request may continue.
func acceptResolveEntityOffset(w http.ResponseWriter, offset int) bool {
	switch {
	case offset < 0:
		querycontract.WriteError(w, http.StatusBadRequest, "offset must be >= 0")
	case offset > resolveEntityMaxOffset:
		querycontract.WriteError(w, http.StatusBadRequest, fmt.Sprintf("offset must be <= %d", resolveEntityMaxOffset))
	default:
		return true
	}
	return false
}

func resolvedEntityResponse(entities []map[string]any, limit, offset int, truncated bool) map[string]any {
	pageMeta := pagination.OffsetLowerBound(len(entities), limit, offset, truncated, "")
	var nextOffset any
	if truncated && len(entities) > 0 && offset+len(entities) <= resolveEntityMaxOffset {
		nextOffset = offset + len(entities)
	} else if offset+len(entities) > resolveEntityMaxOffset {
		pageMeta.NextArgs = nil
	}
	return map[string]any{
		"entities":    entities,
		"count":       len(entities),
		"limit":       limit,
		"offset":      offset,
		"next_offset": nextOffset,
		"pagination":  pageMeta,
		"truncated":   truncated,
	}
}

func resolveTruthEnvelope(profile querycontract.QueryProfile) *querycontract.TruthEnvelope {
	return querycontract.BuildTruthEnvelope(
		profile,
		"code_search.fuzzy_symbol",
		querycontract.TruthBasisHybrid,
		"resolved from bounded graph and content entity resolution",
	)
}

func globalContentEntityResolveTruthEnvelope(profile querycontract.QueryProfile) *querycontract.TruthEnvelope {
	return querycontract.BuildTruthEnvelope(
		profile,
		"code_search.exact_symbol",
		querycontract.TruthBasisContentIndex,
		"resolved by exact case-sensitive name from the current content entity index",
	)
}

func canonicalContentEntityResolveTruthEnvelope(profile querycontract.QueryProfile, graphHydrated bool) *querycontract.TruthEnvelope {
	if graphHydrated {
		return querycontract.BuildTruthEnvelope(
			profile,
			"code_search.exact_symbol",
			querycontract.TruthBasisHybrid,
			"resolved by canonical content entity ID with graph-backed workload repository hydration",
		)
	}
	return querycontract.BuildTruthEnvelope(
		profile,
		"code_search.exact_symbol",
		querycontract.TruthBasisContentIndex,
		"resolved by canonical content entity ID from the current content index",
	)
}

func sliceResolvedEntityPage(entities []map[string]any, limit, offset int) ([]map[string]any, bool) {
	if offset > 0 {
		if offset >= len(entities) {
			return []map[string]any{}, false
		}
		entities = entities[offset:]
	}
	if len(entities) <= limit {
		return entities, false
	}
	return entities[:limit], true
}
