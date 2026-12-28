// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/correlation/drift/tfconfigstate"
)

// ExternalModuleClassificationExternalGit marks git-sourced external modules.
const ExternalModuleClassificationExternalGit = unresolvedReasonExternalGit

// ErrSecondaryModuleGenerationMismatch signals that a secondary cross-repo git
// module repository's generation raced activation during OverlaidConfig loading.
// ExternalModuleStateResolver treats this as a non-fatal degradation to the
// owning stack's TerraformModule declaration instead of failing the primary
// stack's drift load.
var ErrSecondaryModuleGenerationMismatch = errors.New("secondary external git module config generation mismatch")

// IndexedGitModuleRepo identifies one active indexed git repository scope that
// may supply TerraformResource declarations for a cross-repo git module call.
type IndexedGitModuleRepo struct {
	ScopeID      string
	RepoID       string
	GenerationID string
	RemoteURL    string
	RepoSlug     string
}

// LoadModulePrefixAndExternalCalls executes listModuleCallsForCommitQuery once
// and derives both the local module-prefix/confidence maps and the preserved
// external module calls from the same decoded module entries.
func (l PostgresDriftEvidenceLoader) LoadModulePrefixAndExternalCalls(
	ctx context.Context,
	scopeID string,
	generationID string,
	owningRepoID string,
	recorder unresolvedRecorder,
) (modulePrefixMap, moduleResolutionConfidenceMap, []ExternalModuleCall, error) {
	return l.LoadModulePrefixAndExternalCallsForStack(ctx, scopeID, generationID, owningRepoID, "", recorder)
}

// LoadModulePrefixAndExternalCallsForStack is LoadModulePrefixAndExternalCalls
// with external module extraction scoped to the stack directory owning
// backendRelativePath. The prefix maps stay repo-wide because config
// resource addressing already keys off declaring file paths.
func (l PostgresDriftEvidenceLoader) LoadModulePrefixAndExternalCallsForStack(
	ctx context.Context,
	scopeID string,
	generationID string,
	owningRepoID string,
	backendRelativePath string,
	recorder unresolvedRecorder,
) (modulePrefixMap, moduleResolutionConfidenceMap, []ExternalModuleCall, error) {
	entries, err := l.loadModuleCallEntries(ctx, scopeID, generationID)
	if err != nil {
		return nil, nil, nil, err
	}
	prefixMap, confidenceMap := buildModulePrefixMapPure(ctx, entries, recorder)
	externalCalls := extractExternalModuleCallsForStack(ctx, owningRepoID, entries, backendRelativePath)
	return prefixMap, confidenceMap, externalCalls, nil
}

