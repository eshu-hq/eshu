// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package json

import (
	"strings"

	"github.com/eshu-hq/eshu-sdk/parsercontract/manifest/composer"
)

func attachPackageManifestMetadata(payload map[string]any, filename string, document map[string]any) {
	raw, ok := document["name"].(string)
	if !ok {
		return
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return
	}
	normalized := strings.ToLower(trimmed)
	switch filename {
	case "package.json":
		payload["package_manifest"] = map[string]any{
			"ecosystem": "npm",
			"name":      normalized,
			"raw_name":  trimmed,
		}
	case "composer.json":
		if !composer.ValidPackageName(normalized) {
			return
		}
		payload["package_manifest"] = map[string]any{
			"ecosystem": "composer",
			"name":      normalized,
			"raw_name":  trimmed,
		}
	}
}

func packageJSONDependencyVariables(
	document map[string]any,
	lang string,
	topLevelEntries []orderedJSONEntry,
	idx *newlineIndex,
) []map[string]any {
	sections := []struct {
		name  string
		scope string
		dev   bool
	}{
		{name: "dependencies", scope: "runtime"},
		{name: "devDependencies", scope: "dev", dev: true},
		{name: "optionalDependencies", scope: "optional"},
		{name: "peerDependencies", scope: "peer"},
	}
	rows := make([]map[string]any, 0)
	for _, section := range sections {
		sectionRows := dependencyVariablesWithScope(
			document,
			lang,
			section.name,
			"npm",
			topLevelEntries,
			idx,
			section.scope,
			section.dev,
		)
		rows = append(rows, sectionRows...)
	}
	return rows
}

func composerManifestDependencyVariables(
	document map[string]any,
	lang string,
	topLevelEntries []orderedJSONEntry,
	idx *newlineIndex,
	evidence ComposerRuntimeEvidence,
) []map[string]any {
	rows := dependencyVariablesWithScope(document, lang, "require", "composer", topLevelEntries, idx, "runtime", false)
	// The PHP row shares the typed interpretation with runtime emission.
	// A rejected or unpositioned value must not enter parsed_file_data.
	var php *ComposerRuntimeValue
	for i := range evidence.Values {
		if evidence.Values[i].SourceKind == "composer_json_require_php" {
			php = &evidence.Values[i]
			break
		}
	}
	kept := rows[:0]
	for _, row := range rows {
		if row["name"] != "php" {
			kept = append(kept, row)
			continue
		}
		if php == nil {
			continue
		}
		row["value"] = php.Value
		row["line_number"] = php.Line
		kept = append(kept, row)
	}
	rows = kept
	devRows := dependencyVariablesWithScope(document, lang, "require-dev", "composer", topLevelEntries, idx, "dev", true)
	return append(rows, devRows...)
}
