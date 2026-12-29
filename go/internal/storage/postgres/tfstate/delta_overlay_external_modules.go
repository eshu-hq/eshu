// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"path"
	"sort"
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
	switch cleanSubdir {
	case "", ".":
		return c.byAddress, nil
	}
	if !c.hasResources {
		return map[string]*tfconfigstate.ResourceRow{}, nil
	}
	scopedModules := make([]moduleCallEntry, 0, len(c.moduleEntries))
	for _, entry := range c.moduleEntries {
		relPath, ok := trimSubdirPrefix(entry.effectiveRelativePath(), cleanSubdir)
		if !ok {
			continue
		}
		entry.path = relPath
		entry.relativePath = relPath
		scopedModules = append(scopedModules, entry)
	}
	prefixMap, confidenceMap := buildModulePrefixMapPure(ctx, scopedModules, nopUnresolvedRecorder{})
	out := map[string]*tfconfigstate.ResourceRow{}
	for _, entry := range c.resourceEntries {
		relPath, ok := trimSubdirPrefix(resourceEntryEffectivePath(entry), cleanSubdir)
		if !ok {
			continue
		}
		scoped := make(map[string]any, len(entry))
		for k, v := range entry {
			scoped[k] = v
		}
		scoped["path"] = relPath
		scoped["relative_path"] = relPath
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
	return extractExternalModuleCalls(ctx, owningRepoID, c.moduleEntries), nil
}

// ExternalModulesForStack extracts external module calls scoped to the stack
// directory that owns backendRelativePath, so sibling environment stacks in
// a monorepo never collide on the same module name.
func (c OverlaidConfig) ExternalModulesForStack(
	ctx context.Context,
	owningRepoID string,
	backendRelativePath string,
) ([]ExternalModuleCall, error) {
	if !c.hasModules || len(c.moduleEntries) == 0 {
		return nil, nil
	}
	return extractExternalModuleCallsForStack(ctx, owningRepoID, c.moduleEntries, backendRelativePath), nil
}

// ModuleCallEntries returns the raw overlay-merged module call entries as an
// opaque bundle so callers outside this package can derive stack-scoped
// external module calls per backend without re-reading facts.
func (c OverlaidConfig) ModuleCallEntries() ModuleCallEntries {
	return ModuleCallEntries{entries: c.moduleEntries}
}

// ModuleCallEntries is an opaque bundle of decoded terraform_modules rows
// for one config commit. It lets the AWS runtime drift loader cache one raw
// read per (scope, commit) and derive per-stack external module calls from
// it without naming the unexported entry type.
type ModuleCallEntries struct {
	entries []moduleCallEntry
}

// ExternalModulesForStack derives stack-scoped external module calls from
// the bundled entries.
func (e ModuleCallEntries) ExternalModulesForStack(
	ctx context.Context,
	owningRepoID string,
	backendRelativePath string,
) []ExternalModuleCall {
	return extractExternalModuleCallsForStack(ctx, owningRepoID, e.entries, backendRelativePath)
}

// PrefixMaps builds the local module-prefix and confidence maps from the
// bundled entries, mirroring BuildModulePrefixMap without a database read.
func (e ModuleCallEntries) PrefixMaps(
	ctx context.Context,
	recorder unresolvedRecorder,
) (modulePrefixMap, moduleResolutionConfidenceMap) {
	return buildModulePrefixMapPure(ctx, e.entries, recorder)
}

// LoadModuleCallEntriesForCommit reads terraform_modules facts for one
// pinned (scope, generation) and returns them as an opaque bundle.
func (l PostgresDriftEvidenceLoader) LoadModuleCallEntriesForCommit(
	ctx context.Context,
	scopeID string,
	generationID string,
) (ModuleCallEntries, error) {
	entries, err := l.loadModuleCallEntries(ctx, scopeID, generationID)
	if err != nil {
		return ModuleCallEntries{}, err
	}
	return ModuleCallEntries{entries: entries}, nil
}

// backendStackDir returns the cleaned stack directory that owns a backend
// config file ("." for a repo-root file like backend.tf), or "" when the
// backend path is blank.
func backendStackDir(backendRelativePath string) string {
	cleaned := cleanSlashPath(backendRelativePath)
	switch cleaned {
	case "", ".":
		return ""
	}
	return path.Dir(cleaned)
}

// cleanSlashPath normalizes a repo-relative path to cleaned forward-slash
// form.
func cleanSlashPath(raw string) string {
	trimmed := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
	if trimmed == "" {
		return ""
	}
	return path.Clean(trimmed)
}

