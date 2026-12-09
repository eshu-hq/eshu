// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package detail

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract/packet"
)

// HydrateRepositoryNames resolves human-readable repository names for the
// distinct RepositoryID values present on the returned page using one batched
// MatchRepositoriesByIDs call. Nil content stores and empty pages are no-ops.
// Store read failures are wrapped and returned to the caller so handlers can
// record span/log signals and disclose truth.omissions instead of swallowing them.
func HydrateRepositoryNames(
	ctx context.Context,
	content querycontract.ContentStore,
	results []packet.FindingResult,
) error {
	if content == nil || len(results) == 0 {
		return nil
	}
	idSet := make(map[string]struct{}, len(results))
	for _, r := range results {
		id := strings.TrimSpace(r.RepositoryID)
		if id != "" {
			idSet[id] = struct{}{}
		}
	}
	if len(idSet) == 0 {
		return nil
	}
	ids := make([]string, 0, len(idSet))
	for id := range idSet {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	entries, err := content.MatchRepositoriesByIDs(ctx, ids)
	if err != nil {
		return fmt.Errorf("hydrate repository names: %w", err)
	}
	if len(entries) == 0 {
		return nil
	}
	byID := make(map[string]string, len(entries)*2)
	for _, e := range entries {
		name := strings.TrimSpace(e.RepoSlug)
		if name == "" {
			name = strings.TrimSpace(e.Name)
		}
		if name == "" {
			continue
		}
		if e.ID != "" {
			byID[e.ID] = name
		}
		if e.ScopeID != "" {
			byID[e.ScopeID] = name
		}
	}
	for i := range results {
		if name, ok := byID[strings.TrimSpace(results[i].RepositoryID)]; ok {
			results[i].RepositoryName = name
		}
	}
	return nil
}
