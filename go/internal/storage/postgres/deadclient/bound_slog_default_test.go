// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package deadclient_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/deadclient"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	testlogging "github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

var deadClientLogPlainTextPrefix = regexp.MustCompile(`^\d{4}/\d{2}/\d{2} `)

// TestSessionLogNilLoggerUsesCanonicalSlogDefault proves the nil-logger
// fallback in Session.Log produces a canonical JSON record once startup
// has bound slog.Default to the canonical logger (#13579). The capture
// installs exactly that canonical handler as the default, mirroring the
// core binaries' startup binding.
func TestSessionLogNilLoggerUsesCanonicalSlogDefault(t *testing.T) {
	bootstrap, err := telemetry.NewBootstrap("reducer")
	if err != nil {
		t.Fatalf("NewBootstrap() error = %v, want nil", err)
	}
	buf := testlogging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler {
		return telemetry.NewLoggerWithWriter(bootstrap, "reducer", "reducer", w).Handler()
	})

	session := deadclient.Bound{Timeout: time.Minute}.Apply(&pgconn.Config{})
	session.Log(context.Background(), nil)

	line := strings.TrimSpace(buf.String())
	if line == "" {
		t.Fatal("no log output captured")
	}
	if deadClientLogPlainTextPrefix.MatchString(line) {
		t.Fatalf("log line has plain-text date prefix: %q", line)
	}
	var entry map[string]any
	if err := json.Unmarshal([]byte(line), &entry); err != nil {
		t.Fatalf("log line is not valid JSON: %v: %q", err, line)
	}
	for key, want := range map[string]any{
		"severity_text":     "INFO",
		"service_name":      "reducer",
		"service_namespace": "eshu",
		"message":           "postgres dead-client bound",
	} {
		if got := entry[key]; got != want {
			t.Errorf("log entry[%q] = %v, want %v", key, got, want)
		}
	}
	if ts, _ := entry["timestamp"].(string); ts == "" {
		t.Errorf("log entry timestamp = %v, want non-empty string", entry["timestamp"])
	}
}
