// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"context"
	"testing"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/engine"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"
)

// stubWorkSource is a work source that is not the Postgres reducer queue.
type stubWorkSource struct{}

func (stubWorkSource) Claim(context.Context) (reducercontract.Intent, bool, error) {
	return reducercontract.Intent{}, false, nil
}

var _ engine.WorkSource = stubWorkSource{}

// TestBatchClaimFunnelSamplerFromRequiresEnabledReducerQueue pins the
// opt-in posture of the batch-claim funnel sampler (#12919) after the
// queue leaf move (Wave 1A-L3, #13538): only an actual reducer queue
// with funnel telemetry enabled becomes a sampler.
func TestBatchClaimFunnelSamplerFromRequiresEnabledReducerQueue(t *testing.T) {
	t.Parallel()

	enabled := reducerqueue.NewReducerQueue(postgres.SQLDB{}, "funnel-test", time.Minute)
	enabled.FunnelTelemetryEnabled = true
	sampler := BatchClaimFunnelSamplerFrom(enabled)
	if sampler == nil {
		t.Fatal("BatchClaimFunnelSamplerFrom(enabled queue) = nil, want the queue as sampler")
	}
	if _, ok := sampler.(reducerqueue.ReducerQueue); !ok {
		t.Fatalf("sampler = %T, want reducerqueue.ReducerQueue", sampler)
	}

	disabled := reducerqueue.NewReducerQueue(postgres.SQLDB{}, "funnel-test", time.Minute)
	if got := BatchClaimFunnelSamplerFrom(disabled); got != nil {
		t.Fatalf("BatchClaimFunnelSamplerFrom(disabled queue) = %T, want nil", got)
	}
	if got := BatchClaimFunnelSamplerFrom(stubWorkSource{}); got != nil {
		t.Fatalf("BatchClaimFunnelSamplerFrom(non-queue source) = %T, want nil", got)
	}
	if got := BatchClaimFunnelSamplerFrom(nil); got != nil {
		t.Fatalf("BatchClaimFunnelSamplerFrom(nil) = %T, want nil", got)
	}
}
