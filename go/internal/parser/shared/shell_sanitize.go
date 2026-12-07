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

// StripShellComment removes an unquoted inline `#` comment from a shell line.
func StripShellComment(line string) string {
	var quote byte
	escaped := false
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if escaped {
			escaped = false
			continue
		}
		if quote == '\'' {
			if ch == '\'' {
				quote = 0
			}
			continue
		}
		if ch == '\\' {
			escaped = true
			continue
		}
		if quote == '"' {
			if ch == '"' {
				quote = 0
			}
			continue
		}
		if ch == '\'' || ch == '"' {
			quote = ch
			continue
		}
		if ch == '#' {
			if i == 0 {
				return ""
			}
			prev := line[i-1]
			if prev == ' ' || prev == '\t' || prev == ';' || prev == '&' || prev == '|' || prev == '(' {
				return line[:i]
			}
		}
	}
	return line
}

// StripTemplateExpressions replaces `{{ ... }}`, `${ ... }`, `$(...)`, and
// backtick spans with an inert `"{{}}"` marker before token splitting.
func StripTemplateExpressions(line string) string {
	if !strings.Contains(line, "{{") && !strings.Contains(line, "${") && !strings.Contains(line, "$(") && !strings.Contains(line, "`") {
		return line
	}
	var out strings.Builder
	out.Grow(len(line))
	for i := 0; i < len(line); {
		switch {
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
	var quote byte
	escaped := false
	for i := start; i < len(s); i++ {
		ch := s[i]
		if escaped {
			escaped = false
			continue
		}
		if quote != 0 {
			if ch == '\\' {
				escaped = true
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
		if strings.HasPrefix(s[i:], delim) {
			return i + len(delim)
		}
	}
	return len(s)
}

func findBalancedBraceEnd(s string, start int, openCh, closeCh byte) int {
	depth := 1
	var quote byte
	escaped := false
	for i := start; i < len(s); i++ {
		ch := s[i]
		if escaped {
			escaped = false
			continue
		}
		if quote != 0 {
			if ch == '\\' {
				escaped = true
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
		case openCh:
			depth++
		case closeCh:
			depth--
			if depth == 0 {
				return i + 1
			}
		}
	}
	return len(s)
}
