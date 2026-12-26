// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package packer

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/parser/shared"

	"github.com/eshu-hq/eshu-sdk/parsercontract/lineending"
)

var legacySecretFieldPattern = regexp.MustCompile(`(?i)\{\{\s*(?:vault|env|ssm|(?:aws_)?secretsmanager)\b`)

// ParseJSON extracts legacy Packer JSON metadata, baked runtime declarations,
// dependencies, and metadata-only secret references without emitting literal
// secret variable defaults.
func ParseJSON(path string, document map[string]any, source []byte) Result {
	ev := shared.NewRuntimeEvidence(source)
	if len(document) == 0 {
		return Result{RuntimeEvidence: ev}
	}

	lf := strings.ReplaceAll(string(lineending.NormalizeLineEndings(source)), "\r\n", "\n")
	lines := strings.Split(lf, "\n")
	secEmitter := newSecretRefEmitter(sourceFormatPackerJSON, "json")
	rtEmitter := newRuntimeDepEmitter("json", &ev)
	entityNames := newPerLineNameDisambiguator()
	safeVars := extractJSONVariables(document, lines, secEmitter, rtEmitter)

	var (
		metaRows       []map[string]any
		sourcesMeta    []map[string]any
		playbooksMeta  []map[string]any
		shellScripts   []string
		postProcessors []string
	)

	extractJSONBuilders(document, lines, safeVars, secEmitter, entityNames, &metaRows, &sourcesMeta)
	extractJSONProvisioners(document, lines, safeVars, secEmitter, rtEmitter, entityNames, &metaRows, &playbooksMeta, &shellScripts)

	if rawPPs, ok := document["post-processors"].([]any); ok {
		searchFrom := findJSONKeyLine(lines, "post-processors", 1)
		extractJSONPostProcessors(rawPPs, lines, &searchFrom, secEmitter, entityNames, &metaRows, &postProcessors)
	}

	variables := make([]map[string]any, 0, len(metaRows)+len(rtEmitter.deps)+len(secEmitter.rows))
	variables = append(variables, metaRows...)
	variables = append(variables, rtEmitter.deps...)
	variables = append(variables, secEmitter.rows...)

	return Result{
		Variables:       variables,
		RuntimeEvidence: ev,
		Metadata:        buildPackerSummaryMetadata(sourcesMeta, playbooksMeta, shellScripts, postProcessors),
	}
}

func extractJSONVariables(
	document map[string]any,
	lines []string,
	secEmitter *secretRefEmitter,
	rtEmitter *runtimeDepEmitter,
) map[string]string {
	safeVars := make(map[string]string)
	rawVars, ok := document["variables"].(map[string]any)
	if !ok {
		return safeVars
	}
	for _, k := range sortedMapKeys(rawVars) {
		val, _ := rawVars[k].(string)
		line := findJSONKeyLine(lines, k, 1)
		extractLegacyJSONSecretTemplates(val, "variables."+k, line, secEmitter)
		if !isSecretKeyName(k) && !strings.Contains(val, "{{") {
			if _, allowed := allowedRuntimeVersionVars[strings.ToLower(k)]; allowed {
				safeVars[k] = strings.TrimSpace(val)
				emitAllowlistedRuntimeVar(k, val, line, "packer_vars", rtEmitter)
			}
		}
	}
	return safeVars
}

func extractJSONBuilders(
	document map[string]any,
	lines []string,
	safeVars map[string]string,
	secEmitter *secretRefEmitter,
	entityNames *perLineNameDisambiguator,
	metaRows *[]map[string]any,
	sourcesMeta *[]map[string]any,
) {
	rawBuilders, ok := document["builders"].([]any)
	if !ok {
		return
	}
	searchFrom := findJSONKeyLine(lines, "builders", 1)
	for idx, item := range rawBuilders {
		builder, ok := item.(map[string]any)
		if !ok {
			continue
		}
		builderType := strings.TrimSpace(stringField(builder["type"]))
		builderName := strings.TrimSpace(stringField(builder["name"]))
		if builderName == "" {
			builderName = fmt.Sprintf("builder_%d", idx)
		}
		line := findJSONValueLine(lines, builderType, searchFrom)
		if line < 1 {
			line = searchFrom
		}
		searchFrom = advanceSearchLine(line, len(lines))

		scanJSONMapForSecrets(builder, "builders."+builderName, lines, line, secEmitter)

		sourceAMI := safeJSONStringField(builder, "source_ami", safeVars)
		amiName := safeJSONStringField(builder, "ami_name", safeVars)
		region := safeJSONStringField(builder, "region", safeVars)

		filterName := ""
		var filterOwners []string
		if filter, ok := builder["source_ami_filter"].(map[string]any); ok {
			if filters, ok := filter["filters"].(map[string]any); ok {
				filterName = safeJSONStringField(filters, "name", safeVars)
			}
			filterOwners = stringSliceField(filter["owners"])
		}

		row := map[string]any{
			"name":                  entityNames.next(line, fmt.Sprintf("packer_source:%s.%s", builderType, builderName)),
			"config_kind":           "packer_source",
			"builder_type":          builderType,
			"source_name":           builderName,
			"source_format":         sourceFormatPackerJSON,
			"line_number":           line,
			"source_cache_withheld": true,
			"lang":                  "json",
		}
		meta := map[string]any{
			"builder_type": builderType,
			"name":         builderName,
			"line_number":  line,
		}
		if sourceAMI != "" {
			row["source_ami"] = sourceAMI
			meta["source_ami"] = sourceAMI
		}
		if filterName != "" {
			row["source_ami_filter_name"] = filterName
			meta["source_ami_filter_name"] = filterName
		}
		if len(filterOwners) > 0 {
			row["source_ami_owners"] = strings.Join(filterOwners, ",")
			meta["source_ami_owners"] = filterOwners
		}
		if amiName != "" {
			row["ami_name"] = amiName
			meta["ami_name"] = amiName
		}
		if region != "" {
			row["region"] = region
			meta["region"] = region
		}
		*metaRows = append(*metaRows, row)
		*sourcesMeta = append(*sourcesMeta, meta)
	}
}

