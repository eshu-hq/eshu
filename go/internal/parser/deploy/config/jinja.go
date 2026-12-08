// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package config

import (
	"regexp"
	"strings"
)

var (
	jinjaLookupRE  = regexp.MustCompile(`(?s)\blookup\s*\(\s*['"]([^'"]+)['"]\s*,\s*['"]([^'"]+)['"]`)
	cleanIdentRE   = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
	jinjaEqSpaceRE = regexp.MustCompile(`\s*=\s*`)
)

type j2InlineRef struct {
	line     int
	provider string
	keyName  string
	refPath  string
}

// preprocessJinja strips comments, statements, and filter fallback literals from
// Jinja2 templates while preserving exact newline counts so line numbers on the
// sanitized XML or properties buffer match the source file.
func preprocessJinja(src []byte) ([]byte, []j2InlineRef) {
	text := string(src)
	var out strings.Builder
	out.Grow(len(text))
	var refs []j2InlineRef

	line := 1
	i := 0
	for i < len(text) {
		if i+1 < len(text) && text[i] == '{' {
			switch text[i+1] {
			case '#':
				var end int
				if rel := strings.Index(text[i+2:], "#}"); rel >= 0 {
					end = i + 2 + rel + 2
				} else {
					end = len(text)
				}
				segment := text[i:end]
				out.WriteString(preserveNewlinesSpaces(segment))
				line += strings.Count(segment, "\n")
				i = end
				continue
			case '%':
				end, ok := findClosingTag(text, i+2, "%}")
				segment := text[i:end]
				if ok {
					inner := strings.TrimSuffix(strings.TrimPrefix(segment, "{%"), "%}")
					inner = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(inner, "-"), "-"))
					refs = append(refs, extractLookupRefs(line, inner)...)
				}
				out.WriteString(preserveNewlinesSpaces(segment))
				line += strings.Count(segment, "\n")
				i = end
				continue
			case '{':
				end, ok := findClosingTag(text, i+2, "}}")
				segment := text[i:end]
				if !ok {
					out.WriteString(appendNewlines("__ESHU_REDACTED__", strings.Count(segment, "\n")))
					line += strings.Count(segment, "\n")
					i = end
					continue
				}
				replacement, inlineRefs := sanitizeJinjaExpr(line, segment)
				refs = append(refs, inlineRefs...)
				out.WriteString(replacement)
				line += strings.Count(segment, "\n")
				i = end
				continue
			}
		}
		if text[i] == '\n' {
			line++
		}
		out.WriteByte(text[i])
		i++
	}
	return []byte(out.String()), refs
}

func findClosingTag(text string, start int, closeSeq string) (int, bool) {
	var quote byte
	for i := start; i < len(text); i++ {
		ch := text[i]
		if quote != 0 {
			if ch == '\\' && i+1 < len(text) {
				i++
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '\'' || ch == '"' {
			quote = ch
			continue
		}
		if strings.HasPrefix(text[i:], closeSeq) {
			return i + len(closeSeq), true
		}
	}
	return len(text), false
}

func preserveNewlinesSpaces(segment string) string {
	var b strings.Builder
	b.Grow(len(segment))
	for i := 0; i < len(segment); i++ {
		if segment[i] == '\n' {
			b.WriteByte('\n')
		} else {
			b.WriteByte(' ')
		}
	}
	return b.String()
}

func sanitizeJinjaExpr(line int, segment string) (string, []j2InlineRef) {
	if !strings.HasPrefix(segment, "{{") || !strings.HasSuffix(segment, "}}") {
		return appendNewlines("__ESHU_REDACTED__", strings.Count(segment, "\n")), nil
	}
	inner := strings.TrimSuffix(strings.TrimPrefix(segment, "{{"), "}}")
	inner = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(inner, "-"), "-"))
	expr := splitTopLevelPipe(inner)

	if refs := extractLookupRefs(line, expr); len(refs) > 0 {
		first := refs[0]
		marker := "__ESHU_REF_" + first.provider + "__" + sanitizeMarkerToken(first.refPath) + "~__"
		return appendNewlines(marker, strings.Count(segment, "\n")), refs
	}

	if cleanIdentRE.MatchString(expr) {
		var refs []j2InlineRef
		if isSecretKeyName(expr) {
			refs = append(refs, j2InlineRef{
				line:     line,
				provider: ProviderPlaceholder,
				keyName:  expr,
				refPath:  expr,
			})
		}
		return appendNewlines("{{"+expr+"}}", strings.Count(segment, "\n")), refs
	}

	return appendNewlines("__ESHU_REDACTED__", strings.Count(segment, "\n")), nil
}

