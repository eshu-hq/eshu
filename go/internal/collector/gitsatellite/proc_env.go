// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gitsatellite

import (
	"regexp"
	"strings"
	"sync"
)

var allowedExactChildEnvKeys = map[string]struct{}{
	"PATH":          {},
	"HOME":          {},
	"TMPDIR":        {},
	"TMP":           {},
	"TEMP":          {},
	"USER":          {},
	"LANG":          {},
	"TZ":            {},
	"SSL_CERT_FILE": {},
	"SSL_CERT_DIR":  {},
	"HTTP_PROXY":    {},
	"HTTPS_PROXY":   {},
	"NO_PROXY":      {},
	"http_proxy":    {},
	"https_proxy":   {},
	"no_proxy":      {},
	"GOPROXY":       {},
	"GOMODCACHE":    {},
	"GOCACHE":       {},
}

var allowedChildEnvPrefixes = []string{
	"LC_",
	"OTEL_",
	"ESHU_LOG_",
	"SCIP_",
	"ESHU_COLLECTOR_GIT_SATELLITE_",
}

var deniedTuningSecretSubstrings = []string{
	"_TOKEN",
	"_SECRET",
	"_KEY",
	"_PASSWORD",
	"_PASSWD",
	"_CREDENTIAL",
	"_AUTH",
	"_DSN",
}

// AllowedChildEnv filters parentEnv down to an explicit allowlist of safe
// operational variables for satellite subprocesses. Parent secrets (such as
// ESHU_GIT_TOKEN, GITHUB_TOKEN, GITLAB_TOKEN, ESHU_GITHUB_APP_*,
// ESHU_POSTGRES_*, ESHU_NEO4J_*, DATABASE_URL) are never forwarded.
//
// Always returns a non-nil slice so exec.Cmd.Env never falls back to inheriting
// the unfiltered parent process environment.
func AllowedChildEnv(parentEnv []string) []string {
	out := make([]string, 0, len(parentEnv))
	for _, entry := range parentEnv {
		key, _, ok := strings.Cut(entry, "=")
		if !ok || key == "" {
			continue
		}
		if isAllowedChildEnvKey(key) {
			out = append(out, entry)
		}
	}
	return out
}

func isAllowedChildEnvKey(key string) bool {
	if _, ok := allowedExactChildEnvKeys[key]; ok {
		return true
	}
	for _, prefix := range allowedChildEnvPrefixes {
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		if prefix == "ESHU_COLLECTOR_GIT_SATELLITE_" && containsSecretSuffix(key) {
			return false
		}
		return true
	}
	return false
}

func containsSecretSuffix(key string) bool {
	upper := strings.ToUpper(key)
	for _, sub := range deniedTuningSecretSubstrings {
		if strings.Contains(upper, sub) {
			return true
		}
	}
	return false
}

var (
	stderrURLUserinfoPattern = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://)([^\s/@]+)@`)
	stderrAuthHeaderPattern  = regexp.MustCompile(`(?i)\b(bearer|basic)\s+[^\s"';,]+`)
	stderrKnownTokenPattern  = regexp.MustCompile(`\b(?:ghp|gho|ghu|ghs|ghr|github_pat)_[A-Za-z0-9_]+\b|\b(?:glpat|gldt|glrt)-[A-Za-z0-9_-]+\b`)
	stderrKeyValuePattern    = regexp.MustCompile(`(?i)\b(token|password|passwd|secret|api_key|apikey)(=|\s*:\s*)([^\s"';,]+)`)
	stderrPEMPattern         = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----[\s\S]*?(?:-----END [A-Z0-9 ]*PRIVATE KEY-----|$)`)
)

// SanitizeStderr redacts URL userinfo, bearer/basic credentials, provider
// tokens, key=value secrets, and PEM private keys before embedding satellite
// stderr in returned errors.
func SanitizeStderr(raw string, maxLen int) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = stderrPEMPattern.ReplaceAllString(s, "<redacted-private-key>")
	s = stderrURLUserinfoPattern.ReplaceAllString(s, "${1}<redacted>@")
	s = stderrAuthHeaderPattern.ReplaceAllString(s, "${1} <redacted>")
	s = stderrKnownTokenPattern.ReplaceAllString(s, "<redacted>")
	s = stderrKeyValuePattern.ReplaceAllString(s, "${1}${2}<redacted>")
	return truncateString(s, maxLen)
}

type syncedError struct {
	mu  sync.Mutex
	err error
}

func (e *syncedError) Store(err error) {
	e.mu.Lock()
	e.err = err
	e.mu.Unlock()
}

func (e *syncedError) Load() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.err
}
