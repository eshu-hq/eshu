// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"

	"github.com/eshu-hq/eshu/go/internal/graph/capture"
	"github.com/eshu-hq/eshu/go/internal/query"
)

// unreachableDriver builds a driven but unreachable graph driver: the driver
// connects lazily, so reads run through the production reader and fail fast.
func unreachableDriver(t *testing.T) neo4jdriver.DriverWithContext {
	t.Helper()
	driver, err := neo4jdriver.NewDriverWithContext("bolt://127.0.0.1:1", neo4jdriver.NoAuth())
	if err != nil {
		t.Fatalf("NewDriverWithContext() error = %v", err)
	}
	t.Cleanup(func() { _ = driver.Close(context.Background()) })
	return driver
}

func TestServeFailsClosedOnCaptureFlagWithoutDir(t *testing.T) {
	t.Setenv("ESHU_DIFFERENTIAL_CAPTURE", "1")
	getenv := func(key string) string {
		if key == "ESHU_GRAPH_BACKEND" {
			return "neo4j"
		}
		return ""
	}
	err := serve(context.Background(), getenv, slog.New(slog.NewTextHandler(io.Discard, nil)), "127.0.0.1:0")
	if err == nil {
		t.Fatal("serve() error = nil, want fail-closed capture error")
	}
	if !strings.Contains(err.Error(), "differential capture") {
		t.Fatalf("serve() error = %q, want differential capture context", err)
	}
}

func TestCoreGraphReaderRecordsUnderAPIName(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ESHU_DIFFERENTIAL_CAPTURE", "1")
	env := map[string]string{
		"ESHU_DIFFERENTIAL_CAPTURE_DIR": dir,
		"ESHU_GRAPH_BACKEND":            "neo4j",
	}
	session, err := openCoreCapture(func(key string) string { return env[key] }, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("openCoreCapture() error = %v", err)
	}
	reader := newCoreGraphReader(unreachableDriver(t), "neo4j", nil, nil, session)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	const cypher = "MATCH (n:Repository) RETURN n.id AS id"
	// The server is unreachable; capture records failed reads too.
	if _, err := reader.Run(ctx, cypher, nil); err == nil {
		t.Fatal("Run() error = nil, want connection error")
	}
	if err := session.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	recording := filepath.Join(dir, fmt.Sprintf("api-neo4j-%d.jsonl", os.Getpid()))
	if _, err := os.Stat(recording); err != nil {
		t.Fatalf("recording %s: %v", recording, err)
	}
	byBackend, err := capture.LoadDir(dir)
	if err != nil {
		t.Fatalf("LoadDir() error = %v", err)
	}
	if got := len(byBackend["neo4j"]); got != 1 {
		t.Fatalf("neo4j records = %d, want 1", got)
	}
	if got := byBackend["neo4j"][0].Fingerprint.Statement; got != cypher {
		t.Fatalf("recorded statement = %q, want %q", got, cypher)
	}
}

// TestCoreCaptureLogsStartupWarning pins #12106 at the shell: enabling
// capture in this long-running API logs a warning through the shell's
// injected JSON logger (not slog.Default) naming the recordings directory
// and that bound parameters are recorded, instead of starting to record
// silently or bypassing structured logging.
func TestCoreCaptureLogsStartupWarning(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ESHU_DIFFERENTIAL_CAPTURE", "1")
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))

	env := map[string]string{
		"ESHU_DIFFERENTIAL_CAPTURE_DIR": dir,
		"ESHU_GRAPH_BACKEND":            "neo4j",
	}
	session, err := openCoreCapture(func(key string) string { return env[key] }, logger)
	if err != nil {
		t.Fatalf("openCoreCapture() error = %v", err)
	}
	defer func() { _ = session.Close() }()
	out := logs.String()
	for _, want := range []string{"differential capture recording enabled", "bound parameters", dir} {
		if !strings.Contains(out, want) {
			t.Fatalf("startup log = %q, want it to name %q", out, want)
		}
	}
}

func TestCoreGraphReaderUndecoratedWhenCaptureOff(t *testing.T) {
	t.Setenv("ESHU_DIFFERENTIAL_CAPTURE", "")
	session, err := openCoreCapture(func(string) string { return "" }, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("openCoreCapture() error = %v", err)
	}
	if session != nil {
		t.Fatalf("openCoreCapture() = %v, want nil session", session)
	}
	reader := newCoreGraphReader(unreachableDriver(t), "neo4j", nil, nil, session)
	if _, ok := reader.(*query.Neo4jReader); !ok {
		t.Fatalf("reader type = %T, want undecorated *query.Neo4jReader", reader)
	}
}
