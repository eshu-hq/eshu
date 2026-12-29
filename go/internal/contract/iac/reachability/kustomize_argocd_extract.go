// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iacreachability

import (
	"errors"
	"io"
	"strings"

	"gopkg.in/yaml.v3"
)

// NeedsRepoMetadata reports whether filesByRepo contains at least one YAML file
// with an ArgoCD Application or ApplicationSet carrying a non-empty repoURL,
// or a kustomization file with a valid cross-repo reference, signaling that
// callers should populate Options.Repos for accurate cross-repo resolution.
func NeedsRepoMetadata(filesByRepo map[string][]File) bool {
	for _, files := range filesByRepo {
		for _, file := range files {
			if !isYAMLRelativePath(file.RelativePath) || file.Content == "" {
				continue
			}
			if isKustomizationFile(file.RelativePath) && fileHasCrossRepoKustomizeRef(file.Content) {
				return true
			}
			if !strings.Contains(file.Content, "repoURL") || !strings.Contains(file.Content, "Application") {
				continue
			}
			if fileHasArgoCDRepoURL(file.Content) {
				return true
			}
		}
	}
	return false
}

func fileHasCrossRepoKustomizeRef(content string) bool {
	if !strings.Contains(content, "//") {
		return false
	}
	var doc struct {
		Bases      []string `yaml:"bases"`
		Resources  []string `yaml:"resources"`
		Components []string `yaml:"components"`
	}
	var refs []string
	if err := yaml.Unmarshal([]byte(content), &doc); err == nil {
		refs = append(refs, doc.Bases...)
		refs = append(refs, doc.Resources...)
		refs = append(refs, doc.Components...)
	}
	if len(refs) == 0 {
		for rest := content; ; {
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
	for _, ref := range refs {
		if _, _, ok := parseCrossRepoKustomizeRef(ref); ok {
			return true
		}
	}
	return false
}

func fileHasArgoCDRepoURL(content string) bool {
	dec := yaml.NewDecoder(strings.NewReader(content))
	for {
		var raw map[string]any
		if err := dec.Decode(&raw); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return false
		}
		if len(raw) == 0 {
			continue
		}
		kind, _ := raw["kind"].(string)
		if kind != "Application" && kind != "ApplicationSet" {
			continue
		}
		spec, _ := raw["spec"].(map[string]any)
		if spec == nil {
			continue
		}
		if kind == "Application" {
			for _, src := range extractArgoSources(spec) {
				if src.repoURL != "" {
					return true
				}
			}
			continue
		}
		if tmpl, ok := spec["template"].(map[string]any); ok {
			if tmplSpec, ok := tmpl["spec"].(map[string]any); ok {
				for _, src := range extractArgoSources(tmplSpec) {
					if src.repoURL != "" {
						return true
					}
				}
			}
		}
		if gens, ok := spec["generators"].([]any); ok {
			if rawGeneratorsHaveRepoURL(gens) {
				return true
			}
		}
	}
	return false
}

func rawGeneratorsHaveRepoURL(gens []any) bool {
	for _, item := range gens {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if gitMap, ok := m["git"].(map[string]any); ok {
			if repoURL, _ := gitMap["repoURL"].(string); strings.TrimSpace(repoURL) != "" {
				return true
			}
		}
		for _, nestedKey := range []string{"matrix", "merge"} {
			if nested, ok := m[nestedKey].(map[string]any); ok {
				if children, ok := nested["generators"].([]any); ok && rawGeneratorsHaveRepoURL(children) {
					return true
				}
			}
		}
	}
	return false
}

func collectStructuredGitOpsDocs(c *kustomizeCollector, file File, knownNames map[string]struct{}, tokens *fileTokenCache) bool {
	dec := yaml.NewDecoder(strings.NewReader(file.Content))
	matched := false
	for {
		var raw map[string]any
		if err := dec.Decode(&raw); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return matched
		}
		if len(raw) == 0 {
			continue
		}
		apiVersion, _ := raw["apiVersion"].(string)
		kind, _ := raw["kind"].(string)
		spec, _ := raw["spec"].(map[string]any)
		if spec == nil {
			continue
		}
		lowerAPI := strings.ToLower(strings.TrimSpace(apiVersion))

		switch {
		case kind == "Application" && (lowerAPI == "" || strings.HasPrefix(lowerAPI, "argoproj.io/")):
			sources := extractArgoSources(spec)
			if len(sources) == 0 {
				continue
			}
			matched = true
			var matchedTokens []string
			for _, src := range sources {
				if hasTemplateExpr(src.path) {
					matchedTokens = filterKnownKustomizeTokens(tokens.get(), knownNames)
					break
				}
			}
			c.argoApps = append(c.argoApps, argoAppRecord{
				sourceRepoID:  strings.Clone(file.RepoID),
				sourceFile:    strings.Clone(file.RelativePath),
				sources:       sources,
				matchedTokens: matchedTokens,
			})

		case kind == "ApplicationSet" && (lowerAPI == "" || strings.HasPrefix(lowerAPI, "argoproj.io/")):
			var tmplSources []argoSourceSpec
			if tmpl, ok := spec["template"].(map[string]any); ok {
				if tmplSpec, ok := tmpl["spec"].(map[string]any); ok {
					tmplSources = extractArgoSources(tmplSpec)
				}
			}
			if len(tmplSources) == 0 {
				continue
			}
			matched = true
			var gens []argoGeneratorSpec
			if rawGens, ok := spec["generators"].([]any); ok {
				gens = parseArgoGenerators(rawGens)
			}
			c.argoAppSets = append(c.argoAppSets, argoAppSetRecord{
				sourceRepoID:    strings.Clone(file.RepoID),
				sourceFile:      strings.Clone(file.RelativePath),
				templateSources: tmplSources,
				generators:      gens,
			})

		case kind == "Kustomization" && strings.HasPrefix(lowerAPI, "kustomize.toolkit.fluxcd.io/"):
			if specPath, ok := spec["path"].(string); ok && strings.TrimSpace(specPath) != "" {
				matched = true
				c.fluxKustomizations = append(c.fluxKustomizations, fluxKustomizationRecord{
					sourceRepoID: strings.Clone(file.RepoID),
					sourceFile:   strings.Clone(file.RelativePath),
					path:         strings.Clone(strings.TrimSpace(specPath)),
				})
			}
		}
	}
	return matched
}

