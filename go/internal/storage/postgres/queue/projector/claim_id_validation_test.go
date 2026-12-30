// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projector

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/projector"
	"github.com/eshu-hq/eshu/go/internal/projector/runtime"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

// TestProjectorFenceCallsRequireClaimedWorkItemID pins the #11185 contract
// that every fenced projector call refuses a work value without the claimed
// row id before it touches the database: the fence matches on work_item_id,
// and an empty id would never match the row the holder claimed.
func TestProjectorFenceCallsRequireClaimedWorkItemID(t *testing.T) {
	t.Parallel()

	work := projector.ScopeGenerationWork{
		Scope:        scope.IngestionScope{ScopeID: "scope-123"},
		Generation:   scope.ScopeGeneration{GenerationID: "generation-456"},
		AttemptCount: 1,
	}
	for name, call := range map[string]func(context.Context, ProjectorQueue, projector.ScopeGenerationWork) error{
		"ack": func(ctx context.Context, q ProjectorQueue, w projector.ScopeGenerationWork) error {
			return q.Ack(ctx, w, runtime.Result{})
		},
		"heartbeat": func(ctx context.Context, q ProjectorQueue, w projector.ScopeGenerationWork) error {
			return q.Heartbeat(ctx, w)
		},
		"fail": func(ctx context.Context, q ProjectorQueue, w projector.ScopeGenerationWork) error {
			return q.Fail(ctx, w, errors.New("projection failed"))
		},
		"write_marker": func(ctx context.Context, q ProjectorQueue, w projector.ScopeGenerationWork) error {
			return q.MarkProjectionWriteStarted(ctx, w)
		},
		"delta_refusal": func(ctx context.Context, q ProjectorQueue, w projector.ScopeGenerationWork) error {
			return q.RefuseDeltaBaseline(ctx, w, projector.DeltaBaselineRefusal{})
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake := &recordingExecQueryer{}
			queue := NewProjectorQueue(fake, "projector-1", time.Minute)
			err := call(context.Background(), queue, work)
			if err == nil || !strings.Contains(err.Error(), "claimed work item id is required") {
				t.Fatalf("%s without a work item id = %v, want the claimed work item id validation error", name, err)
			}
			if fake.beginCalls != 0 || len(fake.execs) != 0 || len(fake.queries) != 0 {
				t.Fatalf("%s touched the database before validating: begins=%d execs=%d queries=%d",
					name, fake.beginCalls, len(fake.execs), len(fake.queries))
			}
		})
	}
}
