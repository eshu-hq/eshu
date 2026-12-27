// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"regexp"
	"strings"
)

var reCallSite = regexp.MustCompile(`(?:([A-Za-z_][A-Za-z0-9_]*)\s*(?:\.|::|->)\s*)?([A-Za-z_][A-Za-z0-9_]*)\s*\(`)

var lexicalKeywords = map[string]struct{}{
	"if": {}, "else": {}, "elif": {}, "for": {}, "while": {},
	"switch": {}, "case": {}, "catch": {}, "except": {}, "finally": {},
	"return": {}, "yield": {}, "throw": {}, "raise": {}, "new": {},
	"delete": {}, "typeof": {}, "instanceof": {}, "sizeof": {}, "alignof": {},
	"def": {}, "class": {}, "function": {}, "fn": {}, "func": {},
	"fun": {}, "struct": {}, "interface": {}, "enum": {}, "trait": {},
	"impl": {}, "module": {}, "import": {}, "from": {}, "export": {},
	"require": {}, "include": {}, "using": {}, "namespace": {}, "package": {},
	"async": {}, "await": {}, "with": {}, "as": {}, "in": {},
	"is": {}, "not": {}, "and": {}, "or": {}, "assert": {},
	"super": {}, "this": {}, "self": {}, "match": {}, "loop": {},
	"when": {}, "guard": {}, "defer": {}, "do": {}, "try": {},
	"print": {}, "println": {}, "len": {}, "range": {}, "list": {},
	"dict": {}, "set": {}, "tuple": {}, "str": {}, "int": {},
	"float": {}, "bool": {}, "type": {}, "object": {}, "void": {},
}

// stripCommentsAndStrings replaces comment and string literal contents with
// spaces while preserving exact line breaks so brace counting and call regexes
// operate only on executable code tokens.
func stripCommentsAndStrings(src []byte, lang string) []string {
	hashComment := lang == "python" || lang == "ruby" || lang == "php"
	slashComment := lang != "python" && lang != "ruby"

	out := make([]byte, len(src))
	inLineComment := false
	inBlockComment := false
	var quote byte
	tripleQuote := false

	for i := 0; i < len(src); i++ {
		ch := src[i]
		if ch == '\n' {
			out[i] = '\n'
			inLineComment = false
			if quote != 0 && !tripleQuote && quote != '`' {
				quote = 0
			}
			continue
		}
		if inLineComment {
			out[i] = ' '
			continue
		}
		if inBlockComment {
			if ch == '*' && i+1 < len(src) && src[i+1] == '/' {
				out[i] = ' '
				out[i+1] = ' '
				i++
				inBlockComment = false
			} else {
				out[i] = ' '
			}
			continue
		}
		if quote != 0 {
			out[i] = ' '
			if ch == '\\' && i+1 < len(src) && src[i+1] != '\n' {
				out[i+1] = ' '
				i++
				continue
			}
			if tripleQuote && ch == quote && i+2 < len(src) && src[i+1] == quote && src[i+2] == quote {
				out[i+1] = ' '
				out[i+2] = ' '
				i += 2
				quote = 0
				tripleQuote = false
				continue
			}
			if !tripleQuote && ch == quote {
				quote = 0
			}
			continue
		}

		if hashComment && ch == '#' {
			// Preserve Rust-like attributes? Rust does not use hashComment.
			inLineComment = true
			out[i] = ' '
			continue
		}
		if slashComment && ch == '/' && i+1 < len(src) {
			if src[i+1] == '/' {
				inLineComment = true
				out[i] = ' '
				out[i+1] = ' '
				i++
				continue
			}
			if src[i+1] == '*' {
				inBlockComment = true
				out[i] = ' '
				out[i+1] = ' '
				i++
				continue
			}
		}
		if ch == '"' || ch == '\'' || ch == '`' {
			quote = ch
			tripleQuote = lang == "python" && ch != '`' && i+2 < len(src) && src[i+1] == ch && src[i+2] == ch
			out[i] = ' '
			if tripleQuote {
				out[i+1] = ' '
				out[i+2] = ' '
				i += 2
			}
			continue
		}
		out[i] = ch
	}

	return strings.Split(string(out), "\n")
}

