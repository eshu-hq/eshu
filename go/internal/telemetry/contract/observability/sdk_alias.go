// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package observability

import sdkobservability "github.com/eshu-hq/eshu-sdk/runtimecontract/telemetrycontract/observability"

// Constants aliasing sdkobservability for core callers.
const (
	SpanGrafanaFetch           = sdkobservability.SpanGrafanaFetch
	SpanGrafanaObserve         = sdkobservability.SpanGrafanaObserve
	SpanLokiFetch              = sdkobservability.SpanLokiFetch
	SpanLokiObserve            = sdkobservability.SpanLokiObserve
	SpanPrometheusMimirFetch   = sdkobservability.SpanPrometheusMimirFetch
	SpanPrometheusMimirObserve = sdkobservability.SpanPrometheusMimirObserve
	SpanTempoFetch             = sdkobservability.SpanTempoFetch
	SpanTempoObserve           = sdkobservability.SpanTempoObserve
)
