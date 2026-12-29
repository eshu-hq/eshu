// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iacreachability

import (
	"path"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	maxYAMLConfigFileBytes  = 32 * 1024
	maxYAMLConfigFileParams = 32
	maxYAMLConfigParamLen   = 128
)

type kustomizeCollector struct {
	repoDirs           map[string]map[string]struct{}
	edges              []kustomizeEdgeRecord
	argoApps           []argoAppRecord
	argoAppSets        []argoAppSetRecord
	fluxKustomizations []fluxKustomizationRecord
	legacyRefs         []legacyKustomizeRef
	yamlFileParams     map[string][]yamlConfigFileParams
}

func newKustomizeCollector() *kustomizeCollector {
	return &kustomizeCollector{
		repoDirs:       map[string]map[string]struct{}{},
		yamlFileParams: map[string][]yamlConfigFileParams{},
	}
}

type kustomizeEdgeRecord struct {
	sourceRepoID  string
	sourceDir     string
	sourceFile    string
	targetRepoURL string
	targetDir     string
	rawRef        string
}

type argoSourceSpec struct {
	repoURL string
	path    string
}

type argoAppRecord struct {
	sourceRepoID  string
	sourceFile    string
	sources       []argoSourceSpec
	matchedTokens []string
}

type argoGitDirEntry struct {
	path    string
	exclude bool
}

type argoGeneratorSpec struct {
	kind       string
	repoURL    string
	dirs       []argoGitDirEntry
	files      []argoGitDirEntry
	elements   []map[string]string
	mergeKeys  []string
	generators []argoGeneratorSpec
}

type argoAppSetRecord struct {
	sourceRepoID    string
	sourceFile      string
	templateSources []argoSourceSpec
	generators      []argoGeneratorSpec
}

type fluxKustomizationRecord struct {
	sourceRepoID string
	sourceFile   string
	path         string
}

type legacyKustomizeRef struct {
	sourceRepoID  string
	sourceFile    string
	rawPath       string
	dynamic       bool
	matchedTokens []string
}

type yamlConfigFileParams struct {
	relativePath string
	params       map[string]string
}

func isYAMLRelativePath(relativePath string) bool {
	lower := strings.ToLower(relativePath)
	return strings.HasSuffix(lower, ".yaml") || strings.HasSuffix(lower, ".yml")
}

func recordDiscoveredDirs(c *kustomizeCollector, repoID, relativePath string) {
	if c == nil || repoID == "" || relativePath == "" {
		return
	}
	dir := path.Dir(path.Clean(relativePath))
	if dir == "." || dir == "/" || dir == "" {
		return
	}
	dirs := c.repoDirs[repoID]
	if dirs == nil {
		dirs = map[string]struct{}{}
		c.repoDirs[repoID] = dirs
	}
	for cur := dir; cur != "." && cur != "/" && cur != ""; cur = path.Dir(cur) {
		if _, exists := dirs[cur]; exists {
			break
		}
		dirs[strings.Clone(cur)] = struct{}{}
	}
}

func collectKustomizeFile(c *kustomizeCollector, file File, knownNames map[string]struct{}, tokens *fileTokenCache) {
	if c == nil || file.Content == "" || !isYAMLRelativePath(file.RelativePath) {
		return
	}
	if isKustomizationFile(file.RelativePath) {
		collectKustomizationEdges(c, file)
		return
	}

	structuredMatched := false
	hasArgo := strings.Contains(file.Content, "Application") &&
		(strings.Contains(file.Content, "argoproj.io") || strings.Contains(file.Content, "kind:"))
	hasFlux := strings.Contains(file.Content, "Kustomization") &&
		strings.Contains(file.Content, "kustomize.toolkit.fluxcd.io")
	if hasArgo || hasFlux {
		structuredMatched = collectStructuredGitOpsDocs(c, file, knownNames, tokens)
	}
	if structuredMatched {
		return
	}

	if strings.Contains(file.Content, "path:") {
		collectLegacyKustomizeRefs(c, file, knownNames, tokens)
	}
	if len(file.Content) <= maxYAMLConfigFileBytes &&
		(!strings.Contains(file.Content, "apiVersion:") || !strings.Contains(file.Content, "kind:")) {
		collectYAMLConfigParams(c, file)
	}
}

