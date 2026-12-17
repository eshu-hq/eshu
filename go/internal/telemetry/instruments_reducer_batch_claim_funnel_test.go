// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// TestBatchClaimFunnelInstrumentsRegistered pins the #10565 box-6 funnel
// registration: candidates in, representatives after the fence, and drops
// by closed reason.
func TestBatchClaimFunnelInstrumentsRegistered(t *testing.T) {
	t.Parallel()

	inst, err := NewInstruments(noop.NewMeterProvider().Meter("batch-claim-funnel-test"))
	require.NoError(t, err)
	assert.NotNil(t, inst.BatchClaimCandidates, "BatchClaimCandidates histogram should be registered")
	assert.NotNil(t, inst.BatchClaimRepresentatives, "BatchClaimRepresentatives histogram should be registered")
	assert.NotNil(t, inst.BatchClaimDrops, "BatchClaimDrops counter should be registered")
}

// TestBatchClaimDropReasonsClosed pins the closed drop-reason set the funnel
// counter labels. The storage funnel emits not_ready, not_representative,
// and live_lease_fence from its live stages; projector_drain, semantic_cap,
// over_limit, and lock_lost stay in the closed vocabulary but are not
// emitted. Adding an emitted reason here without a funnel stage (or vice
// versa) must fail loudly.
func TestBatchClaimDropReasonsClosed(t *testing.T) {
	t.Parallel()

	want := []string{
		"not_ready",
		"not_representative",
		"projector_drain",
		"semantic_cap",
		"live_lease_fence",
		"over_limit",
		"lock_lost",
	}
	if got := BatchClaimDropReasons(); !slices.Equal(got, want) {
		t.Fatalf("BatchClaimDropReasons() = %v, want %v", got, want)
	}
}

// TestBatchClaimDropsDescriptionNamesEmittedReasons pins the operator-facing
// description of eshu_dp_reducer_batch_claim_drops_total: it must present
// projector_drain and semantic_cap as retained-but-not-emitted, matching
// the funnel's three live stages, so dashboards never advertise drops the
// sampler cannot produce.
func TestBatchClaimDropsDescriptionNamesEmittedReasons(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := NewInstruments(provider.Meter("batch-claim-funnel-description-test"))
	require.NoError(t, err)

	ctx := context.Background()
	inst.BatchClaimDrops.Add(ctx, 1, metric.WithAttributes(AttrReason(BatchClaimDropNotReady)))

	var rm metricdata.ResourceMetrics
	require.NoError(t, reader.Collect(ctx, &rm))
	description := ""
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name == "eshu_dp_reducer_batch_claim_drops_total" {
				description = m.Description
			}
		}
	}
	require.NotEmpty(t, description, "batch claim drops metric not exported")
	want := "(not_ready, not_representative, live_lease_fence; " +
		"projector_drain, semantic_cap, over_limit, and lock_lost retained in closed set but not emitted)"
	if !strings.Contains(description, want) {
		t.Fatalf("batch claim drops description %q does not contain %q", description, want)
	}
}
