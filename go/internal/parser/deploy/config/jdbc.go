// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package config

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

type urlParts struct {
	driver string
	host   string
	port   string
	schema string
}

var (
	placeholderTokenRE = regexp.MustCompile(`(\{\{[^}]+\}\}|\$\{[^}]+\}|__ESHU_[A-Za-z0-9_./:#-]+__)`)
	oracleAtSlashRE    = regexp.MustCompile(`^//([^/:]+)(?::([^/]+))?/(.+)$`)
	oracleColonRE      = regexp.MustCompile(`^([^/:]+):([^/:]+):([^/:]+)$`)
)

func parseConnectionURL(raw string) urlParts {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return urlParts{}
	}

	var out urlParts
	rest := trimmed
	if strings.HasPrefix(strings.ToLower(trimmed), "jdbc:") {
		afterJDBC := trimmed[len("jdbc:"):]
		colonIdx := strings.IndexByte(afterJDBC, ':')
		if colonIdx <= 0 {
			return urlParts{}
		}
		out.driver = strings.ToLower(afterJDBC[:colonIdx])
		rest = afterJDBC[colonIdx+1:]
		if out.driver == "oracle" {
			return parseOracleRest(out, rest)
		}
		if out.driver == "h2" {
			return parseH2Rest(out, rest)
		}
	}

	// Standard URL or driver sub-URL such as postgresql://..., //..., or tcp://...
	if !strings.Contains(rest, "://") && !strings.HasPrefix(rest, "//") {
		return out
	}

	masked, tokens := maskPlaceholders(rest)
	var authOK bool
	masked, authOK = stripAuthorityUserinfo(masked)
	if !authOK {
		return out
	}
	// Strip semicolon query parameters used by SQL Server / Derby after authority userinfo removal.
	var semiParams string
	if semiIdx := strings.IndexByte(masked, ';'); semiIdx >= 0 {
		semiParams = masked[semiIdx+1:]
		masked = masked[:semiIdx]
	}

	parsed, err := url.Parse(masked)
	if err != nil || parsed.User != nil {
		return out
	}
	// Never read parsed.User (userinfo may contain user:pass); read host & port only.
	if out.driver == "" && parsed.Scheme != "" && !strings.EqualFold(parsed.Scheme, "tcp") && !strings.EqualFold(parsed.Scheme, "ssl") {
		out.driver = strings.ToLower(parsed.Scheme)
	}
	if h := parsed.Hostname(); h != "" {
		host := unmaskPlaceholders(h, tokens)
		if first, _, hasComma := strings.Cut(host, ","); hasComma {
			host = first
		}
		out.host = cleanURLComponent(host)
	}
	if p := parsed.Port(); p != "" {
		out.port = cleanURLComponent(unmaskPlaceholders(p, tokens))
	}
	if dbPath := strings.TrimPrefix(parsed.Path, "/"); dbPath != "" {
		out.schema = cleanURLComponent(unmaskPlaceholders(dbPath, tokens))
	}
	if out.schema == "" && semiParams != "" {
		for _, kv := range strings.Split(semiParams, ";") {
			k, v, hasEq := strings.Cut(kv, "=")
			if !hasEq {
				continue
			}
			lk := strings.ToLower(strings.TrimSpace(k))
			if lk == "databasename" || lk == "database" {
				out.schema = cleanURLComponent(unmaskPlaceholders(strings.TrimSpace(v), tokens))
			}
		}
	}
	return out
}

func parseOracleRest(out urlParts, rest string) urlParts {
	masked, tokens := maskPlaceholders(rest)
	// thin:@... or oci:@... — split on last '@' so '@' inside passwords cannot leak.
	if idx := strings.LastIndexByte(masked, '@'); idx >= 0 {
		target := masked[idx+1:]
		if cutIdx := strings.IndexAny(target, "?#;"); cutIdx >= 0 {
			target = target[:cutIdx]
		}
		if m := oracleAtSlashRE.FindStringSubmatch(target); len(m) == 4 {
			out.host = cleanURLComponent(unmaskPlaceholders(m[1], tokens))
			out.port = cleanURLComponent(unmaskPlaceholders(m[2], tokens))
			out.schema = cleanURLComponent(unmaskPlaceholders(m[3], tokens))
			return out
		}
		if m := oracleColonRE.FindStringSubmatch(target); len(m) == 4 {
			out.host = cleanURLComponent(unmaskPlaceholders(m[1], tokens))
			out.port = cleanURLComponent(unmaskPlaceholders(m[2], tokens))
			out.schema = cleanURLComponent(unmaskPlaceholders(m[3], tokens))
			return out
		}
	}
	return out
}