func findBraceBlockEnd(cleanLines []string, startIdx int) int {
	depth := 0
	opened := false
	for i := startIdx; i < len(cleanLines); i++ {
		line := cleanLines[i]
		for j := 0; j < len(line); j++ {
			switch line[j] {
			case '{':
				depth++
				opened = true
			case '}':
				if opened {
					depth--
					if depth <= 0 {
						return i + 1
					}
				}
			case ';':
				if !opened && i == startIdx {
					return i + 1
				}
			}
		}
		if !opened && i-startIdx >= 4 {
			return startIdx + 1
		}
	}
	return len(cleanLines)
}

func findIndentBlockEnd(rawLines, cleanLines []string, startIdx int) int {
	baseIndent := leadingIndent(rawLines[startIdx])
	lastNonBlank := startIdx
	for i := startIdx + 1; i < len(cleanLines); i++ {
		trimmed := strings.TrimSpace(cleanLines[i])
		if trimmed == "" {
			continue
		}
		ind := leadingIndent(rawLines[i])
		if ind <= baseIndent {
			return lastNonBlank + 1
		}
		lastNonBlank = i
	}
	return lastNonBlank + 1
}

var (
	reRubyBlockOpen = regexp.MustCompile(`\b(?:class|module|def|if|unless|case|while|until|begin|for)\b|\bdo\b`)
	reRubyBlockEnd  = regexp.MustCompile(`\bend\b`)
)

func findRubyBlockEnd(cleanLines []string, startIdx int) int {
	depth := 0
	for i := startIdx; i < len(cleanLines); i++ {
		line := strings.TrimSpace(cleanLines[i])
		if line == "" {
			continue
		}
		opens := len(reRubyBlockOpen.FindAllStringIndex(line, -1))
		closes := len(reRubyBlockEnd.FindAllStringIndex(line, -1))
		depth += opens - closes
		if depth <= 0 {
			return i + 1
		}
	}
	return len(cleanLines)
}

func leadingIndent(line string) int {
	count := 0
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case ' ':
			count++
		case '\t':
			count += 4
		default:
			return count
		}
	}
	return count
}

func collectPrecedingDecorators(rawLines []string, idx int) string {
	var decs []string
	for i := idx - 1; i >= 0 && idx-i <= 6; i-- {
		trimmed := strings.TrimSpace(rawLines[i])
		if trimmed == "" {
			break
		}
		if strings.HasPrefix(trimmed, "@") || strings.HasPrefix(trimmed, "#[") ||
			(strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]")) {
			decs = append([]string{trimmed}, decs...)
			continue
		}
		break
	}
	return strings.Join(decs, " ")
}

func scanBodyCalls(
	out *extractedFile,
	cleanLines []string,
	node extractedNode,
) {
	startIdx := max(0, node.StartLine-1)
	endIdx := min(len(cleanLines), node.EndLine)
	for i := startIdx; i < endIdx; i++ {
		line := cleanLines[i]
		matches := reCallSite.FindAllStringSubmatch(line, -1)
		for _, m := range matches {
			qualifier := m[1]
			target := m[2]
			if target == "" {
				continue
			}
			if _, kw := lexicalKeywords[target]; kw {
				continue
			}
			// Skip the declaration signature itself on start line.
			if i+1 == node.StartLine && target == node.Name && qualifier == "" {
				continue
			}
			if qualifier == "this" || qualifier == "self" {
				qualifier = node.Receiver
			}
			out.RawRefs = append(out.RawRefs, extractedRawRef{
				SourceUID:  node.UID,
				SourcePath: out.Path,
				EdgeKind:   EdgeKindCalls,
				TargetName: target,
				Qualifier:  qualifier,
				Line:       i + 1,
			})
		}
	}
}

func splitBaseTypeNames(raw string) []string {
	cleaned := strings.NewReplacer("<", " ", ">", " ", "(", " ", ")", " ").Replace(raw)
	parts := strings.Split(cleaned, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		fields := strings.Fields(strings.TrimSpace(p))
		if len(fields) == 0 {
			continue
		}
		candidate := fields[len(fields)-1]
		if idx := strings.LastIndexAny(candidate, ".:"); idx >= 0 {
			candidate = candidate[idx+1:]
		}
		candidate = strings.TrimSpace(candidate)
		if candidate == "" || candidate == "object" || candidate == "ABC" {
			continue
		}
		if isIdentifier(candidate) {
			out = append(out, candidate)
		}
	}
	return out
}

func isIdentifier(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
		isDigit := c >= '0' && c <= '9'
		if i == 0 && !isAlpha {
			return false
		}
		if !isAlpha && !isDigit {
			return false
		}
	}
	return true
}
