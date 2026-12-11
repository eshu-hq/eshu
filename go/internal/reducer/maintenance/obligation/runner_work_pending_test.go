// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package obligation

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// TestActivationRunnerReportsWorkPendingRetryAfter pins the #12581 operator
// signal: a work_pending Finalize that shortened the obligation's lease
// reports how soon the obligation is claimable again, on the finalize log
// line (retry_after_seconds) and on the settle span, so an operator can
// tell a poll-cadence requeue from a row parked for the full claim lease.
// Outcomes that keep or end the claim lease carry no retry_after_seconds.
func TestActivationRunnerReportsWorkPendingRetryAfter(t *testing.T) {
	t.Parallel()
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	store := &fakeActivationStore{
		queue: []Obligation{
			{ScopeID: "git:wp", GenerationID: "g1", LeaseToken: 3},
			{ScopeID: "git:done", GenerationID: "g2", LeaseToken: 4},
		},
		finalizes: map[string][]FinalizeResult{
			"g1": {{Outcome: OutcomeWorkPending, Woken: 2, RetryAfter: 5 * time.Second}},
			"g2": {{Outcome: OutcomeCompleted, Woken: 1}},
		},
	}
	runner, _, logs := newActivationRunnerForTest(t, store, &fakeActivationMaintainer{})
	runner.Tracer = provider.Tracer("test")

	_, err := runner.RunOnce(context.Background())
	require.NoError(t, err)

	finalized := map[string]map[string]any{}
	for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		var entry map[string]any
		require.NoError(t, json.Unmarshal([]byte(line), &entry))
		if entry["msg"] == "activation obligation finalized" {
			finalized[entry["outcome"].(string)] = entry
		}
	}
	require.Contains(t, finalized, OutcomeWorkPending)
	require.EqualValues(t, 5, finalized[OutcomeWorkPending]["retry_after_seconds"],
		"a work_pending requeue must say when the obligation is claimable again (#12581)")
	require.Contains(t, finalized, OutcomeCompleted)
	require.NotContains(t, finalized[OutcomeCompleted], "retry_after_seconds")

	spans := recorder.Ended()
	require.Len(t, spans, 2)
	require.Equal(t, "5", spanAttr(spans[0], "retry_after_seconds"))
	require.Equal(t, "", spanAttr(spans[1], "retry_after_seconds"))
}
