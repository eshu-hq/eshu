// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ingestion

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"

	relationships "github.com/eshu-hq/eshu/go/internal/contract/relationship"
	testutillog "github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

// TestLogCloudFormationCrossStackStats proves the fail-closed tally is logged
// with every outcome count when non-zero and stays silent when empty.
// It uses CaptureSlogDefault, so it must not run in parallel.
func TestLogCloudFormationCrossStackStats(t *testing.T) {
	buf := testutillog.CaptureSlogDefault(t, func(w io.Writer) slog.Handler {
		return slog.NewTextHandler(w, nil)
	})

	logCloudFormationCrossStackStats(context.Background(), "scope-1", "gen-1", relationships.CloudFormationCrossStackStats{})
	if buf.String() != "" {
		t.Fatalf("empty tally logged %q, want no output", buf.String())
	}

	logCloudFormationCrossStackStats(context.Background(), "scope-1", "gen-1", relationships.CloudFormationCrossStackStats{
		Resolved: 1, NoExporter: 2, MultiExporter: 3, ConditionSkipped: 4,
	})
	out := buf.String()
	for _, want := range []string{"resolved=1", "no_exporter=2", "multi_exporter=3", "condition_skipped=4", "scope-1", "gen-1"} {
		if !strings.Contains(out, want) {
			t.Errorf("log %q missing %q", out, want)
		}
	}
}
