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
		inside := strings.TrimSpace(val[span.start+2 : span.end-1])
		lower := strings.ToLower(inside)
		switch {
		case strings.HasPrefix(lower, "env:"):
			if isSecretKeyName(strings.TrimSpace(beforeDefault(inside[len("env:"):]))) {
				return true
			}
		case strings.HasPrefix(lower, "ssm:") || strings.HasPrefix(lower, "vault:"):
			return true
		default:
			if isSecretKeyName(strings.TrimSpace(beforeDefault(inside))) {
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

func classifyPlaceholder(inside, configKey string, secretKey bool) (secretRefSpec, bool) {
	expr := inside
	if strings.HasPrefix(strings.ToLower(expr), "env:") {
		name := beforeDefault(expr[len("env:"):])
		name = strings.TrimSpace(name)
		if name == "" {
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
	if strings.HasPrefix(strings.ToLower(expr), "ssm:") {
		ref := strings.TrimSpace(beforeDefault(expr[len("ssm:"):]))
		return secretRefSpec{
			provider: ProviderSSM,
			keyName:  extractLeafKey(ref, configKey),
			refPath:  sanitizeField(ref),
		}, true
	}
	if strings.HasPrefix(strings.ToLower(expr), "vault:") {
		ref := strings.TrimSpace(beforeDefault(expr[len("vault:"):]))
		return secretRefSpec{
			provider: ProviderVault,
			keyName:  extractLeafKey(ref, configKey),
			refPath:  sanitizeField(ref),
		}, true
	}

	expr = strings.TrimSpace(beforeDefault(expr))
	if expr == "" {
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

func beforeDefault(expr string) string {
	opIdx := findTopLevelDefaultOp(expr)
	prefix := expr
	if opIdx >= 0 {
		prefix = expr[:opIdx]
	}
	if dashIdx := strings.IndexByte(prefix, '-'); dashIdx > 0 {
		varPart := prefix[:dashIdx]
		restPart := expr[dashIdx+1:]
		if isPOSIXVarBeforeDash(varPart, restPart) {
			return varPart
		}
	}
	if opIdx > 0 {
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

func isPOSIXVarBeforeDash(varPart, restPart string) bool {
	if varPart == "" {
		return false
	}
	for i := 0; i < len(varPart); i++ {
		c := varPart[i]
		isAlphaNum := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_'
		if !isAlphaNum || (i == 0 && c >= '0' && c <= '9') {
			return false
		}
	}
	for i := 0; i < len(varPart); i++ {
		if (varPart[i] >= 'A' && varPart[i] <= 'Z') || varPart[i] == '_' {
			return true
		}
	}
	for i := 0; i < len(restPart); i++ {
		c := restPart[i]
		if (c >= 'A' && c <= 'Z') || strings.ContainsRune("./:\\@ ?&;=${}", rune(c)) {
			return true
		}
	}
	if isSecretKeyName(varPart) {
		switch strings.ToLower(restPart) {
		case "key", "keys", "id", "ids", "name", "names", "path", "file", "url", "uri", "header", "prefix":
			return false
		}
		return true
	}
	return false
}

type textSpan struct {
	start int
	end   int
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
				if val[j] == '{' {
					depth++
				} else if val[j] == '}' {
					depth--
					if depth == 0 {
						spans = append(spans, textSpan{start: i, end: j + 1})
						i = j + 1
						break
					}
				}
				j++
			}
			if depth > 0 {
				i += 2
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
		inside := val[span.start+2 : span.end-1]
		lower := strings.ToLower(inside)
		switch {
		case strings.HasPrefix(lower, "env:"):
			b.WriteString("${")
			b.WriteString(inside[:len("env:")])
			b.WriteString(beforeDefault(inside[len("env:"):]))
			b.WriteByte('}')
		case strings.HasPrefix(lower, "ssm:"):
			b.WriteString("${")
			b.WriteString(inside[:len("ssm:")])
			b.WriteString(beforeDefault(inside[len("ssm:"):]))
			b.WriteByte('}')
		case strings.HasPrefix(lower, "vault:"):
			b.WriteString("${")
			b.WriteString(inside[:len("vault:")])
			b.WriteString(beforeDefault(inside[len("vault:"):]))
			b.WriteByte('}')
		default:
			b.WriteString("${")
			b.WriteString(beforeDefault(inside))
			b.WriteByte('}')
		}
		pos = span.end
	}
	b.WriteString(val[pos:])
	return b.String()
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