func parseH2Rest(out urlParts, rest string) urlParts {
	if strings.HasPrefix(strings.ToLower(rest), "mem:") || strings.HasPrefix(strings.ToLower(rest), "file:") {
		masked, tokens := maskPlaceholders(rest)
		name := masked[strings.IndexByte(masked, ':')+1:]
		if cutIdx := strings.IndexAny(name, ";?#"); cutIdx >= 0 {
			name = name[:cutIdx]
		}
		out.schema = cleanURLComponent(unmaskPlaceholders(name, tokens))
		return out
	}
	if idx := strings.Index(rest, "://"); idx >= 0 {
		sub := parseConnectionURL(rest)
		if sub.driver == "" {
			sub.driver = out.driver
		}
		return sub
	}
	return out
}

func stripAuthorityUserinfo(raw string) (string, bool) {
	authStart := -1
	if idx := strings.Index(raw, "://"); idx >= 0 {
		authStart = idx + 3
	} else if strings.HasPrefix(raw, "//") {
		authStart = 2
	}
	if authStart < 0 || authStart >= len(raw) {
		return raw, true
	}

	afterAuth := raw[authStart:]
	scope := afterAuth
	if qIdx := strings.IndexAny(afterAuth, "?#"); qIdx >= 0 {
		beforeQ := afterAuth[:qIdx]
		if strings.Contains(beforeQ, "@") || strings.ContainsAny(beforeQ, "/;") {
			scope = beforeQ
		} else if lastAt := strings.LastIndexByte(afterAuth, '@'); lastAt > qIdx {
			// Check whether '?' was inside a password before '@host' (e.g. //u:p?1@host/db).
			if strings.Contains(afterAuth[qIdx:lastAt], "=") {
				scope = beforeQ
			}
		} else {
			scope = beforeQ
		}
	}

	if atIdx := strings.LastIndexByte(scope, '@'); atIdx >= 0 {
		keepParamAt := false
		if semiIdx := strings.IndexByte(scope[:atIdx], ';'); semiIdx >= 0 {
			beforeSemi := scope[:semiIdx]
			afterAt := afterAuth[atIdx+1:]
			if isHostValidPort(beforeSemi) && strings.Contains(scope[semiIdx:atIdx], "=") && !strings.ContainsAny(afterAt, "/:") {
				keepParamAt = true
			}
		}
		if !keepParamAt {
			raw = raw[:authStart] + afterAuth[atIdx+1:]
		}
	}

	rem := raw[authStart:]
	if endIdx := strings.IndexAny(rem, "/?#;"); endIdx >= 0 {
		rem = rem[:endIdx]
	}
	if strings.Contains(rem, "@") {
		return "", false
	}
	return raw, true
}

func isHostValidPort(hostPort string) bool {
	if strings.Contains(hostPort, "/") {
		return false
	}
	colon := strings.LastIndexByte(hostPort, ':')
	if colon <= 0 || colon+1 >= len(hostPort) {
		return false
	}
	p, err := strconv.Atoi(hostPort[colon+1:])
	return err == nil && p >= 1 && p <= 65535
}

func maskPlaceholders(input string) (string, map[string]string) {
	tokens := map[string]string{}
	idx := 0
	masked := placeholderTokenRE.ReplaceAllStringFunc(input, func(match string) string {
		key := placeholderKey(idx)
		idx++
		tokens[key] = match
		return key
	})
	return masked, tokens
}

func unmaskPlaceholders(input string, tokens map[string]string) string {
	out := input
	for k, v := range tokens {
		out = strings.ReplaceAll(out, k, v)
	}
	return out
}

func placeholderKey(idx int) string {
	// Valid hostname label and numeric port token substitution would fail port parsing,
	// wait: allow hostname placeholder token `eshutok0` cleanly; if port was a placeholder, url.Port strips non-digits.
	return "eshutok" + string(rune('a'+idx%26))
}

func cleanURLComponent(val string) string {
	trimmed := strings.TrimSpace(val)
	if trimmed == "" || strings.Contains(trimmed, "@") ||
		strings.Contains(trimmed, "__ESHU_REF_") || strings.Contains(trimmed, "__ESHU_REDACTED__") {
		return ""
	}
	clean := sanitizeStructuralField(trimmed)
	if clean == "" || isSecretKeyName(clean) {
		return ""
	}
	return clean
}
