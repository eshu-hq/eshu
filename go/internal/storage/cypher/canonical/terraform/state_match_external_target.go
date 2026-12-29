// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package terraform

import (
	"path"
	"strings"

	tfconfigstate "github.com/eshu-hq/eshu/go/internal/contract/model/tfaddr"
)

type crossRepoTargetKind uint8

const (
	crossRepoTargetNone crossRepoTargetKind = iota
	crossRepoTargetGit
	crossRepoTargetCrossRepoLocal
)

type crossRepoTarget struct {
	kind     crossRepoTargetKind
	repoKey  string
	repoName string
	subdir   string
}

func parseCrossRepoTarget(
	modulePath string,
	moduleSource string,
	matcher ExternalModuleSourceMatcher,
) crossRepoTarget {
	if matcher.ParseGitSource != nil {
		if repoKey, subdir, ok := matcher.ParseGitSource(moduleSource); ok {
			return crossRepoTarget{
				kind:    crossRepoTargetGit,
				repoKey: strings.ToLower(strings.TrimSpace(repoKey)),
				subdir:  cleanModuleSubdir(subdir),
			}
		}
	}
	if repoName, subdir, ok := parseCrossRepoLocalTarget(modulePath, moduleSource); ok {
		return crossRepoTarget{
			kind:     crossRepoTargetCrossRepoLocal,
			repoName: repoName,
			subdir:   cleanModuleSubdir(subdir),
		}
	}
	return crossRepoTarget{kind: crossRepoTargetNone}
}

func parseCrossRepoLocalTarget(modulePath, moduleSource string) (repoName, subdir string, ok bool) {
	trimmed := strings.TrimSpace(moduleSource)
	if !strings.HasPrefix(trimmed, "./") && !strings.HasPrefix(trimmed, "../") &&
		trimmed != "." && trimmed != ".." {
		return "", "", false
	}
	callSiteDir := path.Dir(strings.TrimSpace(modulePath))
	if callSiteDir == "" {
		callSiteDir = "."
	}
	cleaned := path.Clean(path.Join(callSiteDir, trimmed))
	if !strings.HasPrefix(cleaned, "../") {
		return "", "", false
	}
	rest := cleaned
	for strings.HasPrefix(rest, "../") {
		rest = strings.TrimPrefix(rest, "../")
	}
	if rest == "" || rest == "." || rest == ".." {
		return "", "", false
	}
	repoName, subdir, _ = strings.Cut(rest, "/")
	if repoName == "" {
		return "", "", false
	}
	return repoName, subdir, true
}

func candidateMatchesCrossRepoTarget(
	cand ExternalModuleResourceCandidate,
	target crossRepoTarget,
	matcher ExternalModuleSourceMatcher,
) bool {
	if !candidateMatchesTargetRepo(cand, target, matcher) {
		return false
	}
	if target.subdir == "" {
		return true
	}
	return pathWithinModuleSubdir(cand.TargetRelativePath, target.subdir)
}

func candidateMatchesTargetRepo(
	cand ExternalModuleResourceCandidate,
	target crossRepoTarget,
	matcher ExternalModuleSourceMatcher,
) bool {
	switch target.kind {
	case crossRepoTargetGit:
		norm := func(raw string) string {
			if matcher.NormalizeGitURL == nil {
				return strings.ToLower(strings.TrimSpace(raw))
			}
			return strings.ToLower(strings.TrimSpace(matcher.NormalizeGitURL(raw)))
		}
		normCanonical := norm(cand.TargetRepoNormalizedRemote)
		normRaw := norm(cand.TargetRepoRemoteURL)
		if normCanonical != "" || normRaw != "" {
			return normCanonical == target.repoKey || normRaw == target.repoKey
		}
		if _, slug, hasSlash := strings.Cut(target.repoKey, "/"); hasSlash && slug != "" {
			return strings.EqualFold(strings.Trim(strings.TrimSpace(cand.TargetRepoSlug), "/"), slug)
		}
		return false
	case crossRepoTargetCrossRepoLocal:
		if strings.EqualFold(strings.TrimSpace(cand.TargetRepoName), target.repoName) {
			return true
		}
		slug := strings.Trim(strings.TrimSpace(cand.TargetRepoSlug), "/")
		return slug != "" && strings.EqualFold(path.Base(slug), target.repoName)
	default:
		return false
	}
}

func cleanModuleSubdir(subdir string) string {
	cleaned := strings.Trim(path.Clean(strings.TrimSpace(subdir)), "/")
	if cleaned == "." {
		return ""
	}
	return cleaned
}

func pathWithinModuleSubdir(filePath, cleanSubdir string) bool {
	trimmed := strings.TrimSpace(filePath)
	if trimmed == "" {
		return false
	}
	cleaned := strings.TrimPrefix(path.Clean(trimmed), "./")
	if cleaned == "" || cleaned == "." {
		return false
	}
	return cleaned == cleanSubdir || strings.HasPrefix(cleaned, cleanSubdir+"/")
}

// ExtractModuleCallNames extracts unindexed HCL module call names from a
// Terraform state resource address, ordered innermost to outermost, together
// with the full unindexed module address (e.g. "module.platform.module.db").
// Returns ok=false for root resources (no module prefix) or malformed addresses.
func ExtractModuleCallNames(address string) (moduleNames []string, moduleAddress string, ok bool) {
	forward, _, ok := tfconfigstate.ParseModuleChainAndResource(address)
	if !ok || len(forward) == 0 {
		return nil, "", false
	}
	reversed := make([]string, len(forward))
	for i := range forward {
		reversed[i] = forward[len(forward)-1-i]
	}
	return reversed, "module." + strings.Join(forward, ".module."), true
}
