// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package config

import (
	"net/url"
	"regexp"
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
	// Strip semicolon query parameters used by SQL Server / Derby before url.Parse
	var semiParams string
	if semiIdx := strings.IndexByte(masked, ';'); semiIdx >= 0 {
		semiParams = masked[semiIdx+1:]
		masked = masked[:semiIdx]
	}

	parsed, err := url.Parse(masked)
	if err != nil {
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
	// thin:@... or oci:@...
	if idx := strings.IndexByte(masked, '@'); idx >= 0 {
		target := masked[idx+1:]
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
		name := rest[strings.IndexByte(rest, ':')+1:]
		if semi, _, hasSemi := strings.Cut(name, ";"); hasSemi {
			name = semi
		}
		out.schema = cleanURLComponent(name)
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
	if trimmed == "" || strings.Contains(trimmed, "__ESHU_REF_") || strings.Contains(trimmed, "__ESHU_REDACTED__") {
		return ""
	}
	if isSecretKeyName(trimmed) {
		return ""
	}
	return sanitizeField(trimmed)
}
