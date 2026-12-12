// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package yaml

import "strings"

// SanitizeTemplating removes or quotes common templating forms that would
// otherwise prevent YAML decoding without evaluating those templates.
func SanitizeTemplating(source string) string {
	sanitized, _ := sanitizeTemplating(source, true)
	return sanitized
}

func sanitizeTemplating(source string, expandTabs bool) (string, bool) {
	lines := strings.Split(source, "\n")
	sanitized := make([]string, 0, len(lines))
	changed := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "{%") || strings.HasPrefix(trimmed, "{#") {
			changed = true
			continue
		}
		replaced := line
		if prefix, expr, suffix, ok := splitTemplatedMapping(line); ok {
			replaced = prefix + `"` + expr + `"` + suffix
			changed = true
		}
		if prefix, expr, suffix, ok := splitTemplatedSequence(replaced); ok {
			replaced = prefix + `"` + expr + `"` + suffix
			changed = true
		}
		if expandTabs && strings.ContainsRune(replaced, '\t') {
			replaced = strings.ReplaceAll(replaced, "\t", "  ")
			changed = true
		}
		sanitized = append(sanitized, replaced)
	}
	if !changed {
		return source, false
	}
	return strings.Join(sanitized, "\n"), true
}

func splitTemplatedMapping(line string) (string, string, string, bool) {
	index := strings.Index(line, ":")
	if index <= 0 {
		return "", "", "", false
	}
	prefix := line[:index+1]
	suffix := strings.TrimSpace(line[index+1:])
	if !strings.HasPrefix(suffix, "{{") || !strings.Contains(suffix, "}}") {
		return "", "", "", false
	}
	return prefix + " ", "__ESHU_JINJA_EXPR__", "", true
}

func splitTemplatedSequence(line string) (string, string, string, bool) {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "- {{") || !strings.Contains(trimmed, "}}") {
		return "", "", "", false
	}
	prefix := line[:strings.Index(line, "-")+1] + " "
	return prefix, "__ESHU_JINJA_EXPR__", "", true
}
