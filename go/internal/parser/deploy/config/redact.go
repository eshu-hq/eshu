// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package config

import (
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/eshu-hq/eshu/go/internal/secret/detect"
)

const maxSanitizedFieldBytes = 512

var (
	jasyptRE      = regexp.MustCompile(`(?i)\bENC\s*\([^)]*\)`)
	ansibleVault  = regexp.MustCompile(`(?i)(?:\$ANSIBLE_VAULT;|!vault\b)`)
	upperEnvVarRE = regexp.MustCompile(`^[A-Z][A-Z0-9_]{1,127}$`)
	jinjaTokenRE  = regexp.MustCompile(`\{\{\s*([A-Za-z0-9_.-]+)\s*\}\}`)
	eshuRefRE     = regexp.MustCompile(`__ESHU_REF_(vault|ssm|env)__([A-Za-z0-9_./:#-]+)~__`)
	inlineCredRE  = regexp.MustCompile(`(?i)(?:^|[?;&\s#])(?:password|passwd|pwd|pw|pass|passphrase|secret|secrets|token|tokens|apikey|api_key|credential|credentials|creds|private_key|privatekey|client_secret|clientsecret|signing_key|signingkey|access_key|accesskey|secret_key|secretkey|auth_token|authtoken|master_key|encryption_key|keystore_pass|truststore_pass|bearer)\s*=`)
)

type secretRefSpec struct {
	provider string
	keyName  string
	refPath  string
}

func sanitizeField(val string) string {
	trimmed := strings.TrimSpace(val)
	trimmed = stripPlaceholderDefaults(trimmed)
	if trimmed == "" || len(trimmed) > maxSanitizedFieldBytes {
		return ""
	}
	if strings.ContainsAny(trimmed, "\x00\r\n") {
		return ""
	}
	if strings.Contains(trimmed, "__ESHU_REF_") || strings.Contains(trimmed, "__ESHU_REDACTED__") {
		return ""
	}
	if hasResidualTemplateSyntax(trimmed) || hasSecretToken(trimmed) {
		return ""
	}
	return trimmed
}

func matchJasypt(s string) bool {
	return strings.IndexByte(s, '(') >= 0 && strings.IndexByte(s, ')') >= 0 && jasyptRE.MatchString(s)
}

func matchAnsibleVault(s string) bool {
	return (strings.IndexByte(s, '$') >= 0 || strings.IndexByte(s, '!') >= 0) && ansibleVault.MatchString(s)
}

func hasSecretToken(val string) bool {
	if val == "" {
		return false
	}
	if matchJasypt(val) || matchAnsibleVault(val) {
		return true
	}
	if strings.IndexByte(val, '=') >= 0 && (inlineCredRE.MatchString(val) || hasInlineCredentialParam(val)) {
		return true
	}
	if containsUserinfoPassword(val) {
		return true
	}
	if strings.Contains(val, "-----BEGIN ") {
		return true
	}
	return mayMatchDetectSpans(val) && len(detect.Spans(val)) > 0
}

func mayMatchDetectSpans(val string) bool {
	for i := 0; i < len(val); i++ {
		if c := val[i]; c >= 0x80 || c == ':' || c == '=' {
			return true
		}
	}
	if len(val) < 15 {
		return false
	}
	lower := strings.ToLower(val)
	return strings.Contains(lower, "akia") || strings.Contains(lower, "sk_live_") ||
		strings.Contains(lower, "xox") || strings.Contains(lower, "-----begin")
}

func hasInlineCredentialParam(val string) bool {
	for i := 0; i < len(val); i++ {
		if val[i] != '=' {
			continue
		}
		keyEnd := i
		for keyEnd > 0 && (val[keyEnd-1] == ' ' || val[keyEnd-1] == '\t') {
			keyEnd--
		}
		keyStart := keyEnd
		for keyStart > 0 {
			c := val[keyStart-1]
			isKeyChar := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') ||
				c == '_' || c == '-' || c == '.'
			if !isKeyChar {
				break
			}
			keyStart--
		}
		if keyStart == keyEnd {
			continue
		}
		if keyStart > 0 && !strings.ContainsRune("?;& \t\r\n#,", rune(val[keyStart-1])) {
			continue
		}
		if isSecretKeyName(val[keyStart:keyEnd]) {
			return true
		}
	}
	return false
}

