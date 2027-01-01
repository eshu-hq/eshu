// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import "strings"

func discoverTerraformRuntimeServiceModuleEvidence(
	sourceRepoID, filePath string,
	parsedFileData map[string]any,
	matcher *catalogMatcher,
	seen map[evidenceKey]struct{},
) []EvidenceFact {
	var evidence []EvidenceFact
	for _, row := range payloadAnyMapSlice(parsedFileData["terraform_runtime_service_modules"]) {
		platformKind := strings.TrimSpace(stringValue(row["runtime_platform_kind"]))
		if platformKind == "" {
			continue
		}
		moduleName := strings.TrimSpace(stringValue(row["name"]))
		sourceRef := strings.TrimSpace(stringValue(row["source"]))
		evidenceKind := EvidenceKind(terraformRuntimeServiceEvidenceKind(platformKind))
		for _, attribute := range []string{"name", "app_name", "app_repo"} {
			candidate := strings.TrimSpace(stringValue(row[attribute]))
			if attribute == "name" {
				candidate = strings.TrimSpace(firstNonEmptyString(stringValue(row["deployment_name"]), candidate))
			}
			if candidate == "" {
				continue
			}
			evidence = append(evidence, matchCatalog(
				sourceRepoID,
				candidate,
				filePath,
				evidenceKind,
				RelProvisionsDependencyFor,
				DefaultConfidenceRegistry.TerraformRuntimeServiceConfidence(),
				"Terraform runtime service module references the target repository",
				"terraform-runtime-service-module",
				matcher,
				seen,
				map[string]any{
					"module_name":           moduleName,
					"source_ref":            sourceRef,
					"terraform_attribute":   attribute,
					"runtime_platform_kind": platformKind,
				},
			)...)
		}
	}
	return evidence
}

func terraformRuntimeServiceEvidenceKind(kind string) string {
	normalized := strings.TrimSpace(strings.ToUpper(kind))
	if normalized == "" {
		normalized = "UNKNOWN"
	}
	return "TERRAFORM_" + normalized + "_SERVICE"
}