func splitTopLevelPipe(expr string) string {
	var quote byte
	var depth int
	for i := 0; i < len(expr); i++ {
		ch := expr[i]
		if quote != 0 {
			if ch == '\\' && i+1 < len(expr) {
				i++
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		switch ch {
		case '\'', '"':
			quote = ch
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			if depth > 0 {
				depth--
			}
		case '|':
			if depth == 0 {
				return strings.TrimSpace(expr[:i])
			}
		}
	}
	return strings.TrimSpace(expr)
}

func extractLookupRefs(line int, expr string) []j2InlineRef {
	matches := jinjaLookupRE.FindAllStringSubmatch(expr, -1)
	if len(matches) == 0 {
		return nil
	}
	var out []j2InlineRef
	for _, m := range matches {
		plugin := strings.ToLower(strings.TrimSpace(m[1]))
		arg := strings.TrimSpace(m[2])
		switch {
		case strings.Contains(plugin, "hashi_vault") || strings.Contains(plugin, "vault"):
			target := extractLookupTarget(arg, "secret", "path")
			if target != "" {
				out = append(out, j2InlineRef{
					line:     line,
					provider: ProviderVault,
					keyName:  extractLeafKey(target, ""),
					refPath:  target,
				})
			}
		case strings.Contains(plugin, "ssm"):
			target := extractLookupTarget(arg, "name")
			if target != "" {
				out = append(out, j2InlineRef{
					line:     line,
					provider: ProviderSSM,
					keyName:  extractLeafKey(target, ""),
					refPath:  target,
				})
			}
		case plugin == "env" || plugin == "ansible.builtin.env":
			name := extractLookupTarget(arg)
			if name != "" {
				out = append(out, j2InlineRef{
					line:     line,
					provider: ProviderEnv,
					keyName:  name,
					refPath:  "env:" + name,
				})
			}
		}
	}
	return out
}

func extractLookupTarget(arg string, keyAliases ...string) string {
	normalized := jinjaEqSpaceRE.ReplaceAllString(strings.TrimSpace(arg), "=")
	if normalized == "" {
		return ""
	}
	fields := splitLookupFields(normalized)
	for _, field := range fields {
		k, v, hasEq := strings.Cut(field, "=")
		if !hasEq {
			continue
		}
		k = strings.Trim(k, "\"'")
		for _, alias := range keyAliases {
			if strings.EqualFold(k, alias) {
				val := strings.Trim(v, "\"'")
				if alias == "secret" {
					val = strings.ReplaceAll(val, ":", "#")
				}
				return sanitizeLookupPath(val)
			}
		}
	}
	if len(fields) > 0 && !strings.Contains(fields[0], "=") {
		if len(keyAliases) == 0 && !cleanIdentRE.MatchString(fields[0]) {
			return ""
		}
		val := strings.Trim(fields[0], "\"'")
		return sanitizeLookupPath(val)
	}
	return ""
}

func splitLookupFields(s string) []string {
	var fields []string
	var cur strings.Builder
	var quote byte
	flush := func() {
		if cur.Len() > 0 {
			fields = append(fields, cur.String())
			cur.Reset()
		}
	}
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			cur.WriteByte(ch)
			if ch == '\\' && i+1 < len(s) {
				i++
				cur.WriteByte(s[i])
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		switch ch {
		case '\'', '"':
			quote = ch
			cur.WriteByte(ch)
		case ' ', '\t', '\n', '\r', ',':
			flush()
		default:
			cur.WriteByte(ch)
		}
	}
	flush()
	return fields
}

func sanitizeLookupPath(val string) string {
	if val == "" || strings.ContainsAny(val, "=@,\"' \t\n\r{}") {
		return ""
	}
	return sanitizeField(val)
}

func sanitizeMarkerToken(val string) string {
	var b strings.Builder
	for i := 0; i < len(val); i++ {
		ch := val[i]
		if (ch >= 'A' && ch <= 'Z') || (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') ||
			ch == '_' || ch == '.' || ch == '/' || ch == ':' || ch == '#' || ch == '-' {
			b.WriteByte(ch)
		}
	}
	if b.Len() == 0 {
		return "ref"
	}
	return b.String()
}

func appendNewlines(s string, count int) string {
	if count <= 0 {
		return s
	}
	return s + strings.Repeat("\n", count)
}