func containsUserinfoPassword(val string) bool {
	if schemeIdx := strings.Index(val, "://"); schemeIdx >= 0 {
		scheme := strings.ToLower(val[:schemeIdx])
		rest := val[schemeIdx+3:]
		if qIdx := strings.IndexAny(rest, "?#"); qIdx >= 0 {
			if lastAt := strings.LastIndexByte(rest, '@'); lastAt > qIdx {
				return true
			}
			rest = rest[:qIdx]
		}
		if atIdx := strings.LastIndexByte(rest, '@'); atIdx >= 0 {
			return strings.Contains(rest[:atIdx], ":")
		}
		if scheme == "vault" && hasNonPortColonInAuthority(rest) {
			return true
		}
		return false
	}

	// Detect schemeless or Oracle credentials (user/pass@..., user:pass@..., or TNS @(DESCRIPTION=...)).
	atIdx := strings.LastIndexByte(val, '@')
	if atIdx <= 0 || atIdx+1 >= len(val) {
		return false
	}
	beforeAt := val[:atIdx]
	afterAt := strings.TrimSpace(val[atIdx+1:])
	if afterAt == "" {
		return false
	}
	if !strings.Contains(afterAt, "(") && strings.ContainsAny(afterAt, " \t\r\n") {
		return false
	}
	credPart := stripJDBCCredentialPrefix(beforeAt)
	if credPart == "" {
		return false
	}
	if slash := strings.IndexByte(credPart, '/'); slash > 0 && slash+1 < len(credPart) {
		return true
	}
	if colon := strings.IndexByte(credPart, ':'); colon > 0 && colon+1 < len(credPart) {
		return true
	}
	return false
}

func stripJDBCCredentialPrefix(beforeAt string) string {
	if !strings.HasPrefix(strings.ToLower(beforeAt), "jdbc:") {
		return beforeAt
	}
	rest := beforeAt[len("jdbc:"):]
	driverEnd := strings.IndexByte(rest, ':')
	if driverEnd <= 0 {
		return beforeAt
	}
	afterDriver := rest[driverEnd+1:]
	if subEnd := strings.IndexByte(afterDriver, ':'); subEnd >= 0 {
		switch strings.ToLower(afterDriver[:subEnd]) {
		case "thin", "oci", "oci8", "kprb":
			return afterDriver[subEnd+1:]
		}
	}
	return afterDriver
}

func isSecretKeyName(key string) bool {
	if key == "" {
		return false
	}
	tokens := splitIdentifierTokens(key)
	for _, tok := range tokens {
		switch tok {
		case "password", "passwd", "pwd", "pw", "pass", "passphrase", "secret", "secrets",
			"token", "tokens", "apikey", "credential", "credentials", "creds",
			"privatekey", "clientsecret", "signingkey", "accesskey", "secretkey",
			"authtoken", "bearer", "keystore", "truststore", "encryption", "shutdown":
			return true
		}
	}
	for i := 0; i+1 < len(tokens); i++ {
		pair := tokens[i] + "_" + tokens[i+1]
		switch pair {
		case "api_key", "private_key", "client_secret", "signing_key", "access_key",
			"secret_key", "auth_token", "master_key", "encryption_key",
			"keystore_pass", "truststore_pass":
			return true
		}
	}
	return false
}

func splitIdentifierTokens(key string) []string {
	var tokens []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			tokens = append(tokens, strings.ToLower(cur.String()))
			cur.Reset()
		}
	}
	var prevLower bool
	for _, r := range key {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			flush()
			prevLower = false
			continue
		}
		if unicode.IsUpper(r) && prevLower {
			flush()
		}
		cur.WriteRune(unicode.ToLower(r))
		prevLower = unicode.IsLower(r) || unicode.IsDigit(r)
	}
	flush()
	return tokens
}

