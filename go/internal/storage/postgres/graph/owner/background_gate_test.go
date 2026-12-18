// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownerstore

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
)

type fakeGate struct {
	reason   string
	err      error
	cancel   context.CancelFunc
	calls    atomic.Int32
	released atomic.Int32
}

func (f *fakeGate) Acquire(context.Context, string) (func(), string, error) {
	f.calls.Add(1)
	if f.cancel != nil {
		defer f.cancel()
	}
	if f.err != nil {
		return nil, "probe_error", f.err
	}
	if f.reason != "" {
		return nil, f.reason, nil
	}
	return func() { f.released.Add(1) }, "", nil
}

func TestAcquireGateAllBranches(t *testing.T) {
	t.Parallel()
	probeErr := errors.New("probe boom")
	release, paused, err := acquireGate(context.Background(), nil, "cloud_resource_origin_backfill")
	if err != nil || paused || release == nil {
		t.Fatalf("nil gate: paused=%v err=%v", paused, err)
	}
	release()
	for _, reason := range []string{"index_build", "replay_lag", "concurrency_limit"} {
		gate := &fakeGate{reason: reason}
		rel, p, e := acquireGate(context.Background(), gate, "x")
		if e != nil || !p || rel != nil || gate.released.Load() != 0 {
			t.Fatalf("%s: paused=%v err=%v released=%d", reason, p, e, gate.released.Load())
		}
	}
	rel, p, e := acquireGate(context.Background(), &fakeGate{err: probeErr}, "x")
	if e != nil || !p || rel != nil {
		t.Fatalf("probe: paused=%v err=%v", p, e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	rel, p, e = acquireGate(ctx, &fakeGate{err: probeErr}, "x")
	if !errors.Is(e, context.Canceled) || p || rel != nil {
		t.Fatalf("canceled: paused=%v err=%v", p, e)
	}
	gate := &fakeGate{}
	rel, p, e = acquireGate(context.Background(), gate, "x")
	if e != nil || p || rel == nil {
		t.Fatalf("admitted: paused=%v err=%v", p, e)
	}
	rel()
	if gate.released.Load() != 1 {
		t.Fatalf("released=%d", gate.released.Load())
	}
}

func TestStampBackgroundPausesOnGate(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	gate := &fakeGate{reason: "replay_lag", cancel: cancel}
	err := RunStampBackfillBackground(ctx, nil, StampBackfillBackgroundOptions{Gate: gate, InitialBackoff: time.Millisecond, MaxBackoff: time.Millisecond, RepairInterval: time.Millisecond})
	if err == nil || gate.calls.Load() != 1 {
		t.Fatalf("err=%v calls=%d", err, gate.calls.Load())
	}
}

func TestOriginBackgroundPausesOnGate(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	gate := &fakeGate{reason: "probe_error", cancel: cancel}
	err := RunOriginBackfillBackground(ctx, nil, OriginBackfillBackgroundOptions{Gate: gate, InitialBackoff: time.Millisecond, MaxBackoff: time.Millisecond, RepairInterval: time.Millisecond})
	if err == nil || gate.calls.Load() != 1 {
		t.Fatalf("err=%v calls=%d", err, gate.calls.Load())
	}
}

func originSuccessRoute(query string, _ []any) (*fake.Rows, bool) {
	switch {
	case strings.Contains(query, "graph_node_owner_backfill_state"):
		return &fake.Rows{Data: [][]any{{true}}}, true
	case strings.Contains(query, "FROM ingestion_scopes"), strings.Contains(query, "FROM cloud_resource_origin_inputs"), strings.Contains(query, "FROM graph_node_owner"):
		return &fake.Rows{Data: [][]any{}}, true
	}
	return nil, false
}

func TestOriginBackgroundAdmittedSuccessPass(t *testing.T) {
	t.Parallel()
	database := &fake.ExecQueryer{Routes: []fake.Route{originSuccessRoute}}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	gate := &fakeGate{}
	err := RunOriginBackfillBackground(ctx, database, OriginBackfillBackgroundOptions{Gate: gate, InitialBackoff: time.Millisecond, MaxBackoff: time.Millisecond, RepairInterval: time.Millisecond})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err=%v", err)
	}
	if gate.calls.Load() < 2 || gate.released.Load() != gate.calls.Load() {
		t.Fatalf("calls=%d released=%d, want >=2 equal (periodic success passes)", gate.calls.Load(), gate.released.Load())
	}
}

func TestOriginBackgroundAdmittedErrorPass(t *testing.T) {
	t.Parallel()
	var logs bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	gate := &fakeGate{}
	err := RunOriginBackfillBackground(ctx, nil, OriginBackfillBackgroundOptions{Gate: gate, Logger: slog.New(slog.NewJSONHandler(&logs, nil)), InitialBackoff: time.Millisecond, MaxBackoff: time.Millisecond, RepairInterval: time.Millisecond})
	if err == nil {
		t.Fatal("want ctx error")
	}
	if gate.released.Load() == 0 || gate.released.Load() != gate.calls.Load() {
		t.Fatalf("released=%d calls=%d", gate.released.Load(), gate.calls.Load())
	}
	if !strings.Contains(logs.String(), "cloud_resource_origin.materialize.failed") {
		t.Fatalf("admitted error must log failure:\n%s", logs.String())
	}
}

func TestOriginBackgroundCanceledSkipsFailureLog(t *testing.T) {
	t.Parallel()
	var logs bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := RunOriginBackfillBackground(ctx, nil, OriginBackfillBackgroundOptions{Gate: &fakeGate{}, Logger: slog.New(slog.NewJSONHandler(&logs, nil)), InitialBackoff: time.Millisecond, MaxBackoff: time.Millisecond})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err=%v", err)
	}
	if strings.Contains(logs.String(), "materialize.failed") {
		t.Fatalf("canceled must not log failure:\n%s", logs.String())
	}
}