func extractJSONProvisioners(
	document map[string]any,
	lines []string,
	safeVars map[string]string,
	secEmitter *secretRefEmitter,
	rtEmitter *runtimeDepEmitter,
	entityNames *perLineNameDisambiguator,
	metaRows *[]map[string]any,
	playbooksMeta *[]map[string]any,
	shellScripts *[]string,
) {
	rawProvs, ok := document["provisioners"].([]any)
	if !ok {
		return
	}
	searchFrom := findJSONKeyLine(lines, "provisioners", 1)
	for _, item := range rawProvs {
		prov, ok := item.(map[string]any)
		if !ok {
			continue
		}
		provType := strings.ToLower(strings.TrimSpace(stringField(prov["type"])))
		line := findJSONValueLine(lines, provType, searchFrom)
		if line < 1 {
			line = searchFrom
		}
		searchFrom = advanceSearchLine(line, len(lines))

		scanJSONMapForSecrets(prov, "provisioners."+provType, lines, line, secEmitter)

		switch provType {
		case "ansible", "ansible-local":
			playbookFile := safeJSONStringField(prov, "playbook_file", safeVars)
			playbookDir := safeJSONStringField(prov, "playbook_dir", safeVars)
			rolePaths := stringSliceField(prov["role_paths"])
			row := map[string]any{
				"name":                  entityNames.next(line, fmt.Sprintf("packer_provisioner:%s:%d", provType, line)),
				"config_kind":           "packer_provisioner",
				"provisioner_type":      provType,
				"source_format":         sourceFormatPackerJSON,
				"line_number":           line,
				"source_cache_withheld": true,
				"lang":                  "json",
			}
			pbMeta := map[string]any{
				"provisioner_type": provType,
				"line_number":      line,
			}
			if playbookFile != "" {
				row["playbook_file"] = playbookFile
				pbMeta["playbook_file"] = playbookFile
			}
			if playbookDir != "" {
				row["playbook_dir"] = playbookDir
				pbMeta["playbook_dir"] = playbookDir
			}
			if len(rolePaths) > 0 {
				row["role_paths"] = strings.Join(rolePaths, ",")
				pbMeta["role_paths"] = rolePaths
			}
			*metaRows = append(*metaRows, row)
			if playbookFile != "" || playbookDir != "" || len(rolePaths) > 0 {
				*playbooksMeta = append(*playbooksMeta, pbMeta)
			}
		case "shell":
			section := "packer_provisioner:shell"
			if inline, ok := prov["inline"].([]any); ok {
				cmdFrom := line
				for _, rawCmd := range inline {
					cmd, ok := rawCmd.(string)
					if !ok || strings.TrimSpace(cmd) == "" {
						continue
					}
					cmdLine := findJSONValueLine(lines, cmd, cmdFrom)
					if cmdLine < 1 {
						cmdLine = line
					} else {
						cmdFrom = advanceSearchLine(cmdLine, len(lines))
					}
					extractShellCommandLine(cmd, cmdLine, section, safeVars, rtEmitter)
				}
			}
			if script := safeJSONStringField(prov, "script", safeVars); script != "" {
				*shellScripts = append(*shellScripts, script)
			}
			*shellScripts = append(*shellScripts, stringSliceField(prov["scripts"])...)
		}
	}
}