// inspectValue classifies a config value (after optional Jinja preprocessing) as
// either safe structural text or a secret reference / redacted literal secret.
func inspectValue(configKey, rawValue string, sourceFormat string) (refs []secretRefSpec, isSecret bool) {
	trimmed := strings.TrimSpace(rawValue)
	if trimmed == "" {
		return nil, false
	}

	secretKey := isSecretKeyName(configKey)

	if matchAnsibleVault(trimmed) {
		return []secretRefSpec{{
			provider: ProviderAnsibleVault,
			keyName:  fallbackKeyName(configKey, "ansible_vault"),
		}}, true
	}

	if matchJasypt(trimmed) {
		return []secretRefSpec{{
			provider: ProviderJasypt,
			keyName:  fallbackKeyName(configKey, "jasypt"),
		}}, true
	}

	if strings.Contains(trimmed, "__ESHU_REF_") {
		if matches := eshuRefRE.FindAllStringSubmatch(trimmed, -1); len(matches) > 0 {
			for _, m := range matches {
				provider := m[1]
				target := m[2]
				refs = append(refs, secretRefSpec{
					provider: provider,
					keyName:  extractLeafKey(target, configKey),
					refPath:  target,
				})
			}
			return refs, true
		}
	}

	if hasResidualTemplateSyntax(trimmed) {
		return nil, true
	}

	if vaultRef, ok := parseVaultURI(trimmed, configKey); ok {
		return []secretRefSpec{vaultRef}, true
	}

	if ssmRef, ok := parseSSMURI(trimmed, configKey); ok {
		return []secretRefSpec{ssmRef}, true
	}

	if spans := findPlaceholderSpans(trimmed); len(spans) > 0 {
		var anySecretRef bool
		for _, span := range spans {
			if !span.closed {
				return nil, true
			}
			inside := trimmed[span.start+2 : span.end-1]
			if ref, ok := classifyPlaceholder(inside, configKey, secretKey); ok {
				refs = append(refs, ref)
				anySecretRef = true
			}
		}
		if anySecretRef || secretKey {
			return refs, true
		}
	}

	if strings.Contains(trimmed, "{{") {
		if matches := jinjaTokenRE.FindAllStringSubmatch(trimmed, -1); len(matches) > 0 {
			var anySecretRef bool
			for _, m := range matches {
				ident := m[1]
				if ref, ok := classifyJinjaIdent(ident, configKey, secretKey, sourceFormat); ok {
					refs = append(refs, ref)
					anySecretRef = true
				}
			}
			if anySecretRef || secretKey {
				return refs, true
			}
		}
	}

	if strings.Contains(trimmed, "__ESHU_REF_") || strings.Contains(trimmed, "__ESHU_REDACTED__") {
		if secretKey {
			return []secretRefSpec{{
				provider: ProviderPlaceholder,
				keyName:  fallbackKeyName(configKey, "placeholder"),
			}}, true
		}
		return nil, true
	}

	if secretKey || hasSecretToken(trimmed) {
		return nil, true
	}
	return nil, false
}

func parseVaultURI(val, configKey string) (secretRefSpec, bool) {
	lower := strings.ToLower(val)
	var afterScheme string
	switch {
	case strings.HasPrefix(lower, "vault://"):
		afterScheme = val[len("vault://"):]
	case strings.HasPrefix(lower, "vault:"):
		afterScheme = val[len("vault:"):]
	default:
		return secretRefSpec{}, false
	}
	if qIdx := strings.IndexAny(afterScheme, "?;"); qIdx >= 0 {
		if strings.LastIndexByte(afterScheme, '@') > qIdx {
			return secretRefSpec{}, false
		}
		afterScheme = afterScheme[:qIdx]
	}
	hadAt := false
	if atIdx := strings.LastIndexByte(afterScheme, '@'); atIdx >= 0 {
		afterScheme = afterScheme[atIdx+1:]
		hadAt = true
	}
	clean := strings.TrimSpace(afterScheme)
	clean = stripPlaceholderDefaults(clean)
	if clean == "" || strings.ContainsAny(clean, "=@,\"' \t\n\r") || (!hadAt && hasNonPortColonInAuthority(clean)) {
		return secretRefSpec{}, false
	}
	sanitized := sanitizeField(clean)
	if sanitized == "" {
		return secretRefSpec{}, false
	}
	return secretRefSpec{
		provider: ProviderVault,
		keyName:  extractLeafKey(sanitized, configKey),
		refPath:  sanitized,
	}, true
}