// ListIndexedGitModuleRepos returns active git repository scopes available for
// cross-repo external git module resolution.
func (l PostgresDriftEvidenceLoader) ListIndexedGitModuleRepos(
	ctx context.Context,
) ([]IndexedGitModuleRepo, error) {
	if l.DB == nil {
		return nil, nil
	}
	rows, err := l.DB.QueryContext(ctx, listActiveGitRepositoryScopesQuery)
	if err != nil {
		return nil, fmt.Errorf("list active git repository scopes: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []IndexedGitModuleRepo
	for rows.Next() {
		var item IndexedGitModuleRepo
		if err := rows.Scan(&item.ScopeID, &item.RepoID, &item.GenerationID, &item.RemoteURL, &item.RepoSlug); err != nil {
			return nil, fmt.Errorf("scan active git repository scope: %w", err)
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate active git repository scopes: %w", err)
	}
	return out, nil
}

// LoadConfigByAddressForSubdir loads config resources for a module repository
// anchored at (scopeID, generationID), scoped to subdir (or repo root when
// subdir is empty) so cross-repo git module calls can match leaf
// TerraformResource declarations inside the called module directory.
func (l PostgresDriftEvidenceLoader) LoadConfigByAddressForSubdir(
	ctx context.Context,
	scopeID string,
	generationID string,
	subdir string,
) (map[string]*tfconfigstate.ResourceRow, error) {
	cleanSubdir := strings.Trim(path.Clean(strings.TrimSpace(subdir)), "/")
	switch cleanSubdir {
	case "", ".":
		prefixMap, confidenceMap, err := l.BuildModulePrefixMap(ctx, scopeID, generationID, nopUnresolvedRecorder{})
		if err != nil {
			return nil, err
		}
		return l.LoadConfigByAddress(ctx, scopeID, generationID, prefixMap, confidenceMap)
	}

	rawModules, err := l.loadModuleCallEntries(ctx, scopeID, generationID)
	if err != nil {
		return nil, err
	}
	scopedModules := make([]moduleCallEntry, 0, len(rawModules))
	for _, entry := range rawModules {
		relPath, ok := trimSubdirPrefix(entry.effectiveRelativePath(), cleanSubdir)
		if !ok {
			continue
		}
		entry.path = relPath
		entry.relativePath = relPath
		scopedModules = append(scopedModules, entry)
	}
	prefixMap, confidenceMap := buildModulePrefixMapPure(ctx, scopedModules, nopUnresolvedRecorder{})

	rows, err := l.DB.QueryContext(ctx, listConfigResourcesForCommitQuery, scopeID, generationID)
	if err != nil {
		return nil, fmt.Errorf("list subdir config terraform_resources: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := map[string]*tfconfigstate.ResourceRow{}
	for rows.Next() {
		var raw []byte
		var relativePath string
		if err := rows.Scan(&raw, &relativePath); err != nil {
			return nil, fmt.Errorf("scan subdir config terraform_resources: %w", err)
		}
		entries, err := decodeJSONArray(raw, "terraform_resources")
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			if strings.TrimSpace(CoerceJSONString(entry["relative_path"])) == "" && strings.TrimSpace(relativePath) != "" {
				entry["relative_path"] = strings.TrimSpace(relativePath)
			}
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
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate subdir config terraform_resources: %w", err)
	}
	return out, nil
}

func trimSubdirPrefix(filePath, cleanSubdir string) (string, bool) {
	cleaned := strings.TrimPrefix(path.Clean(strings.TrimSpace(filePath)), "./")
	if cleaned == cleanSubdir {
		return ".", true
	}
	rel, ok := strings.CutPrefix(cleaned, cleanSubdir+"/")
	if !ok || rel == "" {
		return "", false
	}
	return rel, true
}

// ExternalModuleCallsByAddress indexes external module calls by canonical
// ModuleAddress for fast ancestor prefix lookup.
func ExternalModuleCallsByAddress(calls []ExternalModuleCall) map[string]ExternalModuleCall {
	if len(calls) == 0 {
		return nil
	}
	out := make(map[string]ExternalModuleCall, len(calls))
	for _, call := range calls {
		if call.ModuleAddress != "" {
			out[call.ModuleAddress] = call
		}
	}
	return out
}

// UnindexedResourceAddress strips per-instance "[...]" suffixes from both
// module segments and the trailing resource segment, producing the canonical
// static HCL address shape (e.g. "module.vpc.aws_subnet.priv").
func UnindexedResourceAddress(address string) (string, bool) {
	moduleNames, resourceAddr, ok := tfconfigstate.ParseModuleChainAndResource(address)
	if !ok {
		return "", false
	}
	if len(moduleNames) == 0 {
		return resourceAddr, true
	}
	return "module." + strings.Join(moduleNames, ".module.") + "." + resourceAddr, true
}

// MatchExternalModuleCall resolves a module-prefixed Terraform state resource
// address against externalByAddr using longest-prefix-first matching over the
// unindexed module call chain. Returns the matched call and the unindexed
// resource address relative to that module call.
func MatchExternalModuleCall(
	address string,
	externalByAddr map[string]ExternalModuleCall,
) (ExternalModuleCall, string, bool) {
	if len(externalByAddr) == 0 {
		return ExternalModuleCall{}, "", false
	}
	moduleNames, resourceAddr, ok := tfconfigstate.ParseModuleChainAndResource(address)
	if !ok || len(moduleNames) == 0 {
		return ExternalModuleCall{}, "", false
	}
	for i := len(moduleNames); i >= 1; i-- {
		prefix := "module." + strings.Join(moduleNames[:i], ".module.")
		call, found := externalByAddr[prefix]
		if !found {
			continue
		}
		relative := resourceAddr
		if i < len(moduleNames) {
			relative = "module." + strings.Join(moduleNames[i:], ".module.") + "." + resourceAddr
		}
		return call, relative, true
	}
	return ExternalModuleCall{}, "", false
}

// ExternalModuleStateResolution captures how a module-prefixed Terraform state
// address resolved against the owning repo's external module declarations and
// any indexed cross-repo git module repository.
type ExternalModuleStateResolution struct {
	Matched                bool
	Ambiguous              bool
	ModuleAddress          string
	ModuleSource           string
	Classification         string
	ModuleUID              string
	ResolvedResourceAddr   string
	ResolvedResourceType   string
	ResolvedResourceScope  string
	ResolvedResourceRepoID string
}

// ExternalModuleStateResolver caches active git repository scopes and subdir
// config loads across all state addresses processed in one runtime-drift pass.
type ExternalModuleStateResolver struct {
	Loader         PostgresDriftEvidenceLoader
	OverlaidConfig func(ctx context.Context, scopeID, generationID string) (OverlaidConfig, error)
	gitReposLoaded bool
	gitRepos       []IndexedGitModuleRepo
	subdirCache    map[string]map[string]*tfconfigstate.ResourceRow
}

// Resolve checks whether stateAddr belongs to an external module call in
// externalByAddr and, for external_git modules when indexed, resolves the leaf
// TerraformResource inside the module repository.
func (r *ExternalModuleStateResolver) Resolve(
	ctx context.Context,
	stateAddr string,
	externalByAddr map[string]ExternalModuleCall,
) (ExternalModuleStateResolution, error) {
	call, relativeAddr, ok := MatchExternalModuleCall(stateAddr, externalByAddr)
	if !ok {
		return ExternalModuleStateResolution{}, nil
	}
	res := ExternalModuleStateResolution{
		Matched:        true,
		Ambiguous:      call.Ambiguous,
		ModuleAddress:  call.ModuleAddress,
		ModuleSource:   call.ModuleSource,
		Classification: call.Classification,
		ModuleUID:      call.ModuleUID,
	}
	if call.Ambiguous || call.Classification != ExternalModuleClassificationExternalGit || r.Loader.DB == nil {
		return res, nil
	}
	repoKey, subdir, ok := ParseGitModuleSource(call.ModuleSource)
	if !ok {
		return res, nil
	}
	if !r.gitReposLoaded {
		repos, err := r.Loader.ListIndexedGitModuleRepos(ctx)
		if err != nil {
			return ExternalModuleStateResolution{}, err
		}
		r.gitRepos = repos
		r.gitReposLoaded = true
	}
	repo, found, ambiguous := MatchIndexedGitModuleRepo(repoKey, r.gitRepos)
	if ambiguous {
		res.Ambiguous = true
		return res, nil
	}
	if !found {
		return res, nil
	}
	modConfigs, err := r.loadModuleRepoConfig(ctx, repo, subdir)
	if err != nil {
		if errors.Is(err, ErrSecondaryModuleGenerationMismatch) {
			return res, nil
		}
		return ExternalModuleStateResolution{}, err
	}
	if cfgRow := modConfigs[relativeAddr]; cfgRow != nil {
		res.ResolvedResourceAddr = cfgRow.Address
		res.ResolvedResourceType = cfgRow.ResourceType
		res.ResolvedResourceScope = repo.ScopeID
		res.ResolvedResourceRepoID = repo.RepoID
	}
	return res, nil
}

func (r *ExternalModuleStateResolver) loadModuleRepoConfig(
	ctx context.Context,
	repo IndexedGitModuleRepo,
	subdir string,
) (map[string]*tfconfigstate.ResourceRow, error) {
	cacheKey := repo.ScopeID + "\x00" + repo.GenerationID + "\x00" + subdir
	if cached, ok := r.subdirCache[cacheKey]; ok {
		return cached, nil
	}
	var (
		rows map[string]*tfconfigstate.ResourceRow
		err  error
	)
	if r.OverlaidConfig != nil {
		overlaid, overlayErr := r.OverlaidConfig(ctx, repo.ScopeID, repo.GenerationID)
		if overlayErr != nil {
			if errors.Is(overlayErr, ErrSecondaryModuleGenerationMismatch) {
				if r.subdirCache == nil {
					r.subdirCache = map[string]map[string]*tfconfigstate.ResourceRow{}
				}
				r.subdirCache[cacheKey] = map[string]*tfconfigstate.ResourceRow{}
			}
			return nil, overlayErr
		}
		rows, err = overlaid.ConfigByAddressForSubdir(ctx, subdir)
		if err != nil {
			return nil, err
		}
	} else {
		rows, err = r.Loader.LoadConfigByAddressForSubdir(ctx, repo.ScopeID, repo.GenerationID, subdir)
		if err != nil {
			return nil, err
		}
	}
	if r.subdirCache == nil {
		r.subdirCache = map[string]map[string]*tfconfigstate.ResourceRow{}
	}
	r.subdirCache[cacheKey] = rows
	return rows, nil
}
