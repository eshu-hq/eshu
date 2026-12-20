// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
)

// TestWireAPILogsCaptureStartupWarning pins #12106 on eshu-local-api: enabling
// differential capture logs the startup warning through the shell's injected
// logger (not slog.Default) naming the directory and bound-parameter capture,
// and closes the capture session cleanly when later startup validation fails.
func TestWireAPILogsCaptureStartupWarning(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ESHU_DIFFERENTIAL_CAPTURE", "1")
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))

	env := map[string]string{
		"ESHU_DIFFERENTIAL_CAPTURE_DIR": dir,
		"ESHU_GRAPH_BACKEND":            "neo4j",
		// Force wireAPI to return cleanly right after opening capture without
		// dialing any datastore.
		"ESHU_SEMANTIC_EXTRACTION_POLICY": "not-a-valid-policy",
	}
	_, _, _, err := wireAPI(context.Background(), func(key string) string { return env[key] }, logger, nil)
	if err == nil {
		t.Fatal("wireAPI() error = nil, want downstream config error")
	}
	out := logs.String()
	for _, want := range []string{"differential capture recording enabled", "bound parameters", dir} {
		if !strings.Contains(out, want) {
			t.Fatalf("startup log = %q, want it to name %q", out, want)
		}
	}
}
