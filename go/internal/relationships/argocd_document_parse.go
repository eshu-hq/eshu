// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"net/url"
	"strings"
)

// ArgoCD document parsing: turning one parsed YAML document into the repo
// URLs, destinations and generator targets the evidence appenders in
// argocd_evidence.go consume. Split out so document parsing stays separate
// from evidence emission (#5573, #13636).

type argocdDiscoveryTarget struct {
	repoURL string
	path    string
}

type argocdTemplateSourceSpec struct {
	repoURL string
	path    string
	chart   string
}

type argocdDestination struct {
	name      string
	namespace string
	server    string
}

func argocdApplicationRepoURLs(document map[string]any) []string {
	spec, _ := nestedMap(document, "spec")
	if spec == nil {
		return nil
	}
	var result []string
	if source, _ := nestedMap(spec, "source"); source != nil {
		if repoURL := stringValue(source["repoURL"]); repoURL != "" {
			result = append(result, repoURL)
		}
	}
	for _, item := range sliceValue(spec["sources"]) {
		source, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if repoURL := stringValue(source["repoURL"]); repoURL != "" {
			result = append(result, repoURL)
		}
	}
	return uniqueStrings(result)
}

func argocdDocumentDestinations(document map[string]any) []argocdDestination {
	spec, _ := nestedMap(document, "spec")
	if spec == nil {
		return nil
	}

	if strings.EqualFold(stringValue(document["kind"]), "ApplicationSet") {
		template, _ := nestedMap(spec, "template")
		templateSpec, _ := nestedMap(template, "spec")
		return uniqueDestinations([]argocdDestination{argocdDestinationFromSpec(templateSpec)})
	}

	return uniqueDestinations([]argocdDestination{argocdDestinationFromSpec(spec)})
}

func argocdApplicationSetDiscoveryTargets(document map[string]any) []argocdDiscoveryTarget {
	if !strings.EqualFold(stringValue(document["kind"]), "ApplicationSet") {
		return nil
	}
	spec, _ := nestedMap(document, "spec")
	if spec == nil {
		return nil
	}
	var targets []argocdDiscoveryTarget
	for _, generator := range collectGitGenerators(sliceValue(spec["generators"])) {
		repoURL := stringValue(generator["repoURL"])
		if repoURL == "" || isArgoTemplateString(repoURL) {
			continue
		}
		for _, fileEntry := range sliceValue(generator["files"]) {
			entry, ok := fileEntry.(map[string]any)
			if !ok {
				continue
			}
			path := stringValue(entry["path"])
			if path == "" || !isArgoCDGitFileGeneratorPath(path) {
				continue
			}
			targets = append(targets, argocdDiscoveryTarget{repoURL: repoURL, path: path})
		}
	}
	return targets
}

func argocdApplicationSetTemplateSources(document map[string]any) []string {
	if !strings.EqualFold(stringValue(document["kind"]), "ApplicationSet") {
		return nil
	}
	spec, _ := nestedMap(document, "spec")
	template, _ := nestedMap(spec, "template")
	templateSpec, _ := nestedMap(template, "spec")
	if templateSpec == nil {
		return nil
	}
	var sources []string
	for _, repoURL := range argocdApplicationRepoURLs(map[string]any{"spec": templateSpec}) {
		if isArgoTemplateString(repoURL) {
			continue
		}
		sources = append(sources, repoURL)
	}
	return uniqueStrings(sources)
}

func argocdApplicationSetTemplateSourceSpecs(document map[string]any) []argocdTemplateSourceSpec {
	if !strings.EqualFold(stringValue(document["kind"]), "ApplicationSet") {
		return nil
	}
	spec, _ := nestedMap(document, "spec")
	template, _ := nestedMap(spec, "template")
	templateSpec, _ := nestedMap(template, "spec")
	if templateSpec == nil {
		return nil
	}

	var sources []argocdTemplateSourceSpec
	appendSource := func(source map[string]any) {
		if source == nil {
			return
		}
		sourceSpec := argocdTemplateSourceSpec{
			repoURL: stringValue(source["repoURL"]),
			path:    stringValue(source["path"]),
			chart:   stringValue(source["chart"]),
		}
		if sourceSpec.repoURL == "" && sourceSpec.path == "" && sourceSpec.chart == "" {
			return
		}
		sources = append(sources, sourceSpec)
	}

	if source, _ := nestedMap(templateSpec, "source"); source != nil {
		appendSource(source)
	}
	for _, item := range sliceValue(templateSpec["sources"]) {
		source, ok := item.(map[string]any)
		if !ok {
			continue
		}
		appendSource(source)
	}
	return sources
}

func argocdDestinationFromSpec(spec map[string]any) argocdDestination {
	if spec == nil {
		return argocdDestination{}
	}
	destination, _ := nestedMap(spec, "destination")
	if destination == nil {
		return argocdDestination{}
	}
	return argocdDestination{
		name:      stringValue(destination["name"]),
		namespace: stringValue(destination["namespace"]),
		server:    stringValue(destination["server"]),
	}
}