func extractArgoSources(spec map[string]any) []argoSourceSpec {
	var out []argoSourceSpec
	addSource := func(m map[string]any) {
		if m == nil {
			return
		}
		repoURL, _ := m["repoURL"].(string)
		srcPath, _ := m["path"].(string)
		repoURL = strings.TrimSpace(repoURL)
		srcPath = strings.TrimSpace(srcPath)
		if repoURL == "" && srcPath == "" {
			return
		}
		out = append(out, argoSourceSpec{
			repoURL: strings.Clone(repoURL),
			path:    strings.Clone(srcPath),
		})
	}
	if src, ok := spec["source"].(map[string]any); ok {
		addSource(src)
	}
	if srcs, ok := spec["sources"].([]any); ok {
		for _, item := range srcs {
			if m, ok := item.(map[string]any); ok {
				addSource(m)
			}
		}
	}
	return out
}

func parseArgoGenerators(rawGens []any) []argoGeneratorSpec {
	out := make([]argoGeneratorSpec, 0, len(rawGens))
	for _, item := range rawGens {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		switch {
		case m["git"] != nil:
			if gitMap, ok := m["git"].(map[string]any); ok {
				out = append(out, parseArgoGitGenerator(gitMap)...)
			}
		case m["list"] != nil:
			if listMap, ok := m["list"].(map[string]any); ok {
				out = append(out, parseArgoListGenerator(listMap))
			}
		case m["matrix"] != nil:
			if matMap, ok := m["matrix"].(map[string]any); ok {
				rawChildren, _ := matMap["generators"].([]any)
				out = append(out, argoGeneratorSpec{
					kind:       "matrix",
					generators: parseArgoGenerators(rawChildren),
				})
			}
		case m["merge"] != nil:
			if mergeMap, ok := m["merge"].(map[string]any); ok {
				rawChildren, _ := mergeMap["generators"].([]any)
				var keys []string
				if rawKeys, ok := mergeMap["mergeKeys"].([]any); ok {
					for _, k := range rawKeys {
						if ks, ok := k.(string); ok && strings.TrimSpace(ks) != "" {
							keys = append(keys, strings.Clone(strings.TrimSpace(ks)))
						}
					}
				}
				out = append(out, argoGeneratorSpec{
					kind:       "merge",
					mergeKeys:  keys,
					generators: parseArgoGenerators(rawChildren),
				})
			}
		default:
			out = append(out, argoGeneratorSpec{kind: "dynamic"})
		}
	}
	return out
}

func parseArgoGitGenerator(gitMap map[string]any) []argoGeneratorSpec {
	repoURL, _ := gitMap["repoURL"].(string)
	repoURL = strings.Clone(strings.TrimSpace(repoURL))
	var out []argoGeneratorSpec
	if rawDirs, ok := gitMap["directories"].([]any); ok && len(rawDirs) > 0 {
		dirs := make([]argoGitDirEntry, 0, len(rawDirs))
		for _, item := range rawDirs {
			dm, ok := item.(map[string]any)
			if !ok {
				continue
			}
			p, _ := dm["path"].(string)
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			excl, _ := dm["exclude"].(bool)
			dirs = append(dirs, argoGitDirEntry{path: strings.Clone(p), exclude: excl})
		}
		if len(dirs) > 0 {
			out = append(out, argoGeneratorSpec{kind: "git_dirs", repoURL: repoURL, dirs: dirs})
		}
	}
	if rawFiles, ok := gitMap["files"].([]any); ok && len(rawFiles) > 0 {
		files := make([]argoGitDirEntry, 0, len(rawFiles))
		for _, item := range rawFiles {
			fm, ok := item.(map[string]any)
			if !ok {
				continue
			}
			p, _ := fm["path"].(string)
			p = strings.TrimSpace(p)
			if p != "" {
				excl, _ := fm["exclude"].(bool)
				files = append(files, argoGitDirEntry{path: strings.Clone(p), exclude: excl})
			}
		}
		if len(files) > 0 {
			out = append(out, argoGeneratorSpec{kind: "git_files", repoURL: repoURL, files: files})
		}
	}
	return out
}

func parseArgoListGenerator(listMap map[string]any) argoGeneratorSpec {
	spec := argoGeneratorSpec{kind: "list"}
	rawElems, _ := listMap["elements"].([]any)
	for _, item := range rawElems {
		em, ok := item.(map[string]any)
		if !ok {
			continue
		}
		flat := map[string]string{}
		flattenYAMLParams("", em, flat, maxYAMLConfigFileParams)
		if len(flat) > 0 {
			spec.elements = append(spec.elements, flat)
		}
	}
	return spec
}
