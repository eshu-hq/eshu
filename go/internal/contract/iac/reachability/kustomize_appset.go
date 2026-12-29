// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iacreachability

import (
	"fmt"
	"net/url"
	"path"
	"sort"
	"strings"
)

const maxExpandedAppSetElements = 1024

func expandAppSetGenerators(
	appSet argoAppSetRecord,
	allRepoIDs []string,
	collector *kustomizeCollector,
	repos map[string]RepoMetadata,
) ([]map[string]string, bool) {
	var all []map[string]string
	hasDynamic := false
	for _, g := range appSet.generators {
		elems, dyn := evalArgoGenerator(g, appSet.sourceRepoID, allRepoIDs, collector, repos)
		if dyn {
			hasDynamic = true
		}
		all = appendBoundedParams(all, elems)
	}
	return all, hasDynamic
}

func evalArgoGenerator(
	g argoGeneratorSpec,
	sourceRepoID string,
	allRepoIDs []string,
	collector *kustomizeCollector,
	repos map[string]RepoMetadata,
) ([]map[string]string, bool) {
	switch g.kind {
	case "list":
		return g.elements, false

	case "git_dirs":
		targetRepos := resolveArgoTargetRepos(g.repoURL, sourceRepoID, allRepoIDs, repos)
		var out []map[string]string
		for _, repoID := range targetRepos {
			dirs := sortedMapKeys(collector.repoDirs[repoID])
			for _, d := range dirs {
				if !matchesGitDirEntries(d, g.dirs) {
					continue
				}
				out = append(out, buildPathParamMap(d, ""))
				if len(out) >= maxExpandedAppSetElements {
					return out, false
				}
			}
		}
		return out, false

	case "git_files":
		targetRepos := resolveArgoTargetRepos(g.repoURL, sourceRepoID, allRepoIDs, repos)
		var out []map[string]string
		for _, repoID := range targetRepos {
			files := append([]yamlConfigFileParams(nil), collector.yamlFileParams[repoID]...)
			sort.Slice(files, func(i, j int) bool { return files[i].relativePath < files[j].relativePath })
			for _, f := range files {
				if !matchesGitDirEntries(f.relativePath, g.files) {
					continue
				}
				params := buildPathParamMap(path.Dir(f.relativePath), path.Base(f.relativePath))
				for k, v := range f.params {
					params[k] = v
				}
				out = append(out, params)
				if len(out) >= maxExpandedAppSetElements {
					return out, false
				}
			}
		}
		return out, false

	case "matrix":
		if len(g.generators) == 0 {
			return nil, false
		}
		acc := []map[string]string{{}}
		hasDynamic := false
		for _, child := range g.generators {
			elems, dyn := evalArgoGenerator(child, sourceRepoID, allRepoIDs, collector, repos)
			if dyn {
				hasDynamic = true
				if len(elems) == 0 {
					continue
				}
			}
			if len(elems) == 0 {
				return nil, false
			}
			next := make([]map[string]string, 0, min(len(acc)*len(elems), maxExpandedAppSetElements))
			for _, left := range acc {
				for _, right := range elems {
					next = append(next, mergeParamMaps(left, right))
					if len(next) >= maxExpandedAppSetElements {
						break
					}
				}
				if len(next) >= maxExpandedAppSetElements {
					break
				}
			}
			acc = next
		}
		if hasDynamic && len(acc) == 1 && len(acc[0]) == 0 {
			return nil, true
		}
		return acc, hasDynamic

	case "merge":
		if len(g.generators) == 0 {
			return nil, false
		}
		base, hasDynamic := evalArgoGenerator(g.generators[0], sourceRepoID, allRepoIDs, collector, repos)
		if len(base) == 0 && !hasDynamic {
			return nil, false
		}
		out := make([]map[string]string, len(base))
		for i, m := range base {
			out[i] = mergeParamMaps(m, nil)
		}
		for _, child := range g.generators[1:] {
			overrides, dyn := evalArgoGenerator(child, sourceRepoID, allRepoIDs, collector, repos)
			if dyn {
				hasDynamic = true
			}
			for _, ov := range overrides {
				for i, cur := range out {
					if mergeKeysMatch(cur, ov, g.mergeKeys) {
						out[i] = mergeParamMaps(cur, ov)
					}
				}
			}
		}
		return out, hasDynamic

	default:
		return nil, true
	}
}

func matchesGitDirEntries(dir string, entries []argoGitDirEntry) bool {
	included := false
	for _, e := range entries {
		if !e.exclude && matchPathGlob(e.path, dir) {
			included = true
			break
		}
	}
	if !included {
		return false
	}
	for _, e := range entries {
		if e.exclude && matchPathGlob(e.path, dir) {
			return false
		}
	}
	return true
}

func buildPathParamMap(dir, filename string) map[string]string {
	params := map[string]string{}
	if dir != "" && dir != "." {
		base := path.Base(dir)
		params["path"] = dir
		params["path.basename"] = base
		params["path.basenameNormalized"] = normalizeArgoBasename(base)
		for i, seg := range strings.Split(dir, "/") {
			params[fmt.Sprintf("path[%d]", i)] = seg
		}
	}
	if filename != "" {
		params["path.filename"] = filename
	}
	return params
}

func normalizeArgoBasename(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(name) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	if len(out) > 63 {
		out = strings.TrimRight(out[:63], "-")
	}
	return out
}

