// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package parserkit

import (
	"regexp"
	"strings"
)

type shellToken struct {
	text           string
	shellExpansion bool
}

type shellOperator struct {
	op     string
	index  int
	length int
}

var heredocStartRE = regexp.MustCompile(`<<(-?)[ \t]*['"]?([A-Za-z_][A-Za-z0-9_]*)['"]?`)

func shellExpansionStarts(ch, next, quote byte, tokenStarted bool) bool {
	if quote == 0 {
		switch ch {
		case '*', '?', '[', '{':
			return true
		case '~':
			return !tokenStarted
		}
	}
	if ch == '`' {
		return true
	}
	if ch != '$' {
		return false
	}
	switch next {
	case '\'', '"':
		return quote == 0
	case '(', '{', '$', '?', '#', '@', '*', '-', '!':
		return true
	}
	return (next >= 'a' && next <= 'z') || (next >= 'A' && next <= 'Z') || (next >= '0' && next <= '9') || next == '_'
}

func tokenizeShellCommand(input string) ([]shellToken, bool) {
	var tokens []shellToken
	var cur strings.Builder
	var quote byte
	lastToken := ""
	tokenStarted := false
	redirectionOp := false
	tokenExpansion := false

	flush := func() {
		if tokenStarted {
			s := cur.String()
			tokens = append(tokens, shellToken{text: s, shellExpansion: tokenExpansion})
			lastToken = s
			cur.Reset()
			tokenStarted = false
			tokenExpansion = false
			redirectionOp = false
		}
	}

	n := len(input)
	for i := 0; i < n; i++ {
		ch := input[i]
		var next byte
		if i+1 < n {
			next = input[i+1]
		}

		if quote != 0 {
			if ch == quote {
				quote = 0
			} else if quote == '"' && ch == '\\' && i+1 < n {
				switch next {
				case '$', '`', '"', '\\':
					i++
					cur.WriteByte(next)
				case '\n':
					i++
				default:
					cur.WriteByte(ch)
				}
				redirectionOp = false
			} else {
				cur.WriteByte(ch)
				if quote == '"' && shellExpansionStarts(ch, next, quote, tokenStarted) {
					tokenExpansion = true
				}
				redirectionOp = false
			}
			continue
		}

		switch ch {
		case '\'', '"':
			quote = ch
			tokenStarted = true
			redirectionOp = false
		case '#':
			if !tokenStarted {
				goto done
			}
			cur.WriteByte(ch)
			redirectionOp = false
		case '\\':
			if i+1 < n {
				i++
				if next != '\n' {
					cur.WriteByte(next)
					tokenStarted = true
					redirectionOp = false
				}
			}
		case ';':
			flush()
			goto done
		case '&':
			if redirectionOp || (!tokenStarted && next == '>') {
				cur.WriteByte(ch)
				tokenStarted = true
				redirectionOp = false
				continue
			}
			flush()
			goto done
		case '|':
			if redirectionOp {
				cur.WriteByte(ch)
				redirectionOp = false
				continue
			}
			flush()
			goto done
		case '\n', '\r':
			flush()
			switch lastToken {
			case "-run", "--run", "-test.run", "--test.run":
			default:
				goto done
			}
		case ' ', '\t':
			flush()
		default:
			if shellExpansionStarts(ch, next, 0, tokenStarted) {
				tokenExpansion = true
			}
			cur.WriteByte(ch)
			tokenStarted = true
			redirectionOp = ch == '<' || ch == '>'
		}
	}

done:
	if tokenStarted {
		tokens = append(tokens, shellToken{text: cur.String(), shellExpansion: tokenExpansion})
	}
	return tokens, quote == 0
}

