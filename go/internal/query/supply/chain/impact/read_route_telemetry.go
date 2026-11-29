// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"context"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// RouteSpanAttribute is the span attribute that names the read model a list,
// count, inventory, grouped-inventory or explain call read (the ReadRoute value).
const RouteSpanAttribute = "eshu.supply_chain.impact.read_route"

// ReadRouteObserver records the ReadRoute chosen during one supply-chain impact
// read so the calling handler can attach read_route to its
// supply_chain_query.stage_completed log line without widening store ports
// (#11493). It is safe for concurrent use. When one call executes more than one
// routed statement (such as an explain by public finding id that misses and
// falls back to its selector statement), Route reports the last recorded route,
// matching RouteSpanAttribute on the active span.
type ReadRouteObserver struct {
	mu    sync.Mutex
	route ReadRoute
}

type readRouteObserverKey struct{}

// WithReadRouteObserver returns a child context carrying a fresh observer and
// the observer itself. countRoute records each routed statement into it.
func WithReadRouteObserver(ctx context.Context) (context.Context, *ReadRouteObserver) {
	observer := &ReadRouteObserver{}
	return context.WithValue(ctx, readRouteObserverKey{}, observer), observer
}

// readRouteObserverFrom returns the observer WithReadRouteObserver attached to
// ctx, or nil when the context has none.
func readRouteObserverFrom(ctx context.Context) *ReadRouteObserver {
	if ctx == nil {
		return nil
	}
	observer, _ := ctx.Value(readRouteObserverKey{}).(*ReadRouteObserver)
	return observer
}

// record stores route on the observer. It is a no-op on a nil receiver or an
// empty route.
func (o *ReadRouteObserver) record(route ReadRoute) {
	if o == nil || route == "" {
		return
	}
	o.mu.Lock()
	o.route = route
	o.mu.Unlock()
}

// Route returns the last recorded ReadRoute, or "" when none was recorded or
// the receiver is nil.
func (o *ReadRouteObserver) Route() ReadRoute {
	if o == nil {
		return ""
	}
	o.mu.Lock()
	route := o.route
	o.mu.Unlock()
	return route
}

// countRoute records the route a read statement took: the per-request
// ReadRouteObserver (when present on ctx), one increment of
// eshu_dp_supply_chain_impact_read_route_total, and the route attribute on the
// active span. A list, count, inventory or grouped call runs it once, after the
// route function and before the supports readiness probe, so a call the probe
// refuses still counts and logs the route it tried. An explain counts only the
// statements it runs: its readiness check runs first and a refused explain
// counts nothing, and an explain by public id that misses counts its fallback
// statement too, which is how a legacy fallback shows up. instruments is nil in
// tests and callers without the telemetry stack; the counter is then skipped
// while the observer and span attribute are still set.
func countRoute(ctx context.Context, instruments *telemetry.Instruments, route ReadRoute) {
	readRouteObserverFrom(ctx).record(route)
	trace.SpanFromContext(ctx).SetAttributes(attribute.String(RouteSpanAttribute, string(route)))
	if instruments == nil || instruments.SupplyChainImpactReadRoute == nil {
		return
	}
	instruments.SupplyChainImpactReadRoute.Add(ctx, 1, metric.WithAttributes(telemetry.AttrRoute(string(route))))
}

// timeRoute starts the wall-time measurement of one read statement and returns
// the function that records it in eshu_dp_supply_chain_impact_read_duration_seconds
// under the route label. The caller defers it, so the duration covers the read, the
// jit-off transaction of the routes that open one, and the scan of the rows.
func timeRoute(ctx context.Context, instruments *telemetry.Instruments, route ReadRoute) func() {
	if instruments == nil || instruments.SupplyChainImpactReadDuration == nil {
		return func() {}
	}
	start := time.Now()
	return func() {
		instruments.SupplyChainImpactReadDuration.Record(ctx, time.Since(start).Seconds(),
			metric.WithAttributes(telemetry.AttrRoute(string(route))))
	}
}

// observeRoute counts the route and starts its timer: the one call a read that is
// a single statement makes.
func observeRoute(ctx context.Context, instruments *telemetry.Instruments, route ReadRoute) func() {
	countRoute(ctx, instruments, route)
	return timeRoute(ctx, instruments, route)
}
