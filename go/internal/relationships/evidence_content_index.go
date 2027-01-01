// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"path"
	"strings"

	"github.com/eshu-hq/eshu-sdk/factschema"
	codegraphv1 "github.com/eshu-hq/eshu-sdk/factschema/codegraph/v1"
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

// decodedStructuredBuckets caches typed factschema decodes performed once
// during buildEvidenceIndexes so coverage flags and per-envelope extractors
// share the exact same decoded slices without decoding any bucket twice.
type decodedStructuredBuckets struct {
	helmCharts        []codegraphv1.HelmChart
	helmValues        []codegraphv1.HelmValues
	kustomizeOverlays []codegraphv1.KustomizeOverlay
	argoApplications  []codegraphv1.ArgoCDApplication
	argoAppSets       []codegraphv1.ArgoCDApplicationSet
}

func buildEvidenceIndexes(envelopes []facts.Envelope) (
	evidenceContentIndex,
	structuredFileCoverage,
	cloudFormationExportIndex,
	map[int]decodedStructuredBuckets,
) {
	contentIndex := make(evidenceContentIndex)
	var coverage structuredFileCoverage
	var cfnExports cloudFormationExportIndex
	var decodedByIndex map[int]decodedStructuredBuckets
	// Keys whose ApplicationSet has generator repos, and keys whose raw content
	// holds a Go template expression. A file in both sets mixes literal and
	// templated sources, so the raw path must still render the templated ones.
	var generatorAppSets map[structuredFileKey]struct{}
	var templatedContent map[structuredFileKey]struct{}

	for i, envelope := range envelopes {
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
			var decoded decodedStructuredBuckets
			var hasDecoded bool

			if hasDecodableRawBucketRows(parsedFileData, "helm_charts") {
				charts, _ := factschema.DecodeParsedFileDataHelmCharts(parsedFileData)
				if len(charts) > 0 {
					decoded.helmCharts = charts
					hasDecoded = true
					flags.helmDeps = true
					if hasDecodedHelmHomeAndSources(charts) {
						flags.helmHomeAndSources = true
					}
				}
			}
			if hasDecodableRawBucketRows(parsedFileData, "helm_values") {
				values, _ := factschema.DecodeParsedFileDataHelmValues(parsedFileData)
				if len(values) > 0 {
					decoded.helmValues = values
					hasDecoded = true
					flags.helmDeps = true
				}
			}
			if hasDecodableRawBucketRows(parsedFileData, "kustomize_overlays") {
				overlays, _ := factschema.DecodeParsedFileDataKustomizeOverlays(parsedFileData)
				if len(overlays) > 0 {
					decoded.kustomizeOverlays = overlays
					hasDecoded = true
					flags.kustomize = true
				}
			}
			var hasGenAppSet bool
			if hasDecodableRawBucketRows(parsedFileData, "argocd_applications") {
				apps, _ := factschema.DecodeParsedFileDataArgoCDApplications(parsedFileData)
				if len(apps) > 0 {
					decoded.argoApplications = apps
					hasDecoded = true
				}
			}
			if hasDecodableRawBucketRows(parsedFileData, "argocd_applicationsets") {
				appSets, _ := factschema.DecodeParsedFileDataArgoCDApplicationSets(parsedFileData)
				if len(appSets) > 0 {
					decoded.argoAppSets = appSets
					hasDecoded = true
				}
			}
			if len(decoded.argoApplications) > 0 || len(decoded.argoAppSets) > 0 {
				flags.argocd = true
				for _, appSet := range decoded.argoAppSets {
					if len(csvValues(appSet.GeneratorSourceRepos)) > 0 {
						hasGenAppSet = true
						if len(csvValues(appSet.TemplateSourceRepos)) == 0 {
							flags.argocd = false
						}
					}
				}
			}
			if hasStructuredAnsibleBucket(parsedFileData) {
				flags.ansible = true
			}
			if hasDecoded {
				if decodedByIndex == nil {
					decodedByIndex = make(map[int]decodedStructuredBuckets)
				}
				decodedByIndex[i] = decoded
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
	return contentIndex, coverage, cfnExports, decodedByIndex
}

// hasDecodableRawBucketRows is a zero-alloc pre-filter before calling a typed
// factschema slice decoder: it returns true only when key holds []map[string]any
// with len > 0 or []any containing at least one map[string]any row. Coverage
// itself is then decided strictly by the typed factschema decoder's output.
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

// hasDecodedHelmHomeAndSources reports whether every decoded HelmChart carries
// Chart.yaml home and sources metadata. eshu-parser v0.4.0 emits only name,
// dependencies, and dependency_repositories, so this returns false for v0.4.0
// payloads and lets raw Chart.yaml home/sources extraction run while still
// suppressing raw dependency duplication.
func hasDecodedHelmHomeAndSources(charts []codegraphv1.HelmChart) bool {
	if len(charts) == 0 {
		return false
	}
	for _, chart := range charts {
		_, hasHome := chart.Attributes["home"]
		_, hasSources := chart.Attributes["sources"]
		if !hasHome || !hasSources {
			return false
		}
	}
	return true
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