func collectKustomizationEdges(c *kustomizeCollector, file File) {
	sourceDir := path.Dir(path.Clean(file.RelativePath))
	if sourceDir == "." || sourceDir == "/" {
		return
	}
	var doc struct {
		Bases      []string `yaml:"bases"`
		Resources  []string `yaml:"resources"`
		Components []string `yaml:"components"`
	}
	var refs []string
	if err := yaml.Unmarshal([]byte(file.Content), &doc); err == nil {
		refs = append(refs, doc.Bases...)
		refs = append(refs, doc.Resources...)
		refs = append(refs, doc.Components...)
	} else {
		for rest := file.Content; ; {
			line, after, hasNewline := strings.Cut(rest, "\n")
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "- ") {
				refs = append(refs, strings.Trim(strings.TrimSpace(strings.TrimPrefix(trimmed, "- ")), `"'`))
			}
			if !hasNewline {
				break
			}
			rest = after
		}
	}

	seen := map[string]struct{}{}
	for _, rawRef := range refs {
		rawRef = strings.TrimSpace(rawRef)
		if rawRef == "" {
			continue
		}
		if _, dup := seen[rawRef]; dup {
			continue
		}
		seen[rawRef] = struct{}{}
		if edge, ok := buildKustomizeEdge(file.RepoID, sourceDir, file.RelativePath, rawRef); ok {
			c.edges = append(c.edges, edge)
		}
	}
}

func buildKustomizeEdge(repoID, sourceDir, sourceFile, rawRef string) (kustomizeEdgeRecord, bool) {
	if targetRepoURL, targetDir, ok := parseCrossRepoKustomizeRef(rawRef); ok {
		return kustomizeEdgeRecord{
			sourceRepoID:  strings.Clone(repoID),
			sourceDir:     strings.Clone(sourceDir),
			sourceFile:    strings.Clone(sourceFile),
			targetRepoURL: strings.Clone(targetRepoURL),
			targetDir:     strings.Clone(targetDir),
			rawRef:        strings.Clone(rawRef),
		}, true
	}
	lower := strings.ToLower(rawRef)
	if strings.Contains(rawRef, "://") || strings.HasPrefix(lower, "git::") || strings.Contains(rawRef, "?") {
		return kustomizeEdgeRecord{}, false
	}
	if strings.HasSuffix(lower, ".yaml") || strings.HasSuffix(lower, ".yml") {
		if !isKustomizationFile(rawRef) {
			return kustomizeEdgeRecord{}, false
		}
		rawRef = path.Dir(rawRef)
	}
	cleaned := path.Clean(path.Join(sourceDir, rawRef))
	if cleaned == "." || cleaned == "/" || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return kustomizeEdgeRecord{}, false
	}
	return kustomizeEdgeRecord{
		sourceRepoID: strings.Clone(repoID),
		sourceDir:    strings.Clone(sourceDir),
		sourceFile:   strings.Clone(sourceFile),
		targetDir:    strings.Clone(cleaned),
		rawRef:       strings.Clone(rawRef),
	}, true
}

func parseCrossRepoKustomizeRef(raw string) (repoURL string, targetDir string, ok bool) {
	hadGitPrefix := strings.HasPrefix(strings.TrimSpace(raw), "git::")
	cleaned := strings.TrimPrefix(strings.TrimSpace(raw), "git::")
	if idx := strings.IndexByte(cleaned, '?'); idx >= 0 {
		cleaned = cleaned[:idx]
	}
	searchFrom := 0
	if schemeIdx := strings.Index(cleaned, "://"); schemeIdx >= 0 {
		searchFrom = schemeIdx + 3
	}
	relIdx := strings.Index(cleaned[searchFrom:], "//")
	if relIdx < 0 {
		return "", "", false
	}
	splitPos := searchFrom + relIdx
	repoPart := strings.TrimSpace(cleaned[:splitPos])
	subPath := cleanKustomizeDir(cleaned[splitPos+2:])
	if repoPart == "" || subPath == "" {
		return "", "", false
	}
	if strings.HasPrefix(repoPart, ".") || strings.HasPrefix(repoPart, "/") {
		return "", "", false
	}
	isRepoRef := hadGitPrefix || strings.Contains(repoPart, "://") || strings.HasPrefix(repoPart, "git@")
	if !isRepoRef {
		host, _, _ := strings.Cut(repoPart, "/")
		isRepoRef = strings.Contains(host, ".")
	}
	if !isRepoRef {
		return "", "", false
	}
	return repoPart, subPath, true
}

// looksKustomizeReference reports whether a legacy `path:` value plausibly
// names a Kustomize base or overlay directory.
func looksKustomizeReference(raw string) bool {
	norm := strings.ToLower(strings.Trim(strings.TrimSpace(raw), `"'`))
	norm = strings.TrimPrefix(norm, "./")
	return strings.HasPrefix(norm, "base/") ||
		strings.HasPrefix(norm, "bases/") ||
		strings.HasPrefix(norm, "overlays/") ||
		strings.Contains(norm, "/base/") ||
		strings.Contains(norm, "/bases/") ||
		strings.Contains(norm, "/overlays/")
}

