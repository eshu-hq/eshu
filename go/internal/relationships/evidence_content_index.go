// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"log/slog"
	"strings"

	"github.com/eshu-hq/eshu-sdk/factschema"
	codegraphv1 "github.com/eshu-hq/eshu-sdk/factschema/codegraph/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
)

type evidenceContentIndex map[string][]indexedEvidenceFile

type indexedEvidenceFile struct {
	path         string
	content      string
	configParams map[string]string
}

// cloudFormationExportIndex maps a literal CloudFormation cross-stack Export
// Name to the set of repository IDs exporting it in the current batch.
type cloudFormationExportIndex map[string]map[string]struct{}

// decodedStructuredBuckets caches typed factschema decodes performed once
// during buildEvidenceIndexes so per-envelope extractors share the exact
// same decoded slices without decoding any bucket twice.
type decodedStructuredBuckets struct {
	helmCharts        []codegraphv1.HelmChart
	helmValues        []codegraphv1.HelmValues
	kustomizeOverlays []codegraphv1.KustomizeOverlay
	argoApplications  []codegraphv1.ArgoCDApplication
	argoAppSets       []codegraphv1.ArgoCDApplicationSet
}

func buildEvidenceIndexes(envelopes []facts.Envelope) (
	evidenceContentIndex,
	cloudFormationExportIndex,
	map[int]decodedStructuredBuckets,
) {
	contentIndex := make(evidenceContentIndex)
	var cfnExports cloudFormationExportIndex
	var decodedByIndex map[int]decodedStructuredBuckets

	for i, envelope := range envelopes {
		if envelope.IsTombstone {
			continue
		}
		repoID, filePath, content := envelopeContentIdentity(envelope)
		parsedFileData := envelopeParsedFileData(envelope)
		if parsedFileDataConfigParamsTruncated(parsedFileData) {
			slog.Warn("argocd template parameter map truncated; substitution may be partial",
				"path", filePath,
				"repo_id", repoID,
				"config_params_truncated", true,
			)
		}
		configParams := configParamsFromParsedFileData(parsedFileData)
		if repoID != "" && filePath != "" && (strings.TrimSpace(content) != "" || len(configParams) > 0) {
			contentIndex[repoID] = append(contentIndex[repoID], indexedEvidenceFile{
				path:         filePath,
				content:      content,
				configParams: configParams,
			})
		}

		if len(parsedFileData) == 0 {
			continue
		}

		if filePath != "" {
			var decoded decodedStructuredBuckets
			var hasDecoded bool

			if hasDecodableRawBucketRows(parsedFileData, "helm_charts") {
				charts, _ := factschema.DecodeParsedFileDataHelmCharts(parsedFileData)
				if len(charts) > 0 {
					decoded.helmCharts = charts
					hasDecoded = true
				}
			}
			if hasDecodableRawBucketRows(parsedFileData, "helm_values") {
				values, _ := factschema.DecodeParsedFileDataHelmValues(parsedFileData)
				if len(values) > 0 {
					decoded.helmValues = values
					hasDecoded = true
				}
			}
			if hasDecodableRawBucketRows(parsedFileData, "kustomize_overlays") {
				overlays, _ := factschema.DecodeParsedFileDataKustomizeOverlays(parsedFileData)
				if len(overlays) > 0 {
					decoded.kustomizeOverlays = overlays
					hasDecoded = true
				}
			}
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
			if hasDecoded {
				if decodedByIndex == nil {
					decodedByIndex = make(map[int]decodedStructuredBuckets)
				}
				decodedByIndex[i] = decoded
			}
		}

		if repoID != "" && (hasDecodableRawBucketRows(parsedFileData, "cloudformation_cross_stack_exports") || hasDecodableRawBucketRows(parsedFileData, "cloudformation_outputs")) {
			if cfnExports == nil {
				cfnExports = make(cloudFormationExportIndex)
			}
			indexCloudFormationExports(cfnExports, repoID, parsedFileData)
		}
	}
	return contentIndex, cfnExports, decodedByIndex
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

func parsedFileDataConfigParamsTruncated(parsedFileData map[string]any) bool {
	if len(parsedFileData) == 0 {
		return false
	}
	switch typed := parsedFileData["config_params_truncated"].(type) {
	case bool:
		return typed
	case string:
		return strings.EqualFold(strings.TrimSpace(typed), "true")
	default:
		return false
	}
}

func configParamsFromParsedFileData(parsedFileData map[string]any) map[string]string {
	raw, ok := parsedFileData["config_params"]
	if !ok || raw == nil {
		return nil
	}
	switch typed := raw.(type) {
	case map[string]string:
		if len(typed) == 0 {
			return nil
		}
		out := make(map[string]string, len(typed))
		for key, value := range typed {
			if strings.TrimSpace(key) == "" || strings.TrimSpace(value) == "" {
				continue
			}
			out[key] = value
		}
		return out
	case map[string]any:
		out := make(map[string]string, len(typed))
		for key, value := range typed {
			text := strings.TrimSpace(stringValue(value))
			if strings.TrimSpace(key) == "" || text == "" {
				continue
			}
			out[key] = text
		}
		if len(out) == 0 {
			return nil
		}
		return out
	default:
		return nil
	}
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
