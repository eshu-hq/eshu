// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query"
	querysecurity "github.com/eshu-hq/eshu/go/internal/query/security"
)

// TestNewSecurityHandlerWiresPostureTimeoutFromEnv proves the local API hands
// ESHU_QUERY_SECURITY_POSTURE_TIMEOUT to the posture handler (#12852): unset
// uses the 15s default, a valid value overrides it, and an out-of-range value
// logs a WARN and falls back to the default. The subtests use t.Setenv, so
// they do not run in parallel.
func TestNewSecurityHandlerWiresPostureTimeoutFromEnv(t *testing.T) {
	cases := []struct {
		name     string
		value    string
		want     time.Duration
		wantWarn bool
	}{
		{name: "unset uses default", want: querysecurity.DefaultPostureTimeout},
		{name: "custom override", value: "7s", want: 7 * time.Second},
		{name: "out of range falls back", value: "90s", want: querysecurity.DefaultPostureTimeout, wantWarn: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(querysecurity.PostureTimeoutEnv, tc.value)
			var logBuf bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logBuf, nil))

			handler := newSecurityHandler(nil, onlineProbeGraph{}, nil, nil, query.ProfileLocalAuthoritative, nil, logger)
			if handler == nil {
				t.Fatal("newSecurityHandler returned nil")
			}
			if handler.PostureTimeout != tc.want {
				t.Fatalf("PostureTimeout = %s, want %s", handler.PostureTimeout, tc.want)
			}
			logged := logBuf.String()
			gotWarn := strings.Contains(logged, `"level":"WARN"`) && strings.Contains(logged, querysecurity.PostureTimeoutEnv)
			if gotWarn != tc.wantWarn {
				t.Fatalf("WARN naming %s logged = %v, want %v; log=%s", querysecurity.PostureTimeoutEnv, gotWarn, tc.wantWarn, logged)
			}
		})
	}
}