func TestStampBackgroundAdmittedPasses(t *testing.T) {
	t.Parallel()
	// Success: periodic passes release the slot each time.
	database := &fake.ExecQueryer{Routes: []fake.Route{originSuccessRoute}}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel()
	gate := &fakeGate{}
	if err := RunStampBackfillBackground(ctx, database, StampBackfillBackgroundOptions{Gate: gate, InitialBackoff: time.Millisecond, MaxBackoff: time.Millisecond, RepairInterval: time.Millisecond}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("success err=%v", err)
	}
	if gate.calls.Load() < 2 || gate.released.Load() != gate.calls.Load() {
		t.Fatalf("success calls=%d released=%d", gate.calls.Load(), gate.released.Load())
	}
	// Error: nil DB fails, logs, still releases.
	var logs bytes.Buffer
	ctx2, cancel2 := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel2()
	gate2 := &fakeGate{}
	_ = RunStampBackfillBackground(ctx2, nil, StampBackfillBackgroundOptions{Gate: gate2, Logger: slog.New(slog.NewJSONHandler(&logs, nil)), InitialBackoff: time.Millisecond, MaxBackoff: time.Millisecond, RepairInterval: time.Millisecond})
	if gate2.released.Load() == 0 || !strings.Contains(logs.String(), "stamp_backfill.failed") {
		t.Fatalf("error released=%d logs=%s", gate2.released.Load(), logs.String())
	}
	// Nil logger on error must not panic.
	ctx3, cancel3 := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel3()
	_ = RunStampBackfillBackground(ctx3, nil, StampBackfillBackgroundOptions{Gate: &fakeGate{}, InitialBackoff: time.Millisecond, MaxBackoff: time.Millisecond})
	ctx4, cancel4 := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel4()
	_ = RunOriginBackfillBackground(ctx4, nil, OriginBackfillBackgroundOptions{Gate: &fakeGate{}, InitialBackoff: time.Millisecond, MaxBackoff: time.Millisecond})
}

func TestEncodeAllowlistedAttrsWrapsMarshalError(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("marshal boom")
	_, err := encodeAllowlistedAttrs("uid-1", map[string]any{"runtime": "nodejs26.x"}, func(any) ([]byte, error) {
		return nil, sentinel
	})
	if !errors.Is(err, sentinel) || !strings.Contains(err.Error(), "marshal allowlisted cloud resource attributes") {
		t.Fatalf("error = %v, want wrapped %v", err, sentinel)
	}
}

