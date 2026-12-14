// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graphmodel

import (
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"strings"
)

// SanitizeURL is the Jira collector's URL sanitizer, ported byte for byte so
// a fingerprint computed here equals the collector's url_fingerprint: it
// drops userinfo, every query parameter, the fragment, and matrix/path
// parameters (";..."). A value that is not an absolute URL sanitizes to "".
func SanitizeURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return ""
	}
	parsed.User = nil
	parsed.RawQuery = ""
	parsed.ForceQuery = false
	parsed.Fragment = ""
	parsed.RawFragment = ""
	if strings.Contains(parsed.Path, ";") {
		segments := strings.Split(parsed.Path, "/")
		for i, seg := range segments {
			if idx := strings.IndexByte(seg, ';'); idx >= 0 {
				segments[i] = seg[:idx]
			}
		}
		parsed.Path = strings.Join(segments, "/")
		parsed.RawPath = ""
	}
	return parsed.String()
}

// URLFingerprint is the collector's url_fingerprint of an already sanitized
// URL: "sha256:" + hex(sha256(trimmed)), or "" for a blank value.
func URLFingerprint(sanitized string) string {
	trimmed := strings.TrimSpace(sanitized)
	if trimmed == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(trimmed))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// TrackingFingerprint is the fingerprint the TRACKED_BY bridge joins on for
// one work item external link (#12263 Fork 3): the fingerprint of
// SanitizeURL(sanitizedURL) when the link carries a sanitized URL, else the
// collector's reported url_fingerprint when it has the "sha256:" form, else
// "". No other link field (title, application name, free text) is read.
func TrackingFingerprint(sanitizedURL, reportedFingerprint string) string {
	if strings.TrimSpace(sanitizedURL) != "" {
		return URLFingerprint(SanitizeURL(sanitizedURL))
	}
	reported := strings.TrimSpace(reportedFingerprint)
	if strings.HasPrefix(reported, "sha256:") && len(reported) == len("sha256:")+sha256.Size*2 {
		return reported
	}
	return ""
}

// IncidentFingerprint is the fingerprint of an Incident's sanitized URL
// under the same sanitizer, so it compares equal to a work item link that
// names the same incident page.
func IncidentFingerprint(incidentURL string) string {
	return URLFingerprint(SanitizeURL(incidentURL))
}
