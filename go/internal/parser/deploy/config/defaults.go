// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package config

import "strings"

func sanitizeStructuralField(val string) string {
	clean := sanitizeField(val)
	if clean == "" || containsSecretPlaceholder(clean) {
		return ""
	}
	return clean
}

func containsSecretPlaceholder(val string) bool {
	if hasResidualTemplateSyntax(val) {
		return true
	}
	for _, span := range findPlaceholderSpans(val) {
		if !span.closed {
			return true
		}
		inside := strings.TrimSpace(val[span.start+2 : span.end-1])
		switch {
		case hasPlaceholderProviderPrefix(inside, "env:"):
			name := strings.TrimSpace(stripPlaceholderDefaults(beforeDefault(inside[len("env:"):])))
			if isSecretKeyName(name) {
				return true
			}
		case hasPlaceholderProviderPrefix(inside, "ssm:") || hasPlaceholderProviderPrefix(inside, "vault:"):
			return true
		default:
			name := strings.TrimSpace(stripPlaceholderDefaults(beforeDefault(inside)))
			if isSecretKeyName(name) {
				return true
			}
		}
	}
	for _, m := range jinjaTokenRE.FindAllStringSubmatch(val, -1) {
		if isSecretKeyName(m[1]) {
			return true
		}
	}
	return false
}

func hasPlaceholderProviderPrefix(inside, prefix string) bool {
	if strings.HasPrefix(inside, prefix) {
		return true
	}
	if len(inside) < len(prefix) || !strings.EqualFold(inside[:len(prefix)], prefix) {
		return false
	}
	rest := inside[len(prefix):]
	switch prefix {
	case "ssm:":
		return strings.HasPrefix(rest, "/")
	case "vault:":
		return strings.Contains(rest, "/")
	default:
		return false
	}
}

func classifyPlaceholder(inside, configKey string, secretKey bool) (secretRefSpec, bool) {
	expr := inside
	if hasPlaceholderProviderPrefix(expr, "env:") {
		name := strings.TrimSpace(stripPlaceholderDefaults(beforeDefault(expr[len("env:"):])))
		if name == "" || hasBareBrace(name) || strings.Contains(name, "@") {
			return secretRefSpec{}, false
		}
		cleanName := sanitizeField(name)
		if cleanName == "" {
			return secretRefSpec{}, false
		}
		if !secretKey && !isSecretKeyName(cleanName) {
			return secretRefSpec{}, false
		}
		return secretRefSpec{
			provider: ProviderEnv,
			keyName:  cleanName,
			refPath:  "env:" + cleanName,
		}, true
	}
	if hasPlaceholderProviderPrefix(expr, "ssm:") {
		rawAfter := expr[len("ssm:"):]
		ref := strings.TrimSpace(stripPlaceholderDefaults(beforeTopLevelDefaultOp(rawAfter)))
		if ref == "" || hasBareBrace(ref) || strings.Contains(ref, "@") || strings.Contains(rawAfter, "@") || strings.HasPrefix(ref, "//") {
			return secretRefSpec{}, false
		}
		cleanRef := sanitizeField(ref)
		if cleanRef == "" {
			return secretRefSpec{}, false
		}
		return secretRefSpec{
			provider: ProviderSSM,
			keyName:  extractLeafKey(cleanRef, configKey),
			refPath:  cleanRef,
		}, true
	}
	if hasPlaceholderProviderPrefix(expr, "vault:") {
		rawAfter := expr[len("vault:"):]
		ref := strings.TrimSpace(stripPlaceholderDefaults(beforeTopLevelDefaultOp(rawAfter)))
		if ref == "" || hasBareBrace(ref) || strings.Contains(ref, "@") || strings.Contains(rawAfter, "@") || strings.HasPrefix(ref, "//") {
			return secretRefSpec{}, false
		}
		cleanRef := sanitizeField(ref)
		if cleanRef == "" {
			return secretRefSpec{}, false
		}
		return secretRefSpec{
			provider: ProviderVault,
			keyName:  extractLeafKey(cleanRef, configKey),
			refPath:  cleanRef,
		}, true
	}

	expr = strings.TrimSpace(stripPlaceholderDefaults(beforeDefault(expr)))
	if expr == "" || hasBareBrace(expr) {
		return secretRefSpec{}, false
	}
	cleanExpr := sanitizeField(expr)
	if cleanExpr == "" {
		return secretRefSpec{}, false
	}
	if upperEnvVarRE.MatchString(cleanExpr) {
		if secretKey || isSecretKeyName(cleanExpr) {
			return secretRefSpec{
				provider: ProviderEnv,
				keyName:  cleanExpr,
				refPath:  "env:" + cleanExpr,
			}, true
		}
		return secretRefSpec{}, false
	}
	if secretKey || isSecretKeyName(cleanExpr) {
		return secretRefSpec{
			provider: ProviderPropertiesPlaceholder,
			keyName:  cleanExpr,
			refPath:  "${" + cleanExpr + "}",
		}, true
	}
	return secretRefSpec{}, false
}

func beforeTopLevelDefaultOp(expr string) string {
	if opIdx := findTopLevelDefaultOp(expr); opIdx >= 0 {
		return expr[:opIdx]
	}
	return expr
}

func beforeDefault(expr string) string {
	opIdx := findTopLevelDefaultOp(expr)
	prefix := expr
	if opIdx >= 0 {
		prefix = expr[:opIdx]
	}
	if dashIdx := strings.IndexByte(prefix, '-'); dashIdx > 0 {
		varPart := prefix[:dashIdx]
		if isPOSIXIdentifier(varPart) {
			return varPart
		}
	}
	if opIdx >= 0 {
		return expr[:opIdx]
	}
	return expr
}

