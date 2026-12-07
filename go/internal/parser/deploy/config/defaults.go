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
		if name == "" || hasBareOpenBrace(name) {
			return secretRefSpec{}, false
		}
		if !secretKey && !isSecretKeyName(name) {
			return secretRefSpec{}, false
		}
		return secretRefSpec{
			provider: ProviderEnv,
			keyName:  name,
			refPath:  "env:" + name,
		}, true
	}
	if hasPlaceholderProviderPrefix(expr, "ssm:") {
		ref := strings.TrimSpace(stripPlaceholderDefaults(beforeTopLevelDefaultOp(expr[len("ssm:"):])))
		if ref == "" || hasBareOpenBrace(ref) {
			return secretRefSpec{}, false
		}
		return secretRefSpec{
			provider: ProviderSSM,
			keyName:  extractLeafKey(ref, configKey),
			refPath:  sanitizeField(ref),
		}, true
	}
	if hasPlaceholderProviderPrefix(expr, "vault:") {
		ref := strings.TrimSpace(stripPlaceholderDefaults(beforeTopLevelDefaultOp(expr[len("vault:"):])))
		if ref == "" || hasBareOpenBrace(ref) {
			return secretRefSpec{}, false
		}
		return secretRefSpec{
			provider: ProviderVault,
			keyName:  extractLeafKey(ref, configKey),
			refPath:  sanitizeField(ref),
		}, true
	}

	expr = strings.TrimSpace(stripPlaceholderDefaults(beforeDefault(expr)))
	if expr == "" || hasBareOpenBrace(expr) {
		return secretRefSpec{}, false
	}
	if upperEnvVarRE.MatchString(expr) {
		if secretKey || isSecretKeyName(expr) {
			return secretRefSpec{
				provider: ProviderEnv,
				keyName:  expr,
				refPath:  "env:" + expr,
			}, true
		}
		return secretRefSpec{}, false
	}
	if secretKey || isSecretKeyName(expr) {
		return secretRefSpec{
			provider: ProviderPropertiesPlaceholder,
			keyName:  expr,
			refPath:  "${" + expr + "}",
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

func hasBareOpenBrace(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] == '{' && (i == 0 || s[i-1] != '$') {
			return true
		}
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
			depth := 1
			j := i + 2
			for j < len(val) && depth > 0 {
				if j+1 < len(val) && val[j] == '$' && val[j+1] == '{' {
					depth++
					j += 2
					continue
				}
				if val[j] == '}' {
					depth--
					if depth == 0 {
						spans = append(spans, textSpan{start: i, end: j + 1, closed: true})
						i = j + 1
						break
					}
				}
				j++
			}
			if depth > 0 {
				spans = append(spans, textSpan{start: i, end: len(val), closed: false})
				i = len(val)
			}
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
		b.WriteString(val[pos:span.start])
		if !span.closed {
			// Fail closed: drop corrupted/unclosed ${... spans completely.
			pos = span.end
			continue
		}
		inside := val[span.start+2 : span.end-1]
		stripped := stripPlaceholderInside(inside)
		if stripped != "" && !hasBareOpenBrace(stripped) {
			b.WriteString("${")
			b.WriteString(stripped)
			b.WriteByte('}')
		}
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
			spans := findPlaceholderSpans(val[i:])
			if len(spans) > 0 && spans[0].start == 0 {
				i += spans[0].end
				continue
			}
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