func extractJSONPostProcessors(
	items []any,
	lines []string,
	searchFrom *int,
	secEmitter *secretRefEmitter,
	entityNames *perLineNameDisambiguator,
	metaRows *[]map[string]any,
	postProcessors *[]string,
) {
	for _, item := range items {
		switch typed := item.(type) {
		case string:
			ppType := strings.TrimSpace(typed)
			if ppType == "" {
				continue
			}
			line := findJSONValueLine(lines, ppType, *searchFrom)
			if line < 1 {
				line = *searchFrom
			}
			*searchFrom = advanceSearchLine(line, len(lines))
			*postProcessors = append(*postProcessors, ppType)
			*metaRows = append(*metaRows, map[string]any{
				"name":                  entityNames.next(line, "packer_post_processor:"+ppType),
				"config_kind":           "packer_post_processor",
				"post_processor_type":   ppType,
				"source_format":         sourceFormatPackerJSON,
				"line_number":           line,
				"source_cache_withheld": true,
				"lang":                  "json",
			})
		case map[string]any:
			ppType := strings.TrimSpace(stringField(typed["type"]))
			line := findJSONValueLine(lines, ppType, *searchFrom)
			if line < 1 {
				line = *searchFrom
			}
			*searchFrom = advanceSearchLine(line, len(lines))
			scanJSONMapForSecrets(typed, "post-processors."+ppType, lines, line, secEmitter)
			if ppType != "" {
				*postProcessors = append(*postProcessors, ppType)
				*metaRows = append(*metaRows, map[string]any{
					"name":                  entityNames.next(line, "packer_post_processor:"+ppType),
					"config_kind":           "packer_post_processor",
					"post_processor_type":   ppType,
					"source_format":         sourceFormatPackerJSON,
					"line_number":           line,
					"source_cache_withheld": true,
					"lang":                  "json",
				})
			}
		case []any:
			extractJSONPostProcessors(typed, lines, searchFrom, secEmitter, entityNames, metaRows, postProcessors)
		}
	}
}

func advanceSearchLine(line, totalLines int) int {
	if totalLines < 1 {
		return 1
	}
	next := line + 1
	if next > totalLines {
		return totalLines
	}
	if next < 1 {
		return 1
	}
	return next
}

func scanJSONMapForSecrets(obj map[string]any, prefix string, lines []string, startLine int, emitter *secretRefEmitter) {
	for _, k := range sortedMapKeys(obj) {
		nextKey := k
		if prefix != "" {
			nextKey = prefix + "." + k
		}
		line := findJSONKeyLine(lines, k, startLine)
		if line < 1 {
			line = startLine
		}
		scanJSONValueForSecrets(obj[k], nextKey, lines, line, emitter)
	}
}

func scanJSONValueForSecrets(val any, configKey string, lines []string, line int, emitter *secretRefEmitter) {
	switch typed := val.(type) {
	case string:
		extractLegacyJSONSecretTemplates(typed, configKey, line, emitter)
	case []any:
		for _, item := range typed {
			if s, ok := item.(string); ok {
				itemLine := findJSONValueLine(lines, s, line)
				if itemLine < 1 {
					itemLine = line
				}
				extractLegacyJSONSecretTemplates(s, configKey, itemLine, emitter)
			} else {
				scanJSONValueForSecrets(item, configKey, lines, line, emitter)
			}
		}
	case map[string]any:
		scanJSONMapForSecrets(typed, configKey, lines, line, emitter)
	}
}

func safeJSONStringField(obj map[string]any, key string, safeVars map[string]string) string {
	val, _ := obj[key].(string)
	trimmed := strings.TrimSpace(resolveSafePackerVars(val, safeVars))
	if trimmed == "" || legacySecretFieldPattern.MatchString(trimmed) {
		return ""
	}
	return trimmed
}

func stringField(raw any) string {
	s, _ := raw.(string)
	return s
}

func stringSliceField(raw any) []string {
	items, ok := raw.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
			out = append(out, strings.TrimSpace(s))
		}
	}
	return out
}

func sortedMapKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func findJSONKeyLine(lines []string, key string, startLine int) int {
	if key == "" {
		return startLine
	}
	needle := `"` + key + `"`
	if startLine < 1 {
		startLine = 1
	}
	for i := startLine - 1; i < len(lines); i++ {
		if strings.Contains(lines[i], needle) {
			return i + 1
		}
	}
	for i := 0; i < startLine-1 && i < len(lines); i++ {
		if strings.Contains(lines[i], needle) {
			return i + 1
		}
	}
	return startLine
}

func findJSONValueLine(lines []string, value string, startLine int) int {
	if value == "" {
		return startLine
	}
	needle := value
	if len(needle) > 64 {
		needle = needle[:64]
	}
	if startLine < 1 {
		startLine = 1
	}
	for i := startLine - 1; i < len(lines); i++ {
		if strings.Contains(lines[i], needle) {
			return i + 1
		}
	}
	return startLine
}
