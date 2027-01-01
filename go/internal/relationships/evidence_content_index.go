// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"path"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

type evidenceContentIndex map[string][]indexedEvidenceFile

type indexedEvidenceFile struct {
	path    string
	content string
}

type structuredFileKey struct {
	repoID string
	path   string
}

type structuredFileFlags struct {
	helmDeps           bool
	helmHomeAndSources bool
	kustomize          bool
	argocd             bool
	ansible            bool
}

// structuredFileCoverage tracks which (repoID, filePath) pairs already have
// structured parsed_file_data buckets in the current discovery batch so
// sibling content facts skip covered raw YAML fallback branches for Helm
// dependencies (and home/sources once emitted), Kustomize, Argo CD, and
// Ansible.
type structuredFileCoverage map[structuredFileKey]structuredFileFlags

// cloudFormationExportIndex maps a literal CloudFormation cross-stack Export
// Name to the set of repository IDs exporting it in the current batch.
type cloudFormationExportIndex map[string]map[string]struct{}

func buildEvidenceIndexes(envelopes []facts.Envelope) (
	evidenceContentIndex,
	structuredFileCoverage,
	cloudFormationExportIndex,
) {
	contentIndex := make(evidenceContentIndex)
	var coverage structuredFileCoverage
	var cfnExports cloudFormationExportIndex
	// Keys whose ApplicationSet has generator repos, and keys whose raw content
	// holds a Go template expression. A file in both sets mixes literal and
	// templated sources, so the raw path must still render the templated ones.
	var generatorAppSets map[structuredFileKey]struct{}
	var templatedContent map[structuredFileKey]struct{}

	for _, envelope := range envelopes {
		if envelope.IsTombstone {
			continue
		}
		repoID, filePath, content := envelopeContentIdentity(envelope)
		if repoID != "" && filePath != "" && strings.TrimSpace(content) != "" {
			if strings.Contains(content, "{{") {
				if templatedContent == nil {
					templatedContent = make(map[structuredFileKey]struct{})
				}
				templatedContent[structuredFileKey{repoID: repoID, path: normalizeStructuredCoveragePath(filePath)}] = struct{}{}
			}
			contentIndex[repoID] = append(contentIndex[repoID], indexedEvidenceFile{
				path:    filePath,
				content: content,
			})
		}

		parsedFileData := envelopeParsedFileData(envelope)
		if len(parsedFileData) == 0 {
			continue
		}

		if filePath != "" {
			var flags structuredFileFlags
			hasHelmCharts := hasDecodableRawBucketRows(parsedFileData, "helm_charts")
			if hasHelmCharts || hasDecodableRawBucketRows(parsedFileData, "helm_values") {
				flags.helmDeps = true
				if hasHelmCharts && hasRawHelmHomeAndSources(parsedFileData) {
					flags.helmHomeAndSources = true
				}
			}
			if hasDecodableRawBucketRows(parsedFileData, "kustomize_overlays") {
				flags.kustomize = true
			}
			argoCovered, hasGenAppSet := inspectRawArgoCDBuckets(parsedFileData)
			if argoCovered {
				flags.argocd = true
			}
			if hasStructuredAnsibleBucket(parsedFileData) {
				flags.ansible = true
			}
			if flags.helmDeps || flags.helmHomeAndSources || flags.kustomize || flags.argocd || flags.ansible || hasGenAppSet {
				key := structuredFileKey{
					repoID: repoID,
					path:   normalizeStructuredCoveragePath(filePath),
				}
				if hasGenAppSet {
					if generatorAppSets == nil {
						generatorAppSets = make(map[structuredFileKey]struct{})
					}
					generatorAppSets[key] = struct{}{}
				}
				if flags.helmDeps || flags.helmHomeAndSources || flags.kustomize || flags.argocd || flags.ansible {
					if coverage == nil {
						coverage = make(structuredFileCoverage)
					}
					prev := coverage[key]
					prev.helmDeps = prev.helmDeps || flags.helmDeps
					prev.helmHomeAndSources = prev.helmHomeAndSources || flags.helmHomeAndSources
					prev.kustomize = prev.kustomize || flags.kustomize
					prev.argocd = prev.argocd || flags.argocd
					prev.ansible = prev.ansible || flags.ansible
					coverage[key] = prev
				}
			}
		}

		if repoID != "" && (hasDecodableRawBucketRows(parsedFileData, "cloudformation_cross_stack_exports") || hasDecodableRawBucketRows(parsedFileData, "cloudformation_outputs")) {
			if cfnExports == nil {
				cfnExports = make(cloudFormationExportIndex)
			}
			indexCloudFormationExports(cfnExports, repoID, parsedFileData)
		}
	}
	for key := range generatorAppSets {
		if _, templated := templatedContent[key]; templated {
			if coverage != nil {
				flags := coverage[key]
				flags.argocd = false
				coverage[key] = flags
			}
		}
	}
	return contentIndex, coverage, cfnExports
}

// hasDecodableRawBucketRows mirrors factschema's tolerant slice decoder without
// allocating typed structs: it accepts only []map[string]any or []any carrying
// at least one map[string]any row, so malformed non-object rows or single-object
// buckets never mark a file covered and suppress raw YAML fallback.
func hasDecodableRawBucketRows(parsedFileData map[string]any, key string) bool {
	raw, ok := parsedFileData[key]
	if !ok || raw == nil {
		return false
	}
	switch v := raw.(type) {
	case []map[string]any:
		return len(v) > 0
	case []any:
		for _, item := range v {
			if _, ok := item.(map[string]any); ok {
				return true
			}
		}
		return false
	default:
		return false
	}
}

