// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package overlay

import (
	"context"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func TestManifestDependencyReadPlanAndTelemetry(t *testing.T) {
	t.Parallel()

	if got := ManifestDependencyReadLabel(ListActivePackageManifestDependencyFactsQuery); got != ManifestDependencyReadPlain {
		t.Fatalf("plain label = %q", got)
	}
	if got := ManifestDependencyReadLabel(ListActivePackageManifestDependencyFactsWithSBTQuery); got != ManifestDependencyReadMavenFamily {
		t.Fatalf("maven label = %q", got)
	}
	if got := ManifestDependencyReadLabel(ListActiveRepositoryManifestDependencyFactsQuery); got != ManifestDependencyReadRepository {
		t.Fatalf("repo label = %q", got)
	}
	if got := ManifestDependencyReadLabel("SELECT 1"); got != ManifestDependencyReadUnclassified {
		t.Fatalf("unknown label = %q", got)
	}

	// Nil instruments stay no-op / nil counter.
	RecordManifestDependencyRead(context.Background(), nil, ListActivePackageManifestDependencyFactsQuery, time.Now(), 0)
	if sink := ManifestDeltaOverlayTelemetry(nil, ManifestDependencyReadPlain); sink.Counter != nil || sink.Read != ManifestDependencyReadPlain {
		t.Fatalf("nil-instrument sink = %+v", sink)
	}

	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := telemetry.NewInstruments(mp.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	if sink := ManifestDeltaOverlayTelemetry(inst, ManifestDependencyReadMavenFamily); sink.Counter == nil || sink.SpanEvent != "package_manifest_dependency_read.delta_union" {
		t.Fatalf("instrumented sink = %+v", sink)
	}

	started := time.Now().Add(-10 * time.Millisecond)
	RecordManifestDependencyRead(context.Background(), inst, ListActivePackageManifestDependencyFactsQuery, started, pgshared.ListFactsByKindPageSize)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	sawDuration := false
	sawPages := false
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name == "eshu_dp_package_manifest_dependency_read_seconds" {
				sawDuration = true
			}
			if m.Name == "eshu_dp_package_manifest_dependency_read_pages" {
				hist := m.Data.(metricdata.Histogram[int64])
				if len(hist.DataPoints) != 1 || hist.DataPoints[0].Sum != 2 {
					t.Fatalf("pages histogram = %+v, want sum 2 for one full page", hist.DataPoints)
				}
				sawPages = true
			}
		}
	}
	if !sawDuration || !sawPages {
		t.Fatalf("sawDuration=%v sawPages=%v, want both true", sawDuration, sawPages)
	}
}
