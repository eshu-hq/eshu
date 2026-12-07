// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package config

import (
	"path"
	"regexp"
	"strings"
	"unicode"

	"github.com/eshu-hq/eshu/go/internal/secret/detect"
)

const maxSanitizedFieldBytes = 512

var (
	jasyptRE      = regexp.MustCompile(`(?i)\bENC\s*\([^)]*\)`)
	ansibleVault  = regexp.MustCompile(`(?i)(?:\$ANSIBLE_VAULT;|!vault\b)`)
	propRefRE     = regexp.MustCompile(`\$\{([^}]+)\}`)
	upperEnvVarRE = regexp.MustCompile(`^[A-Z][A-Z0-9_]{1,127}$`)
	jinjaTokenRE  = regexp.MustCompile(`\{\{\s*([A-Za-z0-9_.-]+)\s*\}\}`)
	eshuRefRE     = regexp.MustCompile(`__ESHU_REF_(vault|ssm|env)__([A-Za-z0-9_./:#-]+)__`)
	inlineCredRE  = regexp.MustCompile(`(?i)(?:^|[?;&\s])(?:password|passwd|pwd|pass|secret|token|apikey|api_key|credential|private_key)=`)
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
	if hasSecretToken(trimmed) {
		return ""
	}
	return trimmed
}

func hasSecretToken(val string) bool {
	if val == "" {
		return false
	}
	if jasyptRE.MatchString(val) || ansibleVault.MatchString(val) || inlineCredRE.MatchString(val) {
		return true
	}
	if containsUserinfoPassword(val) {
		return true
	}
	if strings.Contains(val, "-----BEGIN ") {
		return true
	}
	return len(detect.Spans(val)) > 0
}

func containsUserinfoPassword(val string) bool {
	schemeIdx := strings.Index(val, "://")
	if schemeIdx < 0 {
		return false
	}
	rest := val[schemeIdx+3:]
	slashIdx := strings.IndexAny(rest, "/?;")
	if slashIdx >= 0 {
		rest = rest[:slashIdx]
	}
	atIdx := strings.IndexByte(rest, '@')
	if atIdx < 0 {
		return false
	}
	return strings.Contains(rest[:atIdx], ":")
}

func isSecretKeyName(key string) bool {
	if key == "" {
		return false
	}
	tokens := splitIdentifierTokens(key)
	for _, tok := range tokens {
		switch tok {
		case "password", "passwd", "pwd", "pass", "passphrase", "secret", "secrets",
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

	if ansibleVault.MatchString(trimmed) {
		return []secretRefSpec{{
			provider: ProviderAnsibleVault,
			keyName:  fallbackKeyName(configKey, "ansible_vault"),
		}}, true
	}

	if jasyptRE.MatchString(trimmed) {
		return []secretRefSpec{{
			provider: ProviderJasypt,
			keyName:  fallbackKeyName(configKey, "jasypt"),
		}}, true
	}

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

	if vaultRef, ok := parseVaultURI(trimmed, configKey); ok {
		return []secretRefSpec{vaultRef}, true
	}

	if ssmRef, ok := parseSSMURI(trimmed, configKey); ok {
		return []secretRefSpec{ssmRef}, true
	}

	if matches := propRefRE.FindAllStringSubmatch(trimmed, -1); len(matches) > 0 {
		var anySecretRef bool
		for _, m := range matches {
			if ref, ok := classifyPlaceholder(m[1], configKey, secretKey); ok {
				refs = append(refs, ref)
				anySecretRef = true
			}
		}
		if anySecretRef || secretKey {
			return refs, true
		}
	}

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

	if strings.Contains(trimmed, "__ESHU_REDACTED__") {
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
	if idx := strings.IndexByte(afterScheme, '?'); idx >= 0 {
		afterScheme = afterScheme[:idx]
	}
	if atIdx := strings.LastIndexByte(afterScheme, '@'); atIdx >= 0 {
		afterScheme = afterScheme[atIdx+1:]
	}
	clean := strings.TrimSpace(afterScheme)
	if strings.Contains(clean, "@") {
		return secretRefSpec{}, false
	}
	clean = stripPlaceholderDefaults(clean)
	return secretRefSpec{
		provider: ProviderVault,
		keyName:  extractLeafKey(clean, configKey),
		refPath:  sanitizeField(clean),
	}, true
}

func parseSSMURI(val, configKey string) (secretRefSpec, bool) {
	lower := strings.ToLower(val)
	switch {
	case strings.HasPrefix(lower, "ssm://"):
		clean := strings.TrimPrefix(val[len("ssm://"):], "//")
		if idx := strings.IndexAny(clean, "?, \t"); idx >= 0 {
			clean = clean[:idx]
		}
		clean = stripPlaceholderDefaults(clean)
		return secretRefSpec{
			provider: ProviderSSM,
			keyName:  extractLeafKey(clean, configKey),
			refPath:  sanitizeField(clean),
		}, true
	case strings.HasPrefix(lower, "ssm:"):
		clean := val[len("ssm:"):]
		if idx := strings.IndexAny(clean, "?, \t"); idx >= 0 {
			clean = clean[:idx]
		}
		clean = stripPlaceholderDefaults(clean)
		return secretRefSpec{
			provider: ProviderSSM,
			keyName:  extractLeafKey(clean, configKey),
			refPath:  sanitizeField(clean),
		}, true
	case strings.HasPrefix(lower, "arn:aws:ssm:"):
		clean := stripPlaceholderDefaults(val)
		return secretRefSpec{
			provider: ProviderSSM,
			keyName:  extractLeafKey(clean, configKey),
			refPath:  sanitizeField(clean),
		}, true
	default:
		return secretRefSpec{}, false
	}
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
