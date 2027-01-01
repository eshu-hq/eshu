// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"fmt"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/security/cipher/detect"
)

func tfvarsScalarsFromRow(row map[string]any) map[string]string {
	out := map[string]string{}
	add := func(raw any) {
		switch typed := raw.(type) {
		case map[string]string:
			for k, v := range typed {
				if val, ok := sanitizeExactVarScalar(v); ok {
					out[strings.TrimSpace(k)] = val
				}
			}
		case map[string]any:
			for k, rawVal := range typed {
				if val, ok := anyScalarToExactString(rawVal); ok {
					out[strings.TrimSpace(k)] = val
				}
			}
		}
	}
	add(row["tfvars_scalar_values"])
	if parsed, ok := row["parsed_file_data"].(map[string]any); ok {
		add(parsed["tfvars_scalar_values"])
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func isRedactedVarScalar(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	lower := strings.ToLower(trimmed)
	return strings.HasPrefix(lower, "redacted:") ||
		strings.HasPrefix(lower, strings.ToLower(detect.MarkerPrefix)) ||
		strings.Contains(trimmed, detect.MarkerPrefix)
}

func sanitizeExactVarScalar(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) >= 2 && trimmed[0] == '"' && trimmed[len(trimmed)-1] == '"' {
		trimmed = strings.TrimSpace(trimmed[1 : len(trimmed)-1])
	}
	if trimmed == "" || isRedactedVarScalar(trimmed) {
		return "", false
	}
	if !isExactBackendConfigValue(trimmed) {
		return "", false
	}
	return trimmed, true
}

func anyScalarToExactString(raw any) (string, bool) {
	switch v := raw.(type) {
	case string:
		return sanitizeExactVarScalar(v)
	case int:
		return fmt.Sprintf("%d", v), true
	case int64:
		return fmt.Sprintf("%d", v), true
	case float64:
		if v == float64(int64(v)) {
			return fmt.Sprintf("%d", int64(v)), true
		}
		return fmt.Sprintf("%g", v), true
	case bool:
		if v {
			return "true", true
		}
		return "false", true
	default:
		return "", false
	}
}

type backendVarOverlay struct {
	sourcePath string
	values     map[string]string
}

func normalizeBackendConfigPath(repoLocalPath, rawPath string) string {
	if rel := backendSourceRelativePath(repoLocalPath, rawPath); rel != "" {
		return rel
	}
	return cleanBackendConfigRelativePath(rawPath)
}

func collectBackendVarOverlays(contextValue BackendConfigContext, backendPath string) []backendVarOverlay {
	if len(contextValue.Tfvars) == 0 && len(contextValue.TerragruntInputs) == 0 {
		return nil
	}
	moduleDir := backendModuleDir(normalizeBackendConfigPath(contextValue.RepoLocalPath, backendPath))

	tfvarsByPath := make(map[string]map[string]string)
	for _, row := range contextValue.Tfvars {
		varPath := normalizeBackendConfigPath(contextValue.RepoLocalPath, backendStringValue(row, "path", "relative_path", "content_path"))
		varDir := backendModuleDir(varPath)
		if varDir != moduleDir && !isScopedEnvVarSubdir(moduleDir, varDir) {
			continue
		}
		dst := tfvarsByPath[varPath]
		if dst == nil {
			dst = make(map[string]string)
			tfvarsByPath[varPath] = dst
		}
		for k, v := range tfvarsScalarsFromRow(row) {
			dst[k] = v
		}
		if valuesMap, ok := row["values"].(map[string]any); ok {
			for k, rawVal := range valuesMap {
				if val, ok := anyScalarToExactString(rawVal); ok {
					dst[strings.TrimSpace(k)] = val
				}
			}
		}
		if name := strings.TrimSpace(backendStringValue(row, "name")); name != "" {
			if rawVal, exists := row["value"]; exists {
				if val, ok := anyScalarToExactString(rawVal); ok {
					dst[name] = val
				}
			}
		}
	}

	tgByPath := make(map[string]map[string]string)
	for _, row := range contextValue.TerragruntInputs {
		inputPath := normalizeBackendConfigPath(contextValue.RepoLocalPath, backendStringValue(row, "path", "relative_path"))
		inputDir := backendModuleDir(inputPath)
		if !isTerragruntInputInScope(moduleDir, inputDir) {
			continue
		}
		dst := tgByPath[inputPath]
		if dst == nil {
			dst = make(map[string]string)
			tgByPath[inputPath] = dst
		}
		if inputsMap, ok := row["inputs"].(map[string]any); ok {
			for k, rawVal := range inputsMap {
				if val, ok := anyScalarToExactString(rawVal); ok {
					dst[strings.TrimSpace(k)] = val
				}
			}
		}
		if name := strings.TrimSpace(backendStringValue(row, "name")); name != "" {
			for _, valueKey := range []string{"value", "raw_value", "default"} {
				if rawVal, exists := row[valueKey]; exists {
					if val, ok := anyScalarToExactString(rawVal); ok {
						dst[name] = val
						break
					}
				}
			}
		}
	}

	overlays := make([]backendVarOverlay, 0, len(tfvarsByPath)+len(tgByPath))

	tfvarsPaths := make([]string, 0, len(tfvarsByPath))
	for p, vals := range tfvarsByPath {
		if len(vals) > 0 {
			tfvarsPaths = append(tfvarsPaths, p)
		}
	}
	sort.Strings(tfvarsPaths)
	for _, p := range tfvarsPaths {
		overlays = append(overlays, backendVarOverlay{sourcePath: p, values: tfvarsByPath[p]})
	}

	if len(tgByPath) > 0 {
		var ancestorPaths, leafPaths []string
		for p, vals := range tgByPath {
			if len(vals) == 0 {
				continue
			}
			dir := backendModuleDir(p)
			if dir != moduleDir && isAncestorDir(dir, moduleDir) {
				ancestorPaths = append(ancestorPaths, p)
			} else {
				leafPaths = append(leafPaths, p)
			}
		}
		sort.Slice(ancestorPaths, func(i, j int) bool {
			di := dirDepth(backendModuleDir(ancestorPaths[i]))
			dj := dirDepth(backendModuleDir(ancestorPaths[j]))
			if di != dj {
				return di < dj
			}
			return ancestorPaths[i] < ancestorPaths[j]
		})
		sort.Strings(leafPaths)

		if len(leafPaths) == 0 && len(ancestorPaths) > 0 {
			merged := make(map[string]string)
			for _, ap := range ancestorPaths {
				for k, v := range tgByPath[ap] {
					merged[k] = v
				}
			}
			overlays = append(overlays, backendVarOverlay{
				sourcePath: ancestorPaths[len(ancestorPaths)-1],
				values:     merged,
			})
		} else {
			for _, lp := range leafPaths {
				leafDir := backendModuleDir(lp)
				merged := make(map[string]string)
				for _, ap := range ancestorPaths {
					ancDir := backendModuleDir(ap)
					if isAncestorDir(ancDir, leafDir) || isAncestorDir(ancDir, moduleDir) {
						for k, v := range tgByPath[ap] {
							merged[k] = v
						}
					}
				}
				for k, v := range tgByPath[lp] {
					merged[k] = v
				}
				overlays = append(overlays, backendVarOverlay{sourcePath: lp, values: merged})
			}
		}
	}

	return overlays
}

var scopedEnvVarDirNames = map[string]struct{}{
	"env":          {},
	"envs":         {},
	"environment":  {},
	"environments": {},
	"tfvars":       {},
	"vars":         {},
	"varfiles":     {},
	"config":       {},
	"configs":      {},
}

func isScopedEnvVarSubdir(moduleDir, varDir string) bool {
	if varDir == "" {
		return false
	}
	var rel string
	if moduleDir == "" {
		rel = varDir
	} else {
		prefix := moduleDir + "/"
		if !strings.HasPrefix(varDir, prefix) {
			return false
		}
		rel = strings.TrimPrefix(varDir, prefix)
	}
	firstSeg, _, _ := strings.Cut(rel, "/")
	_, ok := scopedEnvVarDirNames[strings.ToLower(firstSeg)]
	return ok
}

func isTerragruntInputInScope(moduleDir, inputDir string) bool {
	if inputDir == moduleDir {
		return true
	}
	if isAncestorDir(inputDir, moduleDir) {
		return true
	}
	return isScopedEnvVarSubdir(moduleDir, inputDir)
}

func isAncestorDir(ancestor, child string) bool {
	if ancestor == "" {
		return child != ""
	}
	return strings.HasPrefix(child, ancestor+"/")
}

func dirDepth(dir string) int {
	if dir == "" {
		return 0
	}
	return strings.Count(dir, "/") + 1
}
