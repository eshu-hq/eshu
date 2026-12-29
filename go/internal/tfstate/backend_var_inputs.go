// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"fmt"
	"sort"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	hcljson "github.com/hashicorp/hcl/v2/json"
	"github.com/zclconf/go-cty/cty"

	"github.com/eshu-hq/eshu/go/internal/security/cipher/detect"
)

// parseTfvarsContent parses a .tfvars or .tfvars.json file body and returns
// only exact, non-redacted scalar variable assignments. Dynamic expressions,
// redacted markers, and malformed files fail closed without error. Bare
// REDACTED_<kind> skeleton lines in HCL .tfvars files are stripped so clean
// sibling assignments in the same file still parse.
func parseTfvarsContent(filePath, content string) map[string]string {
	content = strings.TrimSpace(content)
	if content == "" {
		return nil
	}
	var (
		parsed *hcl.File
		diags  hcl.Diagnostics
	)
	if strings.HasSuffix(strings.ToLower(strings.TrimSpace(filePath)), ".json") {
		parsed, diags = hcljson.Parse([]byte(content), filePath)
	} else {
		cleaned := stripSkeletonRedactedLines(content)
		parsed, diags = hclsyntax.ParseConfig([]byte(cleaned), filePath, hcl.InitialPos)
	}
	if diags.HasErrors() || parsed == nil || parsed.Body == nil {
		return nil
	}
	attrs, _ := parsed.Body.JustAttributes()
	if len(attrs) == 0 {
		return nil
	}
	out := make(map[string]string, len(attrs))
	for name, attr := range attrs {
		val, valDiags := attr.Expr.Value(nil)
		if valDiags.HasErrors() || !val.IsKnown() || val.IsNull() {
			continue
		}
		strVal, ok := ctyScalarToExactString(val)
		if !ok {
			continue
		}
		out[strings.TrimSpace(name)] = strVal
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func ctyScalarToExactString(val cty.Value) (string, bool) {
	switch val.Type() {
	case cty.String:
		return sanitizeExactVarScalar(val.AsString())
	case cty.Number:
		bf := val.AsBigFloat()
		if bf == nil {
			return "", false
		}
		return sanitizeExactVarScalar(bf.Text('f', -1))
	case cty.Bool:
		if val.True() {
			return "true", true
		}
		return "false", true
	default:
		return "", false
	}
}

func stripSkeletonRedactedLines(content string) string {
	if !strings.Contains(content, detect.MarkerPrefix) {
		return content
	}
	lines := strings.Split(content, "\n")
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		if isBareRedactedMarkerLine(line) {
			continue
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n")
}

func isBareRedactedMarkerLine(line string) bool {
	trimmed := strings.TrimSpace(line)
	trimmed = strings.TrimSuffix(trimmed, ",")
	trimmed = strings.TrimSpace(trimmed)
	rest, ok := strings.CutPrefix(trimmed, detect.MarkerPrefix)
	if !ok || rest == "" {
		return false
	}
	for i := 0; i < len(rest); i++ {
		c := rest[i]
		isIdent := c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if !isIdent {
			return false
		}
	}
	return true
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
		if content := backendStringValue(row, "content", "content_body"); content != "" {
			for k, v := range parseTfvarsContent(varPath, content) {
				dst[k] = v
			}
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