func collectGitGenerators(items []any) []map[string]any {
	var result []map[string]any
	for _, item := range items {
		node, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if gitGen, _ := nestedMap(node, "git"); gitGen != nil {
			result = append(result, gitGen)
		}
		for _, key := range []string{"matrix", "merge"} {
			if nested, _ := nestedMap(node, key); nested != nil {
				result = append(result, collectGitGenerators(sliceValue(nested["generators"]))...)
			}
		}
	}
	return result
}

func argocdDestinationPlatformID(destination argocdDestination) string {
	if isArgoTemplateString(destination.name) || isArgoTemplateString(destination.server) {
		return ""
	}
	clusterName := normalizePlatformToken(destination.name)
	if clusterName != "" {
		return "platform:kubernetes:none:cluster/" + clusterName + ":none:none"
	}
	host := normalizePlatformToken(argocdDestinationHost(destination.server))
	if host == "" {
		return ""
	}
	return "platform:kubernetes:none:server/" + host + ":none:none"
}

func argocdDestinationHost(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	parsed, err := url.Parse(raw)
	if err == nil && parsed.Host != "" {
		return parsed.Host
	}
	return strings.TrimPrefix(strings.TrimPrefix(raw, "https://"), "http://")
}

// argocdApplicationSource pairs one ArgoCD Application source's repository
// URL with its own declared targetRevision (#5441 review round 8, P1-b).
type argocdApplicationSource struct {
	repoURL        string
	targetRevision string
}

// argocdApplicationSources walks an ArgoCD Application document's
// spec.source (singular) and spec.sources[] (plural, multi-source
// Applications) and returns each declared source's own repoURL/targetRevision
// pair, in document order. A source with no repoURL is skipped. A source
// with no targetRevision is kept (its repoURL still resolves a DEPLOYS_FROM
// edge) with an empty targetRevision -- never borrowed from a sibling
// source.
//
// This is deliberately per-source, unlike argocdApplicationRepoURLs,
// which flattens and dedupes every source down to a bare []string and is still
// the right shape for callers that only need distinct URLs (ApplicationSet
// template-source discovery). Discovering which repository an Application
// deploys from and which revision that deployment declares are two different
// questions, and the second one is answered per source, not once for the whole
// document.
func argocdApplicationSources(document map[string]any) []argocdApplicationSource {
	spec, _ := nestedMap(document, "spec")
	if spec == nil {
		return nil
	}
	var result []argocdApplicationSource
	if source, _ := nestedMap(spec, "source"); source != nil {
		if repoURL := stringValue(source["repoURL"]); repoURL != "" {
			result = append(result, argocdApplicationSource{
				repoURL:        repoURL,
				targetRevision: stringValue(source["targetRevision"]),
			})
		}
	}
	for _, item := range sliceValue(spec["sources"]) {
		source, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if repoURL := stringValue(source["repoURL"]); repoURL != "" {
			result = append(result, argocdApplicationSource{
				repoURL:        repoURL,
				targetRevision: stringValue(source["targetRevision"]),
			})
		}
	}
	return result
}

// argocdSourceRevisionDetails wraps one source's own targetRevision as the
// EvidenceFact.Details map matchCatalog's extraDetails parameter expects.
//
// This is the #5441 second-P0 fix (discoverArgoCDDocumentEvidence,
// argocd_evidence.go, is the evidence path that actually fires for a bare
// top-level ArgoCD Application YAML manifest, not discoverStructuredArgoCDEvidence
// — see the caller for the full mechanism), now paired per source (#5441
// review round 8, P1-b) instead of computing one document-wide revision and
// stamping it onto every resulting DEPLOYS_FROM edge: a multi-source
// Application declaring different revisions for different repositories
// would otherwise fabricate the first repo's revision onto every other
// repo's edge.
//
// Returns nil when the source declares no targetRevision, so the resulting
// evidence fact's Details carries no source_revision key at all rather than
// a fabricated empty one — matchCatalog already handles a nil extraDetails
// safely (ranging over a nil map merges nothing).
func argocdSourceRevisionDetails(targetRevision string) map[string]any {
	if targetRevision == "" {
		return nil
	}
	return map[string]any{"source_revision": targetRevision}
}

func normalizePlatformToken(raw string) string {
	raw = strings.TrimSpace(strings.ToLower(raw))
	if raw == "" {
		return ""
	}
	replacer := strings.NewReplacer(" ", "-", "\t", "-", "\n", "-", "\r", "-")
	return replacer.Replace(raw)
}

func uniqueDestinations(values []argocdDestination) []argocdDestination {
	if len(values) == 0 {
		return nil
	}
	seen := make(map[argocdDestination]struct{}, len(values))
	result := make([]argocdDestination, 0, len(values))
	for _, value := range values {
		if value.name == "" && value.server == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	return result
}
