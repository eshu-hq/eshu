// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package git

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"
)

// TestRecordSnapshotStageAtLogsCompletedStage pins the stage-completion log
// line: the recorded stage name and duration reach the operator log with the
// repository that produced them.
func TestRecordSnapshotStageAtLogsCompletedStage(t *testing.T) {
	t.Parallel()

	var logs bytes.Buffer
	snapshotter := NativeRepositorySnapshotter{
		Logger: slog.New(slog.NewJSONHandler(&logs, nil)),
	}
	started := time.Date(2026, 4, 15, 12, 0, 0, 0, time.UTC)
	ended := started.Add(1500 * time.Millisecond)

	snapshotter.recordSnapshotStageAt(context.Background(), "/repo/checkout", "parse", started, ended)

	out := logs.String()
	if !strings.Contains(out, "collector snapshot stage completed") {
		t.Fatalf("log = %q, want the stage-completion message", out)
	}
	if !strings.Contains(out, `"stage":"parse"`) {
		t.Errorf("log = %q, want the recorded stage name", out)
	}
	if !strings.Contains(out, `"repo_path":"/repo/checkout"`) {
		t.Errorf("log = %q, want the snapshot repository path", out)
	}
	if !strings.Contains(out, `"duration_seconds":1.5`) {
		t.Errorf("log = %q, want the 1.5s stage duration", out)
	}
}

// TestRecordSnapshotStageAtZeroValueIsSilentNoOp pins the nil-instrument
// contract: a snapshotter with no instruments, tracer, or logger records
// nothing and returns normally, so callers never nil-check before recording.
func TestRecordSnapshotStageAtZeroValueIsSilentNoOp(t *testing.T) {
	t.Parallel()

	started := time.Now()
	NativeRepositorySnapshotter{}.recordSnapshotStageAt(context.Background(), "/repo/checkout", "parse", started, started)
}
