// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"regexp"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
	testlogging "github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

var plainTextLogPrefix = regexp.MustCompile(`^\d{4}/\d{2}/\d{2} `)

// TestNewCanonicalLoggerBindsSlogDefault proves collector-component-extension
// startup binds slog.Default to the canonical JSON logger, so package-level
// slog calls and slog.Default fallbacks emit canonical records instead of
// Go's plain-text handler output (#13579).
func TestNewCanonicalLoggerBindsSlogDefault(t *testing.T) {
	buf := testlogging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler {
		return slog.NewJSONHandler(w, nil)
	})

	bootstrap, err := telemetry.NewBootstrap(serviceName)
	if err != nil {
		t.Fatalf("NewBootstrap() error = %v, want nil", err)
	}
	logger := newCanonicalLogger(bootstrap, buf)

	if slog.Default() != logger {
		t.Fatal("slog.Default() != canonical logger after startup binding")
	}
	if _, ok := slog.Default().Handler().(*telemetry.TraceHandler); !ok {
		t.Fatalf("slog.Default() handler = %T, want *telemetry.TraceHandler", slog.Default().Handler())
	}

	slog.InfoContext(context.Background(), "startup binding probe")

	line := lastLogLine(t, buf.String())
	if plainTextLogPrefix.MatchString(line) {
		t.Fatalf("log line has plain-text date prefix: %q", line)
	}
	var entry map[string]any
	if err := json.Unmarshal([]byte(line), &entry); err != nil {
		t.Fatalf("log line is not valid JSON: %v: %q", err, line)
	}
	for key, want := range map[string]any{
		"severity_text":     "INFO",
		"service_name":      "collector-component-extension",
		"service_namespace": "eshu",
		"component":         "collector-component-extension",
		"runtime_role":      "collector-component-extension",
		"message":           "startup binding probe",
	} {
		if got := entry[key]; got != want {
			t.Errorf("log entry[%q] = %v, want %v", key, got, want)
		}
	}
	if ts, _ := entry["timestamp"].(string); ts == "" {
		t.Errorf("log entry timestamp = %v, want non-empty string", entry["timestamp"])
	}
}

func lastLogLine(t *testing.T, output string) string {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(output), "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[len(lines)-1]) == "" {
		t.Fatalf("no log output captured: %q", output)
	}
	return strings.TrimSpace(lines[len(lines)-1])
}
