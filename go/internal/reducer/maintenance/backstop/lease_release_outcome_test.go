// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backstop

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"
)

const backstopReleaseWarnMsg = "release relationship backstop shard lease failed; the lease may stay held until its TTL"

// TestBackstopReleaseLogsOnlyOnFailure pins that a successful release logs
// no WARN, a failed release logs exactly one WARN, and a failed release
// with no Logger does not panic (#12560). The WARN's fields are pinned by
// TestBackstopReleaseWarnUsesDomainKey.
func TestBackstopReleaseLogsOnlyOnFailure(t *testing.T) {
	t.Parallel()
	t.Run("success_with_logger", func(t *testing.T) {
		t.Parallel()
		leases := &leaseContextStore{}
		var logs bytes.Buffer
		runner := leaseContextRunner(nil, leases, time.Minute)
		runner.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
		if err := runner.runShard(context.Background(), runner.Config.withDefaults(), CorpusState{}, 1); err != nil {
			t.Fatalf("runShard() error = %v, want nil", err)
		}
		if _, _, _, releases, _ := leases.snapshot(); releases != 1 {
			t.Fatalf("releases = %d, want 1", releases)
		}
		if strings.Contains(logs.String(), backstopReleaseWarnMsg) {
			t.Fatalf("release WARN logged after a successful release:\n%s", logs.String())
		}
	})
	t.Run("failure_with_logger", func(t *testing.T) {
		t.Parallel()
		leases := &leaseContextStore{releaseErr: errors.New("postgres release failed")}
		var logs bytes.Buffer
		runner := leaseContextRunner(nil, leases, time.Minute)
		runner.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
		if err := runner.runShard(context.Background(), runner.Config.withDefaults(), CorpusState{}, 1); err != nil {
			t.Fatalf("runShard() error = %v, want nil", err)
		}
		if _, _, _, releases, _ := leases.snapshot(); releases != 1 {
			t.Fatalf("releases = %d, want 1", releases)
		}
		if got := strings.Count(logs.String(), backstopReleaseWarnMsg); got != 1 {
			t.Fatalf("release WARN count = %d, want exactly 1:\n%s", got, logs.String())
		}
		if !strings.Contains(logs.String(), `"level":"WARN"`) || !strings.Contains(logs.String(), `"release_trigger":"cycle_exit"`) {
			t.Fatalf("release WARN missing WARN level or cycle_exit trigger:\n%s", logs.String())
		}
	})
	t.Run("failure_without_logger", func(t *testing.T) {
		t.Parallel()
		leases := &leaseContextStore{releaseErr: errors.New("postgres release failed")}
		runner := leaseContextRunner(nil, leases, time.Minute)
		if err := runner.runShard(context.Background(), runner.Config.withDefaults(), CorpusState{}, 1); err != nil {
			t.Fatalf("runShard() error = %v, want nil", err)
		}
		if _, _, _, releases, _ := leases.snapshot(); releases != 1 {
			t.Fatalf("releases = %d, want 1", releases)
		}
	})
}