func findTopLevelDefaultOp(expr string) int {
	depth := 0
	for i := 0; i < len(expr); i++ {
		if i+1 < len(expr) && expr[i] == '$' && expr[i+1] == '{' {
			depth++
			i++
			continue
		}
		if expr[i] == '{' {
			depth++
			continue
		}
		if expr[i] == '}' && depth > 0 {
			depth--
			continue
		}
		if depth == 0 && (expr[i] == ':' || expr[i] == '=') {
			return i
		}
	}
	return -1
}

func isPOSIXIdentifier(name string) bool {
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		isAlpha := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || c == '_'
		isDigit := c >= '0' && c <= '9'
		if !isAlpha && (i == 0 || !isDigit) {
			return false
		}
	}
	return true
}

func hasBareBrace(s string) bool {
	depth := 0
	for i := 0; i < len(s); i++ {
		if i+1 < len(s) && s[i] == '$' && s[i+1] == '{' {
			depth++
			i++
			continue
		}
		switch s[i] {
		case '{':
			return true
		case '}':
			if depth == 0 {
				return true
			}
			depth--
		}
	}
	return depth != 0
}

// scanPlaceholderSpanEnd scans a `${...}` span starting at start, tracking both
// `${` and bare `{` against `}` so nested braces inside defaults stay balanced.
func scanPlaceholderSpanEnd(s string, start int) (int, bool) {
	depth := 1
	for i := start + 2; i < len(s); i++ {
		if i+1 < len(s) && s[i] == '$' && s[i+1] == '{' {
			depth++
			i++
			continue
		}
		switch s[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i + 1, true
			}
		}
	}
	return len(s), false
}

// hasResidualTemplateSyntax validates O(N) that outside balanced `${...}` spans,
// only bare `{{ <cleanIdentRE> }}` and `#{ <cleanIdentRE> }` remain.
func hasResidualTemplateSyntax(val string) bool {
	for i := 0; i < len(val); {
		if i+1 < len(val) && val[i] == '$' && val[i+1] == '{' {
			end, closed := scanPlaceholderSpanEnd(val, i)
			if !closed {
				return true
			}
			i = end
			continue
		}
		if i+1 < len(val) && val[i] == '{' && val[i+1] == '{' {
			rel := strings.Index(val[i+2:], "}}")
			if rel < 0 {
				return true
			}
			inner := strings.TrimSpace(val[i+2 : i+2+rel])
			if !cleanIdentRE.MatchString(inner) {
				return true
			}
			i = i + 2 + rel + 2
			continue
		}
		if i+1 < len(val) && val[i] == '#' && val[i+1] == '{' {
			rel := strings.IndexByte(val[i+2:], '}')
			if rel < 0 {
				return true
			}
			inner := strings.TrimSpace(val[i+2 : i+2+rel])
			if !cleanIdentRE.MatchString(inner) {
				return true
			}
			i = i + 2 + rel + 1
			continue
		}
		if val[i] == '{' || val[i] == '}' {
			return true
		}
		i++
	}
	return false
}

type textSpan struct {
	start  int
	end    int
	closed bool
}

func findPlaceholderSpans(val string) []textSpan {
	var spans []textSpan
	for i := 0; i+1 < len(val); {
		if val[i] == '$' && val[i+1] == '{' {
			end, closed := scanPlaceholderSpanEnd(val, i)
			spans = append(spans, textSpan{start: i, end: end, closed: closed})
			i = end
			continue
		}
		i++
	}
	return spans
}

func stripPlaceholderDefaults(val string) string {
	spans := findPlaceholderSpans(val)
	if len(spans) == 0 {
		return val
	}
	var b strings.Builder
	b.Grow(len(val))
	pos := 0
	for _, span := range spans {
		if !span.closed {
			return ""
		}
		b.WriteString(val[pos:span.start])
		inside := val[span.start+2 : span.end-1]
		stripped := stripPlaceholderInside(inside)
		if stripped == "" || hasBareBrace(stripped) {
			return ""
		}
		b.WriteString("${")
		b.WriteString(stripped)
		b.WriteByte('}')
		pos = span.end
	}
	b.WriteString(val[pos:])
	return b.String()
}

func stripPlaceholderInside(inside string) string {
	switch {
	case hasPlaceholderProviderPrefix(inside, "env:"):
		prefix := inside[:len("env:")]
		rest := stripPlaceholderDefaults(beforeDefault(inside[len("env:"):]))
		if rest == "" {
			return ""
		}
		return prefix + rest
	case hasPlaceholderProviderPrefix(inside, "ssm:"):
		prefix := inside[:len("ssm:")]
		rest := stripPlaceholderDefaults(beforeTopLevelDefaultOp(inside[len("ssm:"):]))
		if rest == "" {
			return ""
		}
		return prefix + rest
	case hasPlaceholderProviderPrefix(inside, "vault:"):
		prefix := inside[:len("vault:")]
		rest := stripPlaceholderDefaults(beforeTopLevelDefaultOp(inside[len("vault:"):]))
		if rest == "" {
			return ""
		}
		return prefix + rest
	default:
		return stripPlaceholderDefaults(beforeDefault(inside))
	}
}

func stripTemplateBlocks(val string) string {
	var b strings.Builder
	b.Grow(len(val))
	for i := 0; i < len(val); {
		if i+1 < len(val) && val[i] == '$' && val[i+1] == '{' {
			end, _ := scanPlaceholderSpanEnd(val, i)
			i = end
			continue
		}
		if i+1 < len(val) && val[i] == '{' && val[i+1] == '{' {
			if end := strings.Index(val[i+2:], "}}"); end >= 0 {
				i = i + 2 + end + 2
				continue
			}
		}
		b.WriteByte(val[i])
		i++
	}
	return b.String()
}
