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
	jinjaMaskTokenRE = regexp.MustCompile(`^\{\{\s*[A-Za-z0-9_.-]+\s*\}\}`)
	eshuMaskTokenRE  = regexp.MustCompile(`^__ESHU_(?:REDACTED__|REF_(?:vault|ssm|env)__[A-Za-z0-9_./:#-]+~__)`)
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
		if hasResidualTemplateSyntax(rest) {
			return urlParts{}
		}
		return out
	}

	masked, tokens, ok := maskPlaceholders(rest)
	if !ok {
		return urlParts{}
	}
	masked, semiParams, semiOK := splitSemicolonAuthorityParams(out.driver, masked)
	if !semiOK {
		return urlParts{}
	}
	var authOK bool
	masked, authOK = stripAuthorityUserinfo(masked)
	if !authOK {
		return urlParts{}
	}
	if !isSemicolonParamDriver(out.driver) {
		if authStart := authorityStartIndex(masked); authStart >= 0 && authStart < len(masked) {
			auth := masked[authStart:]
			if endIdx := strings.IndexAny(auth, "/?#"); endIdx >= 0 {
				auth = auth[:endIdx]
			}
			if strings.Contains(auth, ";") {
				return urlParts{}
			}
		}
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
		return urlParts{}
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
	masked, tokens, ok := maskPlaceholders(rest)
	if !ok {
		return urlParts{}
	}
	if qIdx := strings.IndexAny(masked, "?#"); qIdx >= 0 && strings.LastIndexByte(masked, '@') > qIdx {
		return urlParts{}
	}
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
	return urlParts{}
}

func parseH2Rest(out urlParts, rest string) urlParts {
	if strings.HasPrefix(strings.ToLower(rest), "mem:") || strings.HasPrefix(strings.ToLower(rest), "file:") {
		masked, tokens, ok := maskPlaceholders(rest)
		if !ok {
			return urlParts{}
		}
		name := masked[strings.IndexByte(masked, ':')+1:]
		if cutIdx := strings.IndexAny(name, ";?#"); cutIdx >= 0 {
			name = name[:cutIdx]
		}
		out.schema = cleanURLComponent(unmaskPlaceholders(name, tokens))
		return out
	}
	if idx := strings.Index(rest, "://"); idx >= 0 {
		sub := parseConnectionURL(rest)
		if sub == (urlParts{}) {
			return urlParts{}
		}
		if sub.driver == "" {
			sub.driver = out.driver
		}
		return sub
	}
	return urlParts{}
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

func splitSemicolonAuthorityParams(driver, raw string) (string, string, bool) {
	authStart := authorityStartIndex(raw)
	if authStart < 0 || authStart >= len(raw) {
		return raw, "", true
	}
	afterAuth := raw[authStart:]
	if !isSemicolonParamDriver(driver) {
		auth := afterAuth
		if endIdx := strings.IndexAny(auth, "/?#"); endIdx >= 0 {
			auth = auth[:endIdx]
		}
		if strings.Contains(auth, ";") && !strings.Contains(afterAuth, "@") {
			return "", "", false
		}
		return raw, "", true
	}
	semiIdx := strings.IndexByte(afterAuth, ';')
	if semiIdx < 0 {
		return raw, "", true
	}
	beforeSemi := afterAuth[:semiIdx]
	afterSemi := afterAuth[semiIdx+1:]
	if strings.Contains(afterSemi, "@") {
		return "", "", false
	}
	if strings.Contains(beforeSemi, "@") {
		return raw, "", true
	}
	return raw[:authStart+semiIdx], afterSemi, true
}

func stripAuthorityUserinfo(raw string) (string, bool) {
	authStart := authorityStartIndex(raw)
	if authStart < 0 || authStart >= len(raw) {
		return raw, true
	}

	afterAuth := raw[authStart:]
	scopeEnd := len(afterAuth)
	if qIdx := strings.IndexAny(afterAuth, "?#"); qIdx >= 0 {
		if lastAt := strings.LastIndexByte(afterAuth, '@'); lastAt > qIdx {
			return "", false
		}
		scopeEnd = qIdx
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

func maskPlaceholders(input string) (string, map[string]string, bool) {
	if hasResidualTemplateSyntax(input) {
		return "", nil, false
	}
	tokens := map[string]string{}
	idx := 0
	var b strings.Builder
	b.Grow(len(input))
	for i := 0; i < len(input); {
		if i+1 < len(input) && input[i] == '$' && input[i+1] == '{' {
			end, closed := scanPlaceholderSpanEnd(input, i)
			if !closed {
				return "", nil, false
			}
			key := placeholderKey(idx)
			idx++
			tokens[key] = input[i:end]
			b.WriteString(key)
			i = end
			continue
		}
		if i+1 < len(input) && input[i] == '{' && input[i+1] == '{' {
			loc := jinjaMaskTokenRE.FindStringIndex(input[i:])
			if len(loc) != 2 || loc[0] != 0 {
				return "", nil, false
			}
			key := placeholderKey(idx)
			idx++
			tokens[key] = input[i : i+loc[1]]
			b.WriteString(key)
			i += loc[1]
			continue
		}
		if input[i] == '{' || input[i] == '}' {
			return "", nil, false
		}
		if strings.HasPrefix(input[i:], "__ESHU_") {
			loc := eshuMaskTokenRE.FindStringIndex(input[i:])
			if len(loc) != 2 || loc[0] != 0 {
				return "", nil, false
			}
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
	return b.String(), tokens, true
}

func unmaskPlaceholders(input string, tokens map[string]string) string {
	if len(tokens) == 0 || input == "" {
		return input
	}
	pairs := make([]string, 0, len(tokens)*2)
	for k, v := range tokens {
		pairs = append(pairs, k, v)
	}
	return strings.NewReplacer(pairs...).Replace(input)
}

func placeholderKey(idx int) string {
	return "eshutok" + strconv.Itoa(idx) + "z"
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
