// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package shared

import (
	"regexp"
	"strings"
)

var (
	validOSPackageNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]*$`)
	pythonInterpPkgPattern    = regexp.MustCompile(`^python(?:2(?:\.\d+)?|3(?:\.\d+)?)?$`)
	rubyInterpPkgPattern      = regexp.MustCompile(`^ruby(?:\d+(?:\.\d+)?)?$`)
	phpInterpPkgPattern       = regexp.MustCompile(`^php(?:\d+(?:\.\d+)?)?(?:-cli)?$`)
	tomcatInterpPkgPattern    = regexp.MustCompile(`^tomcat(\d+)$`)
)

// IsValidOSPackageName reports whether name matches the strict OS package
// identifier grammar without shell operators, quotes, or template punctuation.
func IsValidOSPackageName(name string) bool {
	return validOSPackageNamePattern.MatchString(name)
}

// IsSecretKeyName reports whether key matches a credential-bearing field or
// variable name that must never emit a literal value.
func IsSecretKeyName(key string) bool {
	lower := strings.ToLower(strings.TrimSpace(key))
	if lower == "" {
		return false
	}
	for _, token := range []string{
		"password", "passwd", "secret", "token", "api_key", "apikey",
		"private_key", "access_key", "credential", "auth_key", "passphrase",
		"keystore_pass", "truststore_pass", "vault_pass", "signing_key",
	} {
		if strings.Contains(lower, token) {
			return true
		}
	}
	return false
}

// IsSecretDependencyName reports whether name is a secret key or credential
// token (such as pwd, auth, pass, token, secret) rather than an OS package.
func IsSecretDependencyName(name string) bool {
	if IsSecretKeyName(name) {
		return true
	}
	parts := strings.FieldsFunc(strings.ToLower(strings.TrimSpace(name)), func(r rune) bool {
		return r == '_' || r == '-' || r == '.'
	})
	for _, part := range parts {
		switch part {
		case "pwd", "auth", "pass", "token", "secret", "password", "passwd", "credential", "apikey":
			return true
		}
	}
	return false
}

// MatchInterpreterPackageRuntime matches exact or versioned OS interpreter
// packages (never library bindings such as python3-pip or ruby-bundler).
func MatchInterpreterPackageRuntime(pkgName, pkgVer string) (runtime, version string, ok bool) {
	lower := strings.ToLower(strings.TrimSpace(pkgName))
	if m := tomcatInterpPkgPattern.FindStringSubmatch(lower); len(m) == 2 {
		ver := strings.TrimSpace(pkgVer)
		if ver == "" {
			ver = m[1]
		}
		return "tomcat", ver, ver != ""
	}
	if pkgVer == "" {
		return "", "", false
	}
	switch {
	case lower == "nodejs" || lower == "node":
		return "node", pkgVer, true
	case pythonInterpPkgPattern.MatchString(lower):
		return "python", pkgVer, true
	case lower == "golang" || lower == "go":
		return "go", pkgVer, true
	case rubyInterpPkgPattern.MatchString(lower):
		return "ruby", pkgVer, true
	case phpInterpPkgPattern.MatchString(lower):
		return "php", pkgVer, true
	default:
		return "", "", false
	}
}

type shellQuoteScanner struct {
	quote   byte // 0, '\'', '"', or 'A' for ANSI-C $'...'
	escaped bool
}

func (q *shellQuoteScanner) step(s string, i int) (consumed bool, next int) {
	ch := s[i]
	if q.escaped {
		q.escaped = false
		return true, i + 1
	}
	if q.quote == '\'' {
		if ch == '\'' {
			q.quote = 0
		}
		return true, i + 1
	}
	if q.quote == 'A' {
		if ch == '\\' {
			q.escaped = true
			return true, i + 1
		}
		if ch == '\'' {
			q.quote = 0
		}
		return true, i + 1
	}
	if q.quote == '"' {
		if ch == '\\' {
			q.escaped = true
			return true, i + 1
		}
		if ch == '"' {
			q.quote = 0
		}
		return true, i + 1
	}
	if ch == '\\' {
		q.escaped = true
		return true, i + 1
	}
	if ch == '$' && i+1 < len(s) && s[i+1] == '\'' {
		q.quote = 'A'
		return true, i + 2
	}
	if ch == '\'' || ch == '"' {
		q.quote = ch
		return true, i + 1
	}
	return false, i + 1
}

func isCommentBoundary(prev byte) bool {
	return prev == ' ' || prev == '\t' || prev == ';' || prev == '&' || prev == '|' || prev == '(' || prev == '\n'
}

func isShellSepOrSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == ';' || b == '&' || b == '|' || b == '(' || b == ')' || b == '>' || b == '<'
}

// StripShellComment removes an unquoted inline `#` comment from a shell line.
func StripShellComment(line string) string {
	var q shellQuoteScanner
	for i := 0; i < len(line); {
		if q.quote == 0 && !q.escaped && strings.HasPrefix(line[i:], "{#") {
			if end := strings.Index(line[i+2:], "#}"); end >= 0 {
				i += 2 + end + 2
				continue
			}
			return line
		}
		if consumed, next := q.step(line, i); consumed {
			i = next
			continue
		}
		if line[i] == '#' && (i == 0 || isCommentBoundary(line[i-1])) {
			return line[:i]
		}
		i++
	}
	return line
}