// effectiveRelativePath returns the repo-relative file path when known
// (file fact relative_path or entry relative_path), else the cleaned
// parser path. Stack/subdir matching must use it because parser `path`
// can be an absolute workspace checkout path; buildModulePrefixMapPure
// and emitConfigRowsForEntry keep using `path` so prefix keys still
// match terraform_resources[*].path identically.
func (e moduleCallEntry) effectiveRelativePath() string {
	switch rel := cleanSlashPath(e.relativePath); rel {
	case "", ".":
		return cleanSlashPath(e.path)
	default:
		return rel
	}
}

// resourceEntryEffectivePath returns a resource entry's repo-relative
// path when present, else its parser path.
func resourceEntryEffectivePath(entry map[string]any) string {
	if rel := strings.TrimSpace(CoerceJSONString(entry["relative_path"])); rel != "" {
		return rel
	}
	return CoerceJSONString(entry["path"])
}

// moduleCallSiteDir returns the repo-relative call-site directory for one
// module entry ("." for repo root), via effectiveRelativePath so stack
// scoping matches backendStackDir.
func moduleCallSiteDir(entry moduleCallEntry) string {
	dir := path.Dir(entry.effectiveRelativePath())
	switch dir {
	case "":
		return "."
	default:
		return dir
	}
}

// extractExternalModuleCallsForStack scopes external module extraction to
// the stack directory owning backendRelativePath (including "." for repo-root
// backends like backend.tf). A blank backend path keeps repo-wide behavior.
// A Terragrunt (.hcl) backend whose stack directory declares no module calls
// falls back repo-wide; a .tf or .tf.json backend never borrows sibling stacks.
func extractExternalModuleCallsForStack(
	ctx context.Context,
	owningRepoID string,
	entries []moduleCallEntry,
	backendRelativePath string,
) []ExternalModuleCall {
	stackDir := backendStackDir(backendRelativePath)
	if stackDir == "" {
		prefixes, _ := buildModulePrefixMapPure(ctx, entries, nopUnresolvedRecorder{})
		return extractExternalModuleCallsScoped(owningRepoID, entries, prefixes, false)
	}
	if !hasModuleCallInDir(entries, stackDir) && isTerragruntBackendPath(backendRelativePath) {
		prefixes, _ := buildModulePrefixMapPure(ctx, entries, nopUnresolvedRecorder{})
		return extractExternalModuleCallsScoped(owningRepoID, entries, prefixes, false)
	}
	prefixes := stackModulePrefixes(ctx, entries, stackDir)
	return extractExternalModuleCallsScoped(owningRepoID, entries, prefixes, true)
}

// isTerragruntBackendPath reports whether a backend relative path names a
// Terragrunt HCL file.
func isTerragruntBackendPath(backendRelativePath string) bool {
	return strings.HasSuffix(strings.ToLower(strings.TrimSpace(backendRelativePath)), ".hcl")
}

// hasModuleCallInDir reports whether any module entry is declared directly
// in dir.
func hasModuleCallInDir(entries []moduleCallEntry, dir string) bool {
	for _, entry := range entries {
		if moduleCallSiteDir(entry) == dir {
			return true
		}
	}
	return false
}

// stackModulePrefixes walks local module calls starting only from stackDir
// and returns callee-directory prefixes for directories reachable from it.
// The stack directory itself maps to the root prefix.
func stackModulePrefixes(
	ctx context.Context,
	entries []moduleCallEntry,
	stackDir string,
) modulePrefixMap {
	callerToCalls := map[string][]moduleCallEdge{}
	for _, entry := range entries {
		if strings.TrimSpace(entry.name) == "" {
			continue
		}
		callSiteDir := moduleCallSiteDir(entry)
		callee, reason := classifyModuleSource(callSiteDir, entry.source)
		if reason != "" {
			continue
		}
		callerToCalls[callSiteDir] = append(callerToCalls[callSiteDir], moduleCallEdge{
			name:   entry.name,
			callee: callee,
		})
	}
	out := modulePrefixMap{}
	confidence := moduleResolutionConfidenceMap{}
	for _, call := range callerToCalls[stackDir] {
		walkModulePrefixChain(
			ctx, call, callerToCalls, "module."+call.name, 1,
			map[string]struct{}{call.callee: {}}, out, confidence, nopUnresolvedRecorder{},
		)
	}
	out[stackDir] = []string{""}
	for key := range out {
		sort.Strings(out[key])
	}
	return out
}
