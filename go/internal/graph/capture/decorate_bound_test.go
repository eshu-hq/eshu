// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package capture

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
)

// captureTestGetenv builds the env lookup a capture-enabled shell sees:
// the recordings directory plus the pinned Neo4j backend.
func captureTestGetenv(dir string) func(string) string {
	return func(key string) string {
		switch key {
		case "ESHU_DIFFERENTIAL_CAPTURE_DIR":
			return dir
		case "ESHU_GRAPH_BACKEND":
			return "neo4j"
		}
		return ""
	}
}

// TestOpenLogsRecordingEnabled pins the no-silent-activation contract
// (#12106): opening a session logs a structured warning naming the
// recordings directory, the byte cap, and that statement text and bound
// parameters are being recorded, because a long-running API must never
// record those quietly.
func TestOpenLogsRecordingEnabled(t *testing.T) {
	t.Setenv("ESHU_DIFFERENTIAL_CAPTURE", "1")
	dir := t.TempDir()
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	session, err := OpenWithLogger(captureTestGetenv(dir), "drain-test", logger)
	if err != nil {
		t.Fatalf("OpenWithLogger() error = %v", err)
	}
	defer func() { _ = session.Close() }()
	out := logs.String()
	for _, want := range []string{
		"differential capture recording enabled",
		"bound parameters",
		dir,
		fmt.Sprint(DefaultMaxRecordingBytes),
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("startup log = %q, want it to name %q", out, want)
		}
	}
	if !strings.Contains(out, "WARN") {
		t.Fatalf("startup log = %q, want WARN level for parameter recording", out)
	}
}

// TestOpenDisabledLogsNothing pins the quiet half: with capture off,
// Open returns a nil session and writes no startup log.
func TestOpenDisabledLogsNothing(t *testing.T) {
	t.Setenv("ESHU_DIFFERENTIAL_CAPTURE", "")
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	session, err := OpenWithLogger(captureTestGetenv(t.TempDir()), "drain-test", logger)
	if err != nil {
		t.Fatalf("OpenWithLogger() error = %v", err)
	}
	if session != nil {
		t.Fatal("OpenWithLogger() session != nil, want nil when capture is off")
	}
	if logs.Len() != 0 {
		t.Fatalf("startup log = %q, want silence when capture is off", logs.String())
	}
}

// TestSessionLogsAppendFailure pins the no-silent-failure contract
// (#12106): when the sink refuses a record (here the byte cap), the
// session logs the streaming error instead of discarding it, Close
// surfaces it, and the recorder retained nothing in memory while
// streaming.
func TestSessionLogsAppendFailure(t *testing.T) {
	t.Setenv("ESHU_DIFFERENTIAL_CAPTURE", "1")
	dir := t.TempDir()
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	// A 10-byte cap refuses every read record, so all five statements
	// hit the append-failure path.
	session, err := openSession(captureTestGetenv(dir), "drain-test", logger, 10)
	if err != nil {
		t.Fatalf("openSession() error = %v", err)
	}
	ctx := context.Background()
	reader := session.Reader(fakeReader{})
	for i := 0; i < 5; i++ {
		if _, err := reader.Run(ctx, "MATCH (n:Repository) RETURN n", nil); err != nil {
			t.Fatalf("Run() error = %v", err)
		}
	}
	if err := session.Close(); !errors.Is(err, ErrRecordingTooLarge) {
		t.Fatalf("Close() error = %v, want ErrRecordingTooLarge surfaced", err)
	}
	out := logs.String()
	if !strings.Contains(out, "differential capture append failed") {
		t.Fatalf("log = %q, want the append failure logged, not dropped", out)
	}
	// The failure is logged once, not once per refused statement.
	if got := strings.Count(out, "differential capture append failed"); got != 1 {
		t.Fatalf("append-failure log lines = %d, want exactly 1", got)
	}
	if got := len(session.recorder.Records()); got != 0 {
		t.Fatalf("retained records = %d, want 0 while streaming to the sink", got)
	}
	if got := session.recorder.Added(); got != 5 {
		t.Fatalf("Added() = %d, want 5 statements seen", got)
	}
}