func (c structuredFileCoverage) coversHelm(repoID, filePath string) bool {
	if len(c) == 0 || filePath == "" {
		return false
	}
	flags := c[structuredFileKey{repoID: repoID, path: normalizeStructuredCoveragePath(filePath)}]
	return flags.helmDeps && flags.helmHomeAndSources
}

func (c structuredFileCoverage) coversHelmDependencies(repoID, filePath string) bool {
	if len(c) == 0 || filePath == "" {
		return false
	}
	return c[structuredFileKey{repoID: repoID, path: normalizeStructuredCoveragePath(filePath)}].helmDeps
}

func (c structuredFileCoverage) coversKustomize(repoID, filePath string) bool {
	if len(c) == 0 || filePath == "" {
		return false
	}
	return c[structuredFileKey{repoID: repoID, path: normalizeStructuredCoveragePath(filePath)}].kustomize
}

func (c structuredFileCoverage) coversArgoCD(repoID, filePath string) bool {
	if len(c) == 0 || filePath == "" {
		return false
	}
	return c[structuredFileKey{repoID: repoID, path: normalizeStructuredCoveragePath(filePath)}].argocd
}

func (c structuredFileCoverage) coversAnsible(repoID, filePath string) bool {
	if len(c) == 0 || filePath == "" {
		return false
	}
	return c[structuredFileKey{repoID: repoID, path: normalizeStructuredCoveragePath(filePath)}].ansible
}

func normalizeStructuredCoveragePath(raw string) string {
	cleaned := path.Clean(strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/"))
	cleaned = strings.TrimPrefix(cleaned, "./")
	if cleaned == "." {
		return ""
	}
	return cleaned
}

// hasRawHelmHomeAndSources reports whether every raw parsed_file_data.helm_charts
// row carries Chart.yaml home and sources metadata without allocating a typed
// factschema decode during coverage index construction. eshu-parser v0.4.0 emits
// only name, dependencies, and dependency_repositories, so this returns false
// for v0.4.0 payloads and lets raw Chart.yaml home/sources extraction run while
// still suppressing raw dependency duplication.
func hasRawHelmHomeAndSources(parsedFileData map[string]any) bool {
	charts := payloadAnyMapSlice(parsedFileData["helm_charts"])
	if len(charts) == 0 {
		return false
	}
	for _, chart := range charts {
		_, hasHome := chart["home"]
		_, hasSources := chart["sources"]
		if !hasHome || !hasSources {
			return false
		}
	}
	return true
}

// inspectRawArgoCDBuckets inspects raw argocd_applications and
// argocd_applicationsets buckets in one zero-decode pass, returning whether
// structured Argo CD coverage holds and whether any ApplicationSet declares
// generator_source_repos (which may mix literal and templated repoURLs).
func inspectRawArgoCDBuckets(parsedFileData map[string]any) (covered, hasGenerator bool) {
	hasApps := hasDecodableRawBucketRows(parsedFileData, "argocd_applications")
	hasAppSets := hasDecodableRawBucketRows(parsedFileData, "argocd_applicationsets")
	if !hasApps && !hasAppSets {
		return false, false
	}
	covered = true
	if !hasAppSets {
		return true, false
	}
	for _, row := range payloadAnyMapSlice(parsedFileData["argocd_applicationsets"]) {
		if len(csvValues(stringValue(row["generator_source_repos"]))) > 0 {
			hasGenerator = true
			if len(csvValues(stringValue(row["template_source_repos"]))) == 0 {
				covered = false
			}
		}
	}
	return covered, hasGenerator
}

func indexCloudFormationExports(
	exports cloudFormationExportIndex,
	repoID string,
	parsedFileData map[string]any,
) {
	record := func(rawName string) {
		name := normalizeCloudFormationLiteral(rawName)
		if name == "" {
			return
		}
		if exports[name] == nil {
			exports[name] = make(map[string]struct{})
		}
		exports[name][repoID] = struct{}{}
	}

	for _, row := range payloadAnyMapSlice(parsedFileData["cloudformation_cross_stack_exports"]) {
		record(stringValue(row["name"]))
	}
	for _, row := range payloadAnyMapSlice(parsedFileData["cloudformation_outputs"]) {
		record(stringValue(row["export_name"]))
	}
}

func normalizeCloudFormationLiteral(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "<nil>" {
		return ""
	}
	if strings.HasPrefix(trimmed, "map[") || strings.Contains(trimmed, "${") {
		return ""
	}
	return trimmed
}

func envelopeContentIdentity(envelope facts.Envelope) (string, string, string) {
	// TODO(#4783 W1): fact kind "content" has no typed struct yet (producer
	// go/internal/collector/git/content/envelopes.go emits
	// content_path/content_body/artifact_type). This helper is fact-kind-agnostic
	// — it also serves the typed "file" kind (codegraphv1.File), which carries no
	// outer content field by design — so it cannot route through one decode seam
	// today. Route each caller through its kind's decode seam once the content
	// family lands in sdk/go/factschema.
	filePath, _ := envelope.Payload["relative_path"].(string)
	content, _ := envelope.Payload["content"].(string)

	// The Go collector emits content_path/content_body while some tests and
	// older facts use relative_path/content. Support both payload shapes.
	if filePath == "" {
		filePath, _ = envelope.Payload["content_path"].(string)
	}
	if content == "" {
		content, _ = envelope.Payload["content_body"].(string)
	}

	return sourceRepositoryIDFromEnvelope(envelope), filePath, content
}
