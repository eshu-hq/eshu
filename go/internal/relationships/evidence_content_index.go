// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"path"
	"strings"

	"github.com/eshu-hq/eshu-sdk/factschema"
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
	coverage := make(structuredFileCoverage)
	cfnExports := make(cloudFormationExportIndex)
	// Keys whose ApplicationSet has generator repos, and keys whose raw content
	// holds a Go template expression. A file in both sets mixes literal and
	// templated sources, so the raw path must still render the templated ones.
	generatorAppSets := make(map[structuredFileKey]struct{})
	templatedContent := make(map[structuredFileKey]struct{})

	for _, envelope := range envelopes {
		if envelope.IsTombstone {
			continue
		}
		repoID, filePath, content := envelopeContentIdentity(envelope)
		if repoID != "" && filePath != "" && strings.TrimSpace(content) != "" {
			if strings.Contains(content, "{{") {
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
			key := structuredFileKey{
				repoID: repoID,
				path:   normalizeStructuredCoveragePath(filePath),
			}
			flags := coverage[key]
			if hasStructuredHelmBucket(parsedFileData) {
				flags.helmDeps = true
			}
			if hasStructuredHelmHomeAndSources(parsedFileData) {
				flags.helmHomeAndSources = true
			}
			if hasStructuredKustomizeBucket(parsedFileData) {
				flags.kustomize = true
			}
			if hasStructuredArgoCDBucket(parsedFileData) {
				flags.argocd = true
			}
			if hasGeneratorApplicationSet(parsedFileData) {
				generatorAppSets[key] = struct{}{}
			}
			if hasStructuredAnsibleBucket(parsedFileData) {
				flags.ansible = true
			}
			if flags.helmDeps || flags.helmHomeAndSources || flags.kustomize || flags.argocd || flags.ansible {
				coverage[key] = flags
			}
		}

		if repoID != "" {
			indexCloudFormationExports(cfnExports, repoID, parsedFileData)
		}
	}
	for key := range generatorAppSets {
		if _, templated := templatedContent[key]; templated {
			flags := coverage[key]
			flags.argocd = false
			coverage[key] = flags
		}
	}
	return contentIndex, coverage, cfnExports
}

// hasGeneratorApplicationSet reports whether parsed_file_data carries an
// ApplicationSet with generator_source_repos, the shape whose template may
// mix literal and templated repoURLs.
func hasGeneratorApplicationSet(parsedFileData map[string]any) bool {
	appSets, _ := factschema.DecodeParsedFileDataArgoCDApplicationSets(parsedFileData)
	for _, appSet := range appSets {
		if len(csvValues(appSet.GeneratorSourceRepos)) > 0 {
			return true
		}
	}
	return false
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

func hasStructuredHelmBucket(parsedFileData map[string]any) bool {
	charts, _ := factschema.DecodeParsedFileDataHelmCharts(parsedFileData)
	if len(charts) > 0 {
		return true
	}
	values, _ := factschema.DecodeParsedFileDataHelmValues(parsedFileData)
	return len(values) > 0
}

// hasStructuredHelmHomeAndSources reports whether parsed_file_data.helm_charts
// carries Chart.yaml home and sources metadata. eshu-parser v0.4.0 emits only
// name, dependencies, and dependency_repositories, so this returns false for
// v0.4.0 payloads and lets raw Chart.yaml home/sources extraction run while
// still suppressing raw dependency duplication.
func hasStructuredHelmHomeAndSources(parsedFileData map[string]any) bool {
	charts, _ := factschema.DecodeParsedFileDataHelmCharts(parsedFileData)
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

func hasStructuredKustomizeBucket(parsedFileData map[string]any) bool {
	overlays, _ := factschema.DecodeParsedFileDataKustomizeOverlays(parsedFileData)
	return len(overlays) > 0
}

// hasStructuredArgoCDBucket reports whether parsed_file_data carries structured
// Argo CD Application or non-templated ApplicationSet data covering the file.
// An ApplicationSet whose generator_source_repos is non-empty while
// template_source_repos is empty indicates template-only repoURLs
// (e.g. `{{ .git.repoURL }}`) that eshu-parser omits and that still require
// content-index template rendering on the raw path.
func hasStructuredArgoCDBucket(parsedFileData map[string]any) bool {
	apps, _ := factschema.DecodeParsedFileDataArgoCDApplications(parsedFileData)
	appSets, _ := factschema.DecodeParsedFileDataArgoCDApplicationSets(parsedFileData)
	if len(apps) == 0 && len(appSets) == 0 {
		return false
	}
	for _, appSet := range appSets {
		if len(csvValues(appSet.GeneratorSourceRepos)) > 0 && len(csvValues(appSet.TemplateSourceRepos)) == 0 {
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
