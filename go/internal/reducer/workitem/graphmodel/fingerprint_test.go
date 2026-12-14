// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graphmodel

import (
	"strings"
	"testing"
)

func TestSanitizeURLMatchesTheJiraCollector(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"https://user:pw@pd.example.com/incidents/P1?x=1#frag": "https://pd.example.com/incidents/P1",
		"  https://pd.example.com/a;jsessionid=9/b;v=1  ":      "https://pd.example.com/a/b",
		"not a url":                    "",
		"/relative/path":               "",
		"":                             "",
		"https://pd.example.com/x?":    "https://pd.example.com/x",
		"HTTPS://PD.example.com/Case/": "https://PD.example.com/Case/",
	}
	for in, want := range cases {
		if got := SanitizeURL(in); got != want {
			t.Errorf("SanitizeURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestTrackingFingerprintPrefersTheSanitizedURL(t *testing.T) {
	t.Parallel()
	fromURL := TrackingFingerprint("https://pd.example.com/incidents/P1?utm=1", "sha256:"+strings.Repeat("a", 64))
	if fromURL != IncidentFingerprint("https://pd.example.com/incidents/P1") {
		t.Fatalf("TrackingFingerprint(url) = %q, want the sanitized URL fingerprint", fromURL)
	}
	reported := "sha256:" + strings.Repeat("b", 64)
	if got := TrackingFingerprint("", reported); got != reported {
		t.Fatalf("TrackingFingerprint(\"\", reported) = %q, want %q", got, reported)
	}
	for _, bad := range []string{"", "sha256:short", "md5:" + strings.Repeat("c", 64), strings.Repeat("d", 71)} {
		if got := TrackingFingerprint("", bad); got != "" {
			t.Errorf("TrackingFingerprint(\"\", %q) = %q, want empty (fail closed)", bad, got)
		}
	}
	if got := IncidentFingerprint("not a url"); got != "" {
		t.Fatalf("IncidentFingerprint(invalid) = %q, want empty", got)
	}
}
