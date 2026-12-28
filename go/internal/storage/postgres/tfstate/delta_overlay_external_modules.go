// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"path"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/correlation/drift/tfconfigstate"
)

// WithResourceEntries attaches delta-overlaid raw resource entries so
// subdir-scoped cross-repo module loads honor delta-active generations.
func (c OverlaidConfig) WithResourceEntries(entries []map[string]any) OverlaidConfig {
	c.resourceEntries = entries
	c.hasResources = true
	return c
}

// ConfigByAddressForSubdir scopes delta-overlaid module calls and resource
// entries to subdir (or returns ConfigByAddress when subdir is empty or ".").
func (c OverlaidConfig) ConfigByAddressForSubdir(
	ctx context.Context,
	subdir string,
) (map[string]*tfconfigstate.ResourceRow, error) {
	cleanSubdir := strings.Trim(path.Clean(strings.TrimSpace(subdir)), "/")
	if cleanSubdir == "" || cleanSubdir == "." {
		return c.byAddress, nil
	}
	if !c.hasResources {
		return map[string]*tfconfigstate.ResourceRow{}, nil
	}
	scopedModules := make([]moduleCallEntry, 0, len(c.moduleEntries))
	for _, entry := range c.moduleEntries {
		relPath, ok := trimSubdirPrefix(entry.path, cleanSubdir)
		if !ok {
			continue
		}
		entry.path = relPath
		scopedModules = append(scopedModules, entry)
	}
	prefixMap, confidenceMap, err := buildModulePrefixMapFromEntries(ctx, scopedModules, nopUnresolvedRecorder{})
	if err != nil {
		return nil, err
	}
	out := map[string]*tfconfigstate.ResourceRow{}
	for _, entry := range c.resourceEntries {
		relPath, ok := trimSubdirPrefix(CoerceJSONString(entry["path"]), cleanSubdir)
		if !ok {
			continue
		}
		scoped := make(map[string]any, len(entry))
		for k, v := range entry {
			scoped[k] = v
		}
		scoped["path"] = relPath
		emitConfigRowsForEntry(scoped, prefixMap, confidenceMap, out)
	}
	return out, nil
}

// ExternalModuleCalls extracts preserved non-local module call metadata from
// the overlay-merged module entries when present.
func (c OverlaidConfig) ExternalModuleCalls(ctx context.Context, owningRepoID string) ([]ExternalModuleCall, error) {
	if !c.hasModules || len(c.moduleEntries) == 0 {
		return nil, nil
	}
	return extractExternalModuleCalls(ctx, owningRepoID, c.moduleEntries)
}