func firstShellOperator(input string) (shellOperator, bool) {
	var quote byte
	atWordStart := true
	braceDepth := 0
	parenDepth := 0
	n := len(input)

	for i := 0; i < n; i++ {
		ch := input[i]
		var next, prev byte
		if i+1 < n {
			next = input[i+1]
		}
		if i > 0 {
			prev = input[i-1]
		}

		if quote != 0 {
			if ch == quote {
				quote = 0
			} else if quote == '"' && ch == '\\' {
				i++
			}
			continue
		}

		switch ch {
		case '\'', '"':
			quote = ch
			atWordStart = false
		case '\\':
			i++
			atWordStart = false
		case '{':
			if atWordStart && (next == 0 || isShellSpace(next) || next == '{') {
				braceDepth++
			}
			atWordStart = true
		case '}':
			if braceDepth > 0 {
				braceDepth--
			}
			atWordStart = false
		case '(':
			if prev != '$' {
				parenDepth++
			}
			atWordStart = true
		case ')':
			if parenDepth > 0 {
				parenDepth--
			}
			atWordStart = false
		case '#':
			if atWordStart {
				for i+1 < n {
					if input[i+1] == '\r' || input[i+1] == '\n' {
						break
					}
					i++
				}
				continue
			}
			atWordStart = false
		case ';':
			if braceDepth > 0 || parenDepth > 0 {
				atWordStart = true
				continue
			}
			return shellOperator{op: ";", index: i, length: 1}, true
		case '&':
			if prev == '>' || prev == '<' || next == '>' {
				atWordStart = false
				continue
			}
			if braceDepth > 0 || parenDepth > 0 {
				atWordStart = true
				if next == '&' {
					i++
				}
				continue
			}
			if next == '&' {
				return shellOperator{op: "&&", index: i, length: 2}, true
			}
			return shellOperator{op: "&", index: i, length: 1}, true
		case '|':
			if prev == '>' {
				atWordStart = false
				continue
			}
			if braceDepth > 0 || parenDepth > 0 {
				atWordStart = true
				if next == '|' {
					i++
				}
				continue
			}
			if next == '|' {
				return shellOperator{op: "||", index: i, length: 2}, true
			}
			return shellOperator{op: "|", index: i, length: 1}, true
		case '\r':
			if braceDepth > 0 || parenDepth > 0 {
				atWordStart = true
				continue
			}
			l := 1
			if next == '\n' {
				l = 2
			}
			return shellOperator{op: "\n", index: i, length: l}, true
		case '\n':
			if braceDepth > 0 || parenDepth > 0 {
				atWordStart = true
				continue
			}
			return shellOperator{op: "\n", index: i, length: 1}, true
		case ' ', '\t':
			atWordStart = true
		default:
			atWordStart = false
		}
	}
	return shellOperator{}, false
}

func isShellSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '\v' || b == '\f'
}

func stripShellHeredocBodies(input string) (string, bool) {
	var out strings.Builder
	rest := input
	for {
		nl := strings.IndexByte(rest, '\n')
		if nl < 0 {
			out.WriteString(rest)
			return out.String(), true
		}
		line := rest[:nl]
		rest = rest[nl+1:]
		out.WriteString(line)
		out.WriteByte('\n')

		if m := heredocStartRE.FindStringSubmatch(line); m != nil {
			stripTabs := m[1] == "-"
			delim := m[2]
			for {
				var bodyLine string
				if bnl := strings.IndexByte(rest, '\n'); bnl >= 0 {
					bodyLine = rest[:bnl]
					rest = rest[bnl+1:]
				} else {
					bodyLine = rest
					rest = ""
				}
				comparable := strings.TrimRight(bodyLine, "\r")
				if stripTabs {
					comparable = strings.TrimLeft(comparable, "\t")
				}
				if comparable == delim {
					out.WriteString(bodyLine)
					out.WriteByte('\n')
					break
				}
				if rest == "" {
					return "", false
				}
			}
		}
	}
}

func shellQuoteToken(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func isShellAssignment(tok string) bool {
	eq := strings.IndexByte(tok, '=')
	if eq <= 0 {
		return false
	}
	name := strings.TrimSuffix(tok[:eq], "+")
	return isASCIIIdent(name)
}

func isShellVarName(tok string) bool {
	return isASCIIIdent(tok)
}

func isShellExecutable(tok string) bool {
	base := tok
	if idx := strings.LastIndexByte(tok, '/'); idx >= 0 {
		base = tok[idx+1:]
	}
	switch base {
	case "sh", "bash", "zsh", "dash", "ksh":
		return true
	default:
		return false
	}
}

func isAlpha(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func isDashCFlag(tok string) bool {
	if len(tok) < 2 || tok[0] != '-' {
		return false
	}
	hasC := false
	for i := 1; i < len(tok); i++ {
		c := tok[i]
		if !isAlpha(c) {
			return false
		}
		if c == 'c' {
			hasC = true
		}
	}
	return hasC
}