// StripTemplateExpressions replaces `{{ ... }}`, `{# ... #}`, `{% ... %}`,
// `${ ... }`, `$(...)`, and backtick spans with an inert `"{{}}"` marker.
func StripTemplateExpressions(line string) string {
	if !strings.Contains(line, "{{") && !strings.Contains(line, "{#") && !strings.Contains(line, "{%") &&
		!strings.Contains(line, "${") && !strings.Contains(line, "$(") && !strings.Contains(line, "`") {
		return line
	}
	var out strings.Builder
	out.Grow(len(line))
	for i := 0; i < len(line); {
		switch {
		case strings.HasPrefix(line[i:], "{#"):
			end := len(line)
			if closeIdx := strings.Index(line[i+2:], "#}"); closeIdx >= 0 {
				end = i + 2 + closeIdx + 2
			}
			out.WriteString(" {{}} ")
			i = end
		case strings.HasPrefix(line[i:], "{%"):
			end := findBalancedDelimEnd(line, i+2, "%}")
			out.WriteString(" {{}} ")
			i = end
		case strings.HasPrefix(line[i:], "{{"):
			end := findBalancedDelimEnd(line, i+2, "}}")
			out.WriteString("{{}}")
			i = end
		case strings.HasPrefix(line[i:], "${"):
			end := findBalancedBraceEnd(line, i+2, '{', '}')
			out.WriteString("{{}}")
			i = end
		case strings.HasPrefix(line[i:], "$("):
			end := findBalancedBraceEnd(line, i+2, '(', ')')
			out.WriteString("{{}}")
			i = end
		case line[i] == '`':
			end := i + 1
			escaped := false
			for end < len(line) {
				if escaped {
					escaped = false
					end++
					continue
				}
				if line[end] == '\\' {
					escaped = true
					end++
					continue
				}
				if line[end] == '`' {
					end++
					break
				}
				end++
			}
			out.WriteString("{{}}")
			i = end
		default:
			out.WriteByte(line[i])
			i++
		}
	}
	return out.String()
}

func findBalancedDelimEnd(s string, start int, delim string) int {
	var q shellQuoteScanner
	for i := start; i < len(s); {
		if q.quote == 0 && !q.escaped && strings.HasPrefix(s[i:], delim) {
			return i + len(delim)
		}
		_, i = q.step(s, i)
	}
	return len(s)
}

func findBalancedBraceEnd(s string, start int, openCh, closeCh byte) int {
	depth := 1
	var q shellQuoteScanner
	for i := start; i < len(s); {
		if q.quote == 0 && !q.escaped {
			switch s[i] {
			case openCh:
				depth++
				i++
				continue
			case closeCh:
				depth--
				if depth == 0 {
					return i + 1
				}
				i++
				continue
			}
		}
		_, i = q.step(s, i)
	}
	return len(s)
}

// StripShellRedirects removes unquoted shell file-descriptor redirects such as
// `2>&1`, `1>&2`, `2>/dev/null`, `&>/dev/null`, and `<<< word` from a command.
func StripShellRedirects(line string) string {
	var out strings.Builder
	out.Grow(len(line))
	var q shellQuoteScanner
	for i := 0; i < len(line); {
		if q.quote == 0 && !q.escaped {
			if end, ok := matchShellRedirect(line, i); ok {
				out.WriteByte(' ')
				i = end
				continue
			}
		}
		_, next := q.step(line, i)
		out.WriteString(line[i:next])
		i = next
	}
	return out.String()
}

func matchShellRedirect(line string, i int) (int, bool) {
	opStart := i
	ch := line[i]
	if ch >= '0' && ch <= '9' && (i == 0 || isShellSepOrSpace(line[i-1])) {
		dEnd := i + 1
		for dEnd < len(line) && line[dEnd] >= '0' && line[dEnd] <= '9' {
			dEnd++
		}
		if dEnd == len(line) || (line[dEnd] != '>' && line[dEnd] != '<') {
			return 0, false
		}
		opStart = dEnd
	} else if ch == '&' && i+1 < len(line) && line[i+1] == '>' {
		opStart = i + 1
	} else if ch != '>' && ch != '<' {
		return 0, false
	}

	j := opStart
	switch {
	case strings.HasPrefix(line[j:], "<<<"):
		j += 3
	case strings.HasPrefix(line[j:], "<<"):
		j += 2
		if j < len(line) && line[j] == '-' {
			j++
		}
	case strings.HasPrefix(line[j:], ">&"), strings.HasPrefix(line[j:], "<&"),
		strings.HasPrefix(line[j:], ">>"), strings.HasPrefix(line[j:], "<>"),
		strings.HasPrefix(line[j:], ">|"):
		j += 2
	default:
		j++
	}
	for j < len(line) && (line[j] == ' ' || line[j] == '\t') {
		j++
	}
	var wq shellQuoteScanner
	for j < len(line) {
		if wq.quote == 0 && !wq.escaped && isShellSepOrSpace(line[j]) {
			break
		}
		_, j = wq.step(line, j)
	}
	return j, true
}