func hasNonPortColonInAuthority(clean string) bool {
	auth := clean
	if idx := strings.IndexAny(auth, "/#"); idx >= 0 {
		auth = auth[:idx]
	}
	if auth == "" {
		return false
	}
	if strings.HasPrefix(auth, "[") {
		end := strings.IndexByte(auth, ']')
		if end < 0 {
			return true
		}
		rest := auth[end+1:]
		if rest == "" {
			return false
		}
		if !strings.HasPrefix(rest, ":") {
			return true
		}
		p, err := strconv.Atoi(rest[1:])
		return err != nil || p < 1 || p > 65535
	}
	colon := strings.IndexByte(auth, ':')
	if colon < 0 {
		return false
	}
	portStr := auth[colon+1:]
	if strings.Contains(portStr, ":") {
		return true
	}
	p, err := strconv.Atoi(portStr)
	return err != nil || p < 1 || p > 65535
}

func parseSSMURI(val, configKey string) (secretRefSpec, bool) {
	lower := strings.ToLower(val)
	var clean string
	allowColon := false
	switch {
	case strings.HasPrefix(lower, "ssm://"):
		clean = strings.TrimPrefix(val[len("ssm://"):], "//")
	case strings.HasPrefix(lower, "ssm:"):
		clean = val[len("ssm:"):]
	case strings.HasPrefix(lower, "arn:aws:ssm:"):
		clean = val
		allowColon = true
	default:
		return secretRefSpec{}, false
	}
	if strings.Contains(clean, "@") {
		return secretRefSpec{}, false
	}
	if idx := strings.IndexAny(clean, "?;"); idx >= 0 {
		clean = clean[:idx]
	}
	clean = stripPlaceholderDefaults(clean)
	if clean == "" || strings.ContainsAny(clean, "=@,\"' \t\n\r") || (!allowColon && strings.Contains(clean, ":")) {
		return secretRefSpec{}, false
	}
	sanitized := sanitizeField(clean)
	if sanitized == "" {
		return secretRefSpec{}, false
	}
	return secretRefSpec{
		provider: ProviderSSM,
		keyName:  extractLeafKey(sanitized, configKey),
		refPath:  sanitized,
	}, true
}

func classifyJinjaIdent(ident, configKey string, secretKey bool, _ string) (secretRefSpec, bool) {
	if ident == "" {
		return secretRefSpec{}, false
	}
	if !secretKey && !isSecretKeyName(ident) {
		return secretRefSpec{}, false
	}
	return secretRefSpec{
		provider: ProviderPlaceholder,
		keyName:  ident,
		refPath:  ident,
	}, true
}

func fallbackKeyName(configKey, fallback string) string {
	if clean := sanitizeField(configKey); clean != "" {
		if dot := strings.LastIndexByte(clean, '.'); dot >= 0 && dot+1 < len(clean) {
			return clean[dot+1:]
		}
		return clean
	}
	return fallback
}

func extractLeafKey(target, configKey string) string {
	if hash := strings.LastIndexByte(target, '#'); hash >= 0 && hash+1 < len(target) {
		if clean := sanitizeField(target[hash+1:]); clean != "" {
			return clean
		}
	}
	if colon := strings.LastIndexByte(target, ':'); colon >= 0 && colon+1 < len(target) {
		tail := target[colon+1:]
		if !strings.Contains(tail, "/") {
			if clean := sanitizeField(tail); clean != "" {
				return clean
			}
		}
	}
	base := path.Base(strings.TrimRight(target, "/"))
	if base != "" && base != "." && base != "/" {
		if clean := sanitizeField(base); clean != "" {
			return clean
		}
	}
	return fallbackKeyName(configKey, "secret")
}