func mergeParamMaps(left, right map[string]string) map[string]string {
	out := make(map[string]string, len(left)+len(right))
	for k, v := range left {
		out[k] = v
	}
	for k, v := range right {
		out[k] = v
	}
	return out
}

func mergeKeysMatch(base, override map[string]string, keys []string) bool {
	if len(keys) == 0 {
		return false
	}
	for _, k := range keys {
		bv, ok1 := base[k]
		ov, ok2 := override[k]
		if !ok1 || !ok2 || bv != ov {
			return false
		}
	}
	return true
}

func renderArgoTemplate(tmpl string, params map[string]string) string {
	if !hasTemplateExpr(tmpl) || len(params) == 0 {
		return tmpl
	}
	return argoPlaceholderPattern.ReplaceAllStringFunc(tmpl, func(match string) string {
		var key string
		switch {
		case strings.HasPrefix(match, "{{") && strings.HasSuffix(match, "}}"):
			key = strings.TrimPrefix(strings.TrimSpace(match[2:len(match)-2]), ".")
		case strings.HasPrefix(match, "${") && strings.HasSuffix(match, "}"):
			key = strings.TrimSpace(match[2 : len(match)-1])
		default:
			return match
		}
		if val, ok := params[key]; ok {
			return val
		}
		return match
	})
}

func resolveArgoTargetReposForDynamic(repoURL, sourceRepoID string, candidateRepoIDs []string, repos map[string]RepoMetadata) []string {
	if hasTemplateExpr(repoURL) {
		return candidateRepoIDs
	}
	return resolveArgoTargetRepos(repoURL, sourceRepoID, candidateRepoIDs, repos)
}

func resolveArgoTargetRepos(repoURL, sourceRepoID string, candidateRepoIDs []string, repos map[string]RepoMetadata) []string {
	trimmed := strings.TrimSpace(repoURL)
	if trimmed == "" {
		if sourceRepoID == "" {
			return nil
		}
		for _, id := range candidateRepoIDs {
			if id == sourceRepoID {
				return []string{sourceRepoID}
			}
		}
		return nil
	}

	normURL, slug, tail := parseGitRepoURLParts(trimmed)
	var matched []string
	if len(repos) > 0 {
		for _, repoID := range candidateRepoIDs {
			if strings.EqualFold(repoID, trimmed) {
				matched = append(matched, repoID)
				continue
			}
			meta, ok := repos[repoID]
			if !ok {
				continue
			}
			if repoMetadataMatches(meta, trimmed, normURL, slug, tail) {
				matched = append(matched, repoID)
			}
		}
		return matched
	}

	for _, repoID := range candidateRepoIDs {
		lowerID := strings.ToLower(strings.TrimSpace(repoID))
		if lowerID == strings.ToLower(trimmed) ||
			(normURL != "" && lowerID == normURL) ||
			(slug != "" && lowerID == slug) ||
			(tail != "" && lowerID == tail) {
			matched = append(matched, repoID)
		}
	}
	return matched
}

func repoMetadataMatches(meta RepoMetadata, rawURL, normURL, slug, tail string) bool {
	metaNorm, metaSlug, _ := parseGitRepoURLParts(meta.RemoteURL)
	if metaSlug == "" && strings.TrimSpace(meta.RepoSlug) != "" {
		metaSlug = strings.ToLower(strings.Trim(strings.TrimSpace(meta.RepoSlug), "/"))
	}
	if normURL != "" && metaNorm != "" {
		return normURL == metaNorm
	}
	if slug != "" && metaSlug != "" {
		return slug == metaSlug
	}
	if metaNorm == "" && metaSlug == "" && strings.TrimSpace(meta.Name) != "" {
		name := strings.ToLower(strings.TrimSpace(meta.Name))
		return name == strings.ToLower(rawURL) || (tail != "" && name == tail)
	}
	return false
}

func parseGitRepoURLParts(raw string) (normURL, slug, tail string) {
	candidate := strings.TrimSpace(raw)
	if candidate == "" {
		return "", "", ""
	}
	host, urlPath := "", ""
	switch {
	case strings.HasPrefix(candidate, "git@") && strings.Contains(candidate, ":"):
		rem := strings.TrimPrefix(candidate, "git@")
		if h, p, ok := strings.Cut(rem, ":"); ok {
			host, urlPath = h, p
		}
	case strings.Contains(candidate, "://"):
		if parsed, err := url.Parse(candidate); err == nil {
			host = parsed.Hostname()
			urlPath = parsed.Path
		}
	default:
		lower := strings.TrimSuffix(strings.ToLower(strings.Trim(candidate, "/")), ".git")
		if strings.Contains(lower, "/") {
			if first, rest, ok := strings.Cut(lower, "/"); ok && strings.Contains(first, ".") && rest != "" {
				host, urlPath = first, rest
			} else {
				return "", lower, path.Base(lower)
			}
		} else {
			return "", "", lower
		}
	}
	cleanPath := strings.TrimSuffix(strings.ToLower(strings.Trim(urlPath, "/")), ".git")
	if host == "" || cleanPath == "" {
		return "", "", ""
	}
	return "https://" + strings.ToLower(host) + "/" + cleanPath, cleanPath, path.Base(cleanPath)
}

func appendBoundedParams(dst, src []map[string]string) []map[string]string {
	for _, item := range src {
		if len(dst) >= maxExpandedAppSetElements {
			break
		}
		dst = append(dst, item)
	}
	return dst
}
