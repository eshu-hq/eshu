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
	jinjaMaskTokenRE = regexp.MustCompile(`^\{\{[^}]+\}\}`)
	eshuMaskTokenRE  = regexp.MustCompile(`^__ESHU_[A-Za-z0-9_./:#-]+__`)
	oracleAtSlashRE  = regexp.MustCompile(`^//([^/:]+)(?::([^/]+))?/(.+)$`)
	oracleColonRE    = regexp.MustCompile(`^([^/:]+):([^/:]+):([^/:]+)$`)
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
	var semiParams string
	masked, semiParams = splitSemicolonAuthorityParams(out.driver, masked)
	var authOK bool
	masked, authOK = stripAuthorityUserinfo(masked)
	if !authOK {
		return out
	}
	// Strip semicolon query parameters used by SQL Server / Derby after authority userinfo removal.
	if semiIdx := strings.IndexByte(masked, ';'); semiIdx >= 0 {
		if semiParams != "" {
			semiParams = masked[semiIdx+1:] + ";" + semiParams
		} else {
			semiParams = masked[semiIdx+1:]
		}
		masked = masked[:semiIdx]
	}
	masked = selectFirstMultiHostAuthority(masked)

	parsed, err := url.Parse(masked)
	if err != nil || parsed.User != nil {
		return out
	}
	// Never read parsed.User (userinfo may contain user:pass); read host & port only.
	if out.driver == "" && parsed.Scheme != "" && !strings.EqualFold(parsed.Scheme, "tcp") && !strings.EqualFold(parsed.Scheme, "ssl") {
		out.driver = strings.ToLower(parsed.Scheme)
	}
	if parsed.Host != "" {
		if first, _, hasComma := strings.Cut(parsed.Host, ","); hasComma {
			h, p := splitHostPortValue(first)
			out.host = cleanURLComponent(unmaskPlaceholders(h, tokens))
			out.port = cleanURLComponent(unmaskPlaceholders(p, tokens))
		} else {
			if h := parsed.Hostname(); h != "" {
				out.host = cleanURLComponent(unmaskPlaceholders(h, tokens))
			}
			if p := parsed.Port(); p != "" {
				out.port = cleanURLComponent(unmaskPlaceholders(p, tokens))
			}
		}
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

func selectFirstMultiHostAuthority(raw string) string {
	authStart := authorityStartIndex(raw)
	if authStart < 0 || authStart >= len(raw) {
		return raw
	}
	afterAuth := raw[authStart:]
	authEnd := len(afterAuth)
	if endIdx := strings.IndexAny(afterAuth, "/?#"); endIdx >= 0 {
		authEnd = endIdx
	}
	authority := afterAuth[:authEnd]
	first, _, hasComma := strings.Cut(authority, ",")
	if !hasComma {
		return raw
	}
	return raw[:authStart] + first + afterAuth[authEnd:]
}

func authorityStartIndex(raw string) int {
	if idx := strings.Index(raw, "://"); idx >= 0 {
		return idx + 3
	}
	if strings.HasPrefix(raw, "//") {
		return 2
	}
	return -1
}

func isSemicolonParamDriver(driver string) bool {
	switch strings.ToLower(driver) {
	case "sqlserver", "jtds", "derby", "informix-sqli":
		return true
	default:
		return false
	}
}

func splitSemicolonAuthorityParams(driver, raw string) (string, string) {
	if !isSemicolonParamDriver(driver) {
		return raw, ""
	}
	authStart := authorityStartIndex(raw)
	if authStart < 0 || authStart >= len(raw) {
		return raw, ""
	}
	afterAuth := raw[authStart:]
	semiIdx := strings.IndexByte(afterAuth, ';')
	if semiIdx <= 0 {
		return raw, ""
	}
	beforeSemi := afterAuth[:semiIdx]
	if strings.Contains(beforeSemi, "@") {
		return raw, ""
	}
	if !isSemicolonAuthorityPrefix(beforeSemi, afterAuth[semiIdx+1:]) {
		return raw, ""
	}
	return raw[:authStart+semiIdx], afterAuth[semiIdx+1:]
}

func isSemicolonAuthorityPrefix(beforeSemi, afterSemi string) bool {
	host, port := splitHostPortValue(beforeSemi)
	if !isValidAuthorityHost(host) {
		return false
	}
	hasPort := port != ""
	if hasPort && !isValidPortString(port) {
		return false
	}
	relAt := strings.LastIndexByte(afterSemi, '@')
	if relAt < 0 {
		return true
	}
	paramsBeforeAt := afterSemi[:relAt]
	if !strings.Contains(paramsBeforeAt, "=") {
		return false
	}
	afterAt := afterSemi[relAt+1:]
	if hasPort && !strings.Contains(host, ".") && !strings.HasPrefix(beforeSemi, "[") &&
		!strings.EqualFold(host, "localhost") && !strings.HasPrefix(host, "eshutok") {
		if !hasKnownDBSemiParam(paramsBeforeAt) && strings.Contains(afterAt, ".") {
			return false
		}
	}
	return true
}

func hasKnownDBSemiParam(params string) bool {
	for _, kv := range strings.Split(params, ";") {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "databasename", "database", "encrypt", "trustservercertificate",
			"integratedsecurity", "applicationname", "truststore", "keystore":
			return true
		}
	}
	return false
}

