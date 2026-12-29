// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gitsatellite

import (
	"fmt"
	"regexp"
	"strings"
	"sync"
	"unicode/utf8"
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

// stderrErrorDetailBytes is the SanitizeStderr budget for stderr embedded in
// returned errors.
const stderrErrorDetailBytes = 1024

// redactStderrText redacts PEM private keys, URL userinfo, bearer/basic
// credentials, provider tokens, and key=value secrets from s.
func redactStderrText(s string) string {
	s = stderrPEMPattern.ReplaceAllString(s, "<redacted-private-key>")
	s = stderrURLUserinfoPattern.ReplaceAllString(s, "${1}<redacted>@")
	s = stderrAuthHeaderPattern.ReplaceAllString(s, "${1} <redacted>")
	s = stderrKnownTokenPattern.ReplaceAllString(s, "<redacted>")
	return stderrKeyValuePattern.ReplaceAllString(s, "${1}${2}<redacted>")
}

// SanitizeStderr redacts the whole input first, then, when it exceeds maxLen,
// keeps about a third of maxLen from the head and the rest from the tail
// joined by a "… [N bytes truncated] …" marker, cut on rune boundaries. The
// tail is kept larger because the failing line is usually last. Redacting
// before cutting means a secret straddling the cut cannot leak a fragment.
func SanitizeStderr(raw string, maxLen int) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = redactStderrText(s)
	if len(s) <= maxLen {
		return s
	}
	if maxLen < 0 {
		maxLen = 0
	}
	headEnd := maxLen / 3
	for headEnd > 0 && !utf8.RuneStart(s[headEnd]) {
		headEnd--
	}
	tailStart := len(s) - (maxLen - headEnd)
	for tailStart < len(s) && !utf8.RuneStart(s[tailStart]) {
		tailStart++
	}
	dropped := tailStart - headEnd
	return fmt.Sprintf("%s… [%d bytes truncated] …%s", s[:headEnd], dropped, s[tailStart:])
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