func TestAttributesBackgroundGateAndDefaults(t *testing.T) {
	t.Parallel()

	t.Run("pauses on gate", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()
		gate := &fakeGate{reason: "replay_lag", cancel: cancel}
		err := RunAttributesBackfillBackground(ctx, nil, AttributesBackfillBackgroundOptions{
			Gate: gate, InitialBackoff: time.Millisecond, MaxBackoff: time.Millisecond, RepairInterval: time.Millisecond,
		})
		if err == nil || gate.calls.Load() != 1 {
			t.Fatalf("err=%v calls=%d", err, gate.calls.Load())
		}
	})

	t.Run("returns gate error on canceled context", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		gate := &fakeGate{err: errors.New("probe boom")}
		err := RunAttributesBackfillBackground(ctx, nil, AttributesBackfillBackgroundOptions{
			Gate: gate, InitialBackoff: time.Millisecond, MaxBackoff: time.Millisecond, RepairInterval: time.Millisecond,
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	})

	t.Run("repairs periodically and releases gate", func(t *testing.T) {
		t.Parallel()
		database := &fake.ExecQueryer{Routes: []fake.Route{originSuccessRoute}}
		ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
		defer cancel()
		gate := &fakeGate{}
		err := RunAttributesBackfillBackground(ctx, database, AttributesBackfillBackgroundOptions{
			Gate: gate, RepairInterval: time.Millisecond,
		})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v, want context.DeadlineExceeded", err)
		}
		if gate.calls.Load() < 3 || gate.released.Load() != gate.calls.Load() {
			t.Fatalf("calls=%d released=%d, want >=3 equal", gate.calls.Load(), gate.released.Load())
		}
	})

	t.Run("defaults repair interval to 5m", func(t *testing.T) {
		t.Parallel()
		database := &fake.ExecQueryer{Routes: []fake.Route{originSuccessRoute}}
		ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
		defer cancel()
		err := RunAttributesBackfillBackground(ctx, database, AttributesBackfillBackgroundOptions{})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v, want context.DeadlineExceeded", err)
		}
		if got := len(database.Queries); got != 2 {
			t.Fatalf("queries = %d, want 2 (1 probe + 1 page inside default 5m repair wait)", got)
		}
	})

	t.Run("defaults initial backoff to 30s and logs error", func(t *testing.T) {
		t.Parallel()
		sentinel := errors.New("pg boom")
		database := &fake.ExecQueryer{Routes: []fake.Route{func(string, []any) (*fake.Rows, bool) {
			return &fake.Rows{FailWith: sentinel}, true
		}}}
		var logs bytes.Buffer
		ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
		defer cancel()
		err := RunAttributesBackfillBackground(ctx, database, AttributesBackfillBackgroundOptions{
			Logger: slog.New(slog.NewJSONHandler(&logs, nil)),
		})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v, want context.DeadlineExceeded", err)
		}
		if got := len(database.Queries); got != 1 {
			t.Fatalf("attempts = %d, want 1 inside 30s backoff", got)
		}
		if !strings.Contains(logs.String(), `"retry_in_seconds":30`) || !strings.Contains(logs.String(), "cloud_resource_owner.attrs_backfill.failed") {
			t.Fatalf("failure log missing default 30s backoff:\n%s", logs.String())
		}
	})

	t.Run("doubles backoff capped by default max", func(t *testing.T) {
		t.Parallel()
		sentinel := errors.New("pg boom")
		database := &fake.ExecQueryer{Routes: []fake.Route{func(string, []any) (*fake.Rows, bool) {
			return &fake.Rows{FailWith: sentinel}, true
		}}}
		ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
		defer cancel()
		err := RunAttributesBackfillBackground(ctx, database, AttributesBackfillBackgroundOptions{
			InitialBackoff: time.Millisecond,
		})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v, want context.DeadlineExceeded", err)
		}
		if attempts := len(database.Queries); attempts < 3 || attempts > 30 {
			t.Fatalf("attempts = %d, want log-scaled retries in [3, 30]", attempts)
		}
	})

	t.Run("canceled context skips failure log", func(t *testing.T) {
		t.Parallel()
		var logs bytes.Buffer
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		err := RunAttributesBackfillBackground(ctx, nil, AttributesBackfillBackgroundOptions{
			Logger: slog.New(slog.NewJSONHandler(&logs, nil)), InitialBackoff: time.Millisecond,
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if strings.Contains(logs.String(), "attrs_backfill.failed") {
			t.Fatalf("canceled context logged failure:\n%s", logs.String())
		}
	})
}