func stripAuthorityUserinfo(raw string) (string, bool) {
	authStart := authorityStartIndex(raw)
	if authStart < 0 || authStart >= len(raw) {
		return raw, true
	}

	afterAuth := raw[authStart:]
	scopeEnd := len(afterAuth)
	if qIdx := strings.IndexAny(afterAuth, "?#"); qIdx >= 0 {
		beforeQ := afterAuth[:qIdx]
		if atIdx := findUserinfoAtAfterQuery(afterAuth, qIdx); atIdx >= 0 {
			scopeEnd = atIdx + 1
		} else if strings.Contains(beforeQ, "@") || strings.ContainsAny(beforeQ, "/;") {
			scopeEnd = qIdx
		} else if lastAt := strings.LastIndexByte(afterAuth, '@'); lastAt > qIdx {
			// Check whether '?'/'#' was inside a password before '@host' (e.g. //u:p?1@host/db).
			if strings.Contains(afterAuth[qIdx:lastAt], "=") {
				scopeEnd = qIdx
			}
		} else {
			scopeEnd = qIdx
		}
	}

	if atIdx := strings.LastIndexByte(afterAuth[:scopeEnd], '@'); atIdx >= 0 {
		raw = raw[:authStart] + afterAuth[atIdx+1:]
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

func findUserinfoAtAfterQuery(afterAuth string, qIdx int) int {
	for i := len(afterAuth) - 1; i > qIdx; i-- {
		if afterAuth[i] != '@' {
			continue
		}
		tail := afterAuth[i+1:]
		if looksLikeHostTarget(tail) {
			return i
		}
		if afterAuth[qIdx] == '#' && !strings.Contains(afterAuth[:qIdx], "/") && isValidAuthorityHost(tail) {
			return i
		}
	}
	return -1
}

func looksLikeHostTarget(tail string) bool {
	if tail == "" {
		return false
	}
	if cut := strings.IndexAny(tail, "?#;"); cut >= 0 {
		tail = tail[:cut]
	}
	hostPort := tail
	hasSlash := false
	if slash := strings.IndexByte(tail, '/'); slash >= 0 {
		hostPort = tail[:slash]
		hasSlash = true
	}
	if hostPort == "" || strings.ContainsAny(hostPort, "=&@ \t\r\n") {
		return false
	}
	if first, _, hasComma := strings.Cut(hostPort, ","); hasComma {
		hostPort = first
	}
	if isHostValidPort(hostPort) {
		return true
	}
	if hasSlash {
		return isValidAuthorityHost(hostPort)
	}
	return false
}

func splitHostPortValue(hostPort string) (string, string) {
	if strings.HasPrefix(hostPort, "[") {
		if endBracket := strings.IndexByte(hostPort, ']'); endBracket > 0 {
			host := hostPort[1:endBracket]
			rest := hostPort[endBracket+1:]
			if strings.HasPrefix(rest, ":") {
				return host, rest[1:]
			}
			return host, ""
		}
	}
	if colon := strings.LastIndexByte(hostPort, ':'); colon >= 0 {
		return hostPort[:colon], hostPort[colon+1:]
	}
	return hostPort, ""
}

func isValidAuthorityHost(host string) bool {
	if host == "" || strings.ContainsAny(host, "_/?#=&@; \t\r\n") {
		return false
	}
	return true
}

func isValidPortString(port string) bool {
	p, err := strconv.Atoi(port)
	return err == nil && p >= 1 && p <= 65535
}

func isHostValidPort(hostPort string) bool {
	host, port := splitHostPortValue(hostPort)
	if !isValidAuthorityHost(host) || port == "" {
		return false
	}
	return isValidPortString(port)
}

func maskPlaceholders(input string) (string, map[string]string) {
	tokens := map[string]string{}
	idx := 0
	var b strings.Builder
	b.Grow(len(input))
	for i := 0; i < len(input); {
		if i+1 < len(input) && input[i] == '$' && input[i+1] == '{' {
			spans := findPlaceholderSpans(input[i:])
			if len(spans) > 0 && spans[0].start == 0 {
				if !spans[0].closed {
					// Fail closed on unclosed ${... spans in URLs.
					break
				}
				key := placeholderKey(idx)
				idx++
				tokens[key] = input[i : i+spans[0].end]
				b.WriteString(key)
				i += spans[0].end
				continue
			}
		}
		if loc := jinjaMaskTokenRE.FindStringIndex(input[i:]); len(loc) == 2 && loc[0] == 0 {
			key := placeholderKey(idx)
			idx++
			tokens[key] = input[i : i+loc[1]]
			b.WriteString(key)
			i += loc[1]
			continue
		}
		if loc := eshuMaskTokenRE.FindStringIndex(input[i:]); len(loc) == 2 && loc[0] == 0 {
			key := placeholderKey(idx)
			idx++
			tokens[key] = input[i : i+loc[1]]
			b.WriteString(key)
			i += loc[1]
			continue
		}
		b.WriteByte(input[i])
		i++
	}
	return b.String(), tokens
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
