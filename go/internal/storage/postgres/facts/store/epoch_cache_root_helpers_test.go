// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"
	"database/sql"
	"testing"
	"time"

	activefacts "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/active"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/liveness"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func testInstruments() *telemetry.Instruments {
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider().Meter("identity-cache-test"))
	if err != nil {
		panic("telemetry.NewInstruments in test: " + err.Error())
	}
	return inst
}

func probeQueryRow(count int, maxObservedAt time.Time, fingerprint string) queueFakeRows {
	return queueFakeRows{
		rows: [][]any{{
			int64(count),
			sql.NullTime{Time: maxObservedAt, Valid: true},
			fingerprint,
		}},
	}
}

func isIdentityLoadQuery(query string) bool {
	return query == activefacts.ListActiveContainerImageIdentityFactsQuery ||
		query == activefacts.ListActiveKubernetesCorrelationOCISourceFactsQuery
}

func attrKeyOf(key string) attribute.Key { return attribute.Key(key) }

func sumByAttribute(t *testing.T, reader sdkmetric.Reader, metricName, attrKey string) map[string]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	out := map[string]int64{}
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != metricName {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("metric %s is %T, want Sum[int64]", metricName, m.Data)
			}
			for _, dp := range sum.DataPoints {
				key := ""
				if v, found := dp.Attributes.Value(attrKeyOf(attrKey)); found {
					key = v.AsString()
				}
				out[key] += dp.Value
			}
		}
	}
	return out
}

func newFactStoreWithCache(database db.ExecQueryer, maxBytes int64) *FactStore {
	cache, err := liveness.NewIdentityEpochCache(testInstruments(), maxBytes)
	if err != nil {
		panic("NewIdentityEpochCache in test: " + err.Error())
	}
	return NewFactStoreWithIdentityCache(database, cache)
}

const (
	identityDiscardProbeError = liveness.IdentityDiscardProbeError
	identityDiscardEpochMoved = liveness.IdentityDiscardEpochMoved
)

func newIdentityLoadUnstableError(reason string) error {
	return liveness.NewIdentityLoadUnstableError(reason)
}
