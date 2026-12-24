// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package toolcatalog

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

const deadlinePartialEnvelopeBody = `{"data":{"deadline_truncated":true,"count":1},"truth":null,"error":null}`

// warmEntries parses the embedded catalog before a test starts its
// deadline clock, so the one-time cold unmarshal inside Resolve cannot
// consume the timeout before dispatch on loaded -race runners.
func warmEntries(t *testing.T) {
	t.Helper()
	if _, err := entries(); err != nil {
		t.Fatalf("warm entries: %v", err)
	}
}

// writeAfterDoneHandler waits for the request context to end, then writes
// status and body — the shape of a handler that answered its own deadline
// with a bounded partial envelope (#7008). The returned flag records
// invocation so a pre-dispatch exit can never false-green a caller.
func writeAfterDoneHandler(status int, body string) (http.Handler, *atomic.Bool) {
	var called atomic.Bool
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called.Store(true)
		<-r.Context().Done()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	})
	return handler, &called
}

// TestRunReadOnlyToolDeadlinePartialSurfaces proves the post-dispatch
// deadline check returns a handler-written canonical deadline-partial
// envelope instead of discarding it for a timeout error.
func TestRunReadOnlyToolDeadlinePartialSurfaces(t *testing.T) {
	t.Parallel()
	warmEntries(t)
	handler, called := writeAfterDoneHandler(http.StatusOK, deadlinePartialEnvelopeBody)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	env, value, isErr, err := RunReadOnlyTool(ctx, handler, "investigate_code_topic", map[string]any{"topic": "x"}, "", nil)
	if !called.Load() {
		t.Fatal("handler was not invoked; the deadline expired before dispatch")
	}
	if err != nil {
		t.Fatalf("RunReadOnlyTool() error = %v, want the deadline-partial envelope", err)
	}
	if env == nil || value != nil || isErr {
		t.Fatalf("RunReadOnlyTool() = (%v, %v, %v), want envelope only, not error", env, value, isErr)
	}
	data, ok := env.Data.(map[string]any)
	if !ok || data["deadline_truncated"] != true {
		t.Fatalf("envelope data = %#v, want deadline_truncated=true", env.Data)
	}
}

// TestRunReadOnlyToolDeadlineWithoutPartialKeepsError proves only a valid
// 2xx canonical deadline-partial envelope from the partial-capable tool
// surfaces; every other response keeps the wrapped context error.
func TestRunReadOnlyToolDeadlineWithoutPartialKeepsError(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		tool   string
		status int
		body   string
	}{
		{"non-partial envelope", "investigate_code_topic", http.StatusOK, `{"data":{"count":0},"truth":null,"error":null}`},
		{"non-2xx partial", "investigate_code_topic", http.StatusInternalServerError, deadlinePartialEnvelopeBody},
		{"empty body", "investigate_code_topic", http.StatusOK, ``},
		{"other tool partial", "find_code", http.StatusOK, deadlinePartialEnvelopeBody},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			warmEntries(t)
			handler, called := writeAfterDoneHandler(tc.status, tc.body)
			ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
			defer cancel()
			env, _, _, err := RunReadOnlyTool(ctx, handler, tc.tool, map[string]any{"topic": "x", "query": "x"}, "", nil)
			if !called.Load() {
				t.Fatal("handler was not invoked; the deadline expired before dispatch")
			}
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("RunReadOnlyTool() error = %v, want wrapped context.DeadlineExceeded", err)
			}
			if env != nil {
				t.Fatalf("RunReadOnlyTool() envelope = %v, want nil on timeout error", env)
			}
		})
	}
}

// TestRunReadOnlyToolCanceledNeverSurfacesPartial proves a parent
// cancellation (not a deadline) never takes the partial path: the caller
// is gone, so the wrapped cancellation error stands.
func TestRunReadOnlyToolCanceledNeverSurfacesPartial(t *testing.T) {
	t.Parallel()
	warmEntries(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var called atomic.Bool
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called.Store(true)
		cancel()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(deadlinePartialEnvelopeBody))
	})
	env, _, _, err := RunReadOnlyTool(ctx, handler, "investigate_code_topic", map[string]any{"topic": "x"}, "", nil)
	if !called.Load() {
		t.Fatal("handler was not invoked; the cancellation fired before dispatch")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("RunReadOnlyTool() error = %v, want wrapped context.Canceled", err)
	}
	if env != nil {
		t.Fatalf("RunReadOnlyTool() envelope = %v, want nil on cancellation", env)
	}
}
