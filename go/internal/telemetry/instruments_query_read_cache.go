// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"context"
	"fmt"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// Closed route family values for query read-cache telemetry (#12490).
const (
	QueryReadCacheFamilySecurity       = "security"
	QueryReadCacheFamilyCloudResources = "cloud_resources"
	QueryReadCacheFamilySupplyChain    = "supply_chain"
	QueryReadCacheFamilyStatus         = "status"
)

// Closed request outcome values for eshu_dp_query_read_cache_requests_total (#12490).
const (
	QueryReadCacheOutcomeHit         = "hit"
	QueryReadCacheOutcomeNotModified = "not_modified"
	QueryReadCacheOutcomeMiss        = "miss"
	QueryReadCacheOutcomeCoalesced   = "coalesced"
	QueryReadCacheOutcomeBypass      = "bypass"
	QueryReadCacheOutcomeCanceled    = "canceled"
	QueryReadCacheOutcomeError       = "error"
)

// Closed eviction reason values for eshu_dp_query_read_cache_evictions_total (#12490).
const (
	QueryReadCacheEvictionExpired  = "expired"
	QueryReadCacheEvictionCapacity = "capacity"
	QueryReadCacheEvictionPurge    = "purge"
)

// AttrQueryReadCacheFamily returns the bounded route-family attribute for query
// read-cache counters (#12490). v must be one of the closed
// QueryReadCacheFamily* constants.
func AttrQueryReadCacheFamily(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionOwnershipFamily, v)
}

// registerQueryReadCache appends SpanQueryReadCache to the frozen span list.
func registerQueryReadCache() {
	spanNames = append(spanNames, SpanQueryReadCache)
}

// registerQueryReadCacheInstruments registers the #12490 query read-cache
// counters and gauges on inst.
func registerQueryReadCacheInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.QueryReadCacheRequests, err = meter.Int64Counter(
		"eshu_dp_query_read_cache_requests_total",
		metric.WithDescription("Query read-cache middleware request outcomes by closed route family (security, cloud_resources, supply_chain, status) and outcome (hit, not_modified, miss, coalesced, bypass, canceled, error) (#12490)"),
		metric.WithUnit("{request}"),
	); err != nil {
		return fmt.Errorf("register QueryReadCacheRequests counter: %w", err)
	}
	if inst.QueryReadCacheEvictions, err = meter.Int64Counter(
		"eshu_dp_query_read_cache_evictions_total",
		metric.WithDescription("Query read-cache entry evictions by closed route family and reason (expired, capacity, purge) (#12490)"),
		metric.WithUnit("{entry}"),
	); err != nil {
		return fmt.Errorf("register QueryReadCacheEvictions counter: %w", err)
	}
	if inst.QueryReadCacheEntries, err = meter.Int64Gauge(
		"eshu_dp_query_read_cache_entries",
		metric.WithDescription("Current number of live entries stored in the query read cache (#12490)"),
		metric.WithUnit("{entry}"),
	); err != nil {
		return fmt.Errorf("register QueryReadCacheEntries gauge: %w", err)
	}
	if inst.QueryReadCacheBytes, err = meter.Int64Gauge(
		"eshu_dp_query_read_cache_bytes",
		metric.WithDescription("Current cached payload byte footprint stored in the query read cache (#12490)"),
		metric.WithUnit("By"),
	); err != nil {
		return fmt.Errorf("register QueryReadCacheBytes gauge: %w", err)
	}
	return nil
}

// RecordQueryReadCacheRequest records one query read-cache request outcome for
// a closed route family and outcome. Nil instruments are a no-op.
func (i *Instruments) RecordQueryReadCacheRequest(ctx context.Context, family, outcome string) {
	if i == nil || i.QueryReadCacheRequests == nil {
		return
	}
	i.QueryReadCacheRequests.Add(ctx, 1, metric.WithAttributes(
		AttrQueryReadCacheFamily(family),
		AttrOutcome(outcome),
	))
}

// RecordQueryReadCacheEviction records count evicted entries for a closed route
// family and reason. Nil instruments or non-positive counts are a no-op.
func (i *Instruments) RecordQueryReadCacheEviction(ctx context.Context, family, reason string, count int64) {
	if i == nil || i.QueryReadCacheEvictions == nil || count <= 0 {
		return
	}
	i.QueryReadCacheEvictions.Add(ctx, count, metric.WithAttributes(
		AttrQueryReadCacheFamily(family),
		AttrReason(reason),
	))
}

// RecordQueryReadCacheSize updates the current query read-cache entry count and
// payload byte footprint gauges. Negative counts are clamped to zero.
func (i *Instruments) RecordQueryReadCacheSize(ctx context.Context, entries, bytes int64) {
	if i == nil {
		return
	}
	if i.QueryReadCacheEntries != nil {
		i.QueryReadCacheEntries.Record(ctx, max(entries, 0))
	}
	if i.QueryReadCacheBytes != nil {
		i.QueryReadCacheBytes.Record(ctx, max(bytes, 0))
	}
}
