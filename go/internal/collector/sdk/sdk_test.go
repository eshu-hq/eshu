// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package sdk

import (
	"net/http"
	"testing"
	"time"
)

func TestParseBaseURLValidatesURLs(t *testing.T) {
	t.Parallel()

	parsed, err := ParseBaseURL("gitlab", " https://gitlab.example.test/api/v4/ ")
	if err != nil {
		t.Fatalf("ParseBaseURL() error = %v, want nil", err)
	}
	if got, want := parsed.String(), "https://gitlab.example.test/api/v4"; got != want {
		t.Fatalf("ParseBaseURL() = %q, want %q", got, want)
	}

	for _, tc := range []struct {
		name string
		raw  string
	}{
		{name: "credentials", raw: "https://user:pass@grafana.example.test"},
		{name: "missing scheme and host", raw: "gitlab.example.test/api"},
		{name: "invalid url", raw: "://bad"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if _, err := ParseBaseURL("grafana", tc.raw); err == nil {
				t.Fatalf("ParseBaseURL(%q) error = nil, want rejection", tc.raw)
			}
		})
	}
}

func TestDefaultHTTPClientAppliesTimeout(t *testing.T) {
	t.Parallel()

	if got := DefaultHTTPClient(0).Timeout; got != defaultHTTPTimeout {
		t.Fatalf("DefaultHTTPClient(0).Timeout = %s, want %s", got, defaultHTTPTimeout)
	}
	if got := DefaultHTTPClient(12 * time.Second).Timeout; got != 12*time.Second {
		t.Fatalf("DefaultHTTPClient(12s).Timeout = %s, want 12s", got)
	}
}

func TestParseRetryAfterHandlesSecondsAndHTTPDate(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 12, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name string
		raw  string
		now  time.Time
		want time.Duration
	}{
		{name: "empty", raw: "   ", now: now, want: 0},
		{name: "seconds", raw: "7", now: now, want: 7 * time.Second},
		{name: "http date", raw: now.Add(3 * time.Second).Format(http.TimeFormat), now: now, want: 3 * time.Second},
		{name: "past date", raw: now.Add(-time.Second).Format(http.TimeFormat), now: now, want: 0},
		{name: "invalid", raw: "not-a-date", now: now, want: 0},
		{name: "zero now", raw: "not-a-date", now: time.Time{}, want: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := ParseRetryAfter(tt.raw, tt.now); got != tt.want {
				t.Fatalf("ParseRetryAfter(%q) = %s, want %s", tt.raw, got, tt.want)
			}
		})
	}
}