func collectLegacyKustomizeRefs(c *kustomizeCollector, file File, knownNames map[string]struct{}, tokens *fileTokenCache) {
	var pending []string
	docHasAPIVersion, docHasKind, docIsGitOps := false, false, false
	flushDoc := func() {
		if !docHasAPIVersion || !docHasKind || docIsGitOps {
			for _, raw := range pending {
				dynamic := hasTemplateExpr(raw)
				var matched []string
				if dynamic {
					matched = filterKnownKustomizeTokens(tokens.get(), knownNames)
				}
				c.legacyRefs = append(c.legacyRefs, legacyKustomizeRef{
					sourceRepoID:  strings.Clone(file.RepoID),
					sourceFile:    strings.Clone(file.RelativePath),
					rawPath:       strings.Clone(raw),
					dynamic:       dynamic,
					matchedTokens: matched,
				})
			}
		}
		pending = nil
		docHasAPIVersion, docHasKind, docIsGitOps = false, false, false
	}
	for rest := file.Content; ; {
		line, after, hasNewline := strings.Cut(rest, "\n")
		trimmed := strings.TrimSpace(line)
		switch {
		case trimmed == "---":
			flushDoc()
		case strings.HasPrefix(trimmed, "apiVersion:"):
			docHasAPIVersion = true
			if strings.Contains(trimmed, "argoproj.io") || strings.Contains(trimmed, "kustomize.toolkit.fluxcd.io") {
				docIsGitOps = true
			}
		case strings.HasPrefix(trimmed, "kind:"):
			docHasKind = true
		case strings.HasPrefix(trimmed, "path:"):
			raw := strings.Trim(strings.TrimSpace(strings.TrimPrefix(trimmed, "path:")), `"'`)
			if raw != "" && looksKustomizeReference(raw) {
				pending = append(pending, raw)
			}
		}
		if !hasNewline {
			break
		}
		rest = after
	}
	flushDoc()
}

func collectYAMLConfigParams(c *kustomizeCollector, file File) {
	var raw map[string]any
	if err := yaml.Unmarshal([]byte(file.Content), &raw); err != nil || len(raw) == 0 {
		return
	}
	flat := map[string]string{}
	flattenYAMLParams("", raw, flat, maxYAMLConfigFileParams)
	if len(flat) == 0 {
		return
	}
	c.yamlFileParams[file.RepoID] = append(c.yamlFileParams[file.RepoID], yamlConfigFileParams{
		relativePath: strings.Clone(path.Clean(file.RelativePath)),
		params:       flat,
	})
}

func flattenYAMLParams(prefix string, m map[string]any, dst map[string]string, limit int) {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if len(dst) >= limit {
			return
		}
		fullKey := k
		if prefix != "" {
			fullKey = prefix + "." + k
		}
		switch v := m[k].(type) {
		case string:
			trimmed := strings.TrimSpace(v)
			if trimmed != "" && len(fullKey) <= maxYAMLConfigParamLen && len(trimmed) <= maxYAMLConfigParamLen {
				dst[strings.Clone(fullKey)] = strings.Clone(trimmed)
			}
		case int:
			dst[strings.Clone(fullKey)] = strconv.Itoa(v)
		case int64:
			dst[strings.Clone(fullKey)] = strconv.FormatInt(v, 10)
		case bool:
			dst[strings.Clone(fullKey)] = strconv.FormatBool(v)
		case map[string]any:
			flattenYAMLParams(fullKey, v, dst, limit)
		}
	}
}

func filterKnownKustomizeTokens(fileTokens []string, knownNames map[string]struct{}) []string {
	if len(fileTokens) == 0 || len(knownNames) == 0 {
		return nil
	}
	seen := map[string]struct{}{}
	var out []string
	for _, tok := range fileTokens {
		norm := strings.ToLower(strings.TrimSpace(tok))
		if _, known := knownNames[norm]; !known {
			continue
		}
		if _, dup := seen[norm]; dup {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, strings.Clone(norm))
	}
	return out
}

func hasTemplateExpr(s string) bool {
	return strings.Contains(s, "{{") || strings.Contains(s, "${")
}

func cleanKustomizeDir(raw string) string {
	trimmed := strings.Trim(strings.TrimSpace(raw), `"'`)
	if trimmed == "" {
		return ""
	}
	cleaned := path.Clean(strings.TrimPrefix(trimmed, "/"))
	if cleaned == "." || cleaned == "/" || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return ""
	}
	return cleaned
}
