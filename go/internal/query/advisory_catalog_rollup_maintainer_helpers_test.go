// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/advisory"
	reducerrollup "github.com/eshu-hq/eshu/go/internal/reducer/advisory/rollup"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/advisory/rollup"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// proveMaintainerLeaseContentionAndProducerConsumerHTTP discharges the
// contention and producer-consumer proof-matrix rows against real PG 18:
//   - Single-leader exclusion & post-expiry lease takeover on postgres.SharedIntentStore
//   - 60 dirty scopes (>= 50) produced concurrently across 5 producers while 3
//     Maintainer replicas contend on the partition lease and drain to 0
//   - End-to-end HTTP GET /api/v0/supply-chain/advisories read via
//     SupplyChainHandler + PostgresCatalogStore returning read_route="rollup"
func proveMaintainerLeaseContentionAndProducerConsumerHTTP(
	t *testing.T,
	ctx context.Context,
	rawDB *sql.DB,
	now time.Time,
) {
	t.Helper()

	sqlDB := postgres.SQLDB{DB: rawDB}
	leases := postgres.NewSharedIntentStore(sqlDB)
	rollupStore := rollup.NewStoreWithExecQueryer(sqlDB)
	rollupStore.BatchSize = 250

	if _, err := rollupStore.RunFullSweep(ctx); err != nil {
		t.Fatalf("pre-contention RunFullSweep: %v", err)
	}

	// 1. Single-leader exclusion + lease expiry takeover on real SharedIntentStore.
	claimed, err := leases.ClaimPartitionLease(ctx, reducerrollup.Domain, 0, 1, "replica-stale", 150*time.Millisecond)
	if err != nil || !claimed {
		t.Fatalf("stale ClaimPartitionLease = (%v, %v), want (true, nil)", claimed, err)
	}
	rivalClaimed, err := leases.ClaimPartitionLease(ctx, reducerrollup.Domain, 0, 1, "replica-b", time.Minute)
	if err != nil || rivalClaimed {
		t.Fatalf("rival ClaimPartitionLease while held = (%v, %v), want (false, nil)", rivalClaimed, err)
	}
	rivalMaint := reducerrollup.Maintainer{Store: rollupStore, LeaseManager: leases, LeaseOwner: "replica-b"}
	if more, err := rivalMaint.RunOnce(ctx); err != nil || more {
		t.Fatalf("rival Maintainer.RunOnce while held = (%v, %v), want (false, nil)", more, err)
	}
	time.Sleep(220 * time.Millisecond)
	takeoverClaimed, err := leases.ClaimPartitionLease(ctx, reducerrollup.Domain, 0, 1, "replica-b", time.Minute)
	if err != nil || !takeoverClaimed {
		t.Fatalf("post-expiry takeover ClaimPartitionLease = (%v, %v), want (true, nil)", takeoverClaimed, err)
	}
	if err := leases.ReleasePartitionLease(ctx, reducerrollup.Domain, 0, 1, "replica-b"); err != nil {
		t.Fatalf("ReleasePartitionLease after takeover: %v", err)
	}

	// 2. Concurrent producers (5 x 12 = 60 dirty scopes >= 50) + 3 Maintainer replicas.
	const (
		producerCount   = 5
		scopesPerWorker = 12
		totalScopes     = producerCount * scopesPerWorker
	)
	started := time.Now()
	var producersDone atomic.Bool
	var prodWG sync.WaitGroup
	errCh := make(chan error, 32)
	for p := 0; p < producerCount; p++ {
		workerID := p
		prodWG.Add(1)
		go func() {
			defer prodWG.Done()
			for j := 0; j < scopesPerWorker; j++ {
				scopeID := fmt.Sprintf("vuln-intel://proof/pc-%d-%02d", workerID, j)
				genID := fmt.Sprintf("generation:pc-%d-%02d", workerID, j)
				factID := fmt.Sprintf("pc-fact-%d-%02d", workerID, j)
				cveID := fmt.Sprintf("CVE-2026-77%d%02d", workerID, j)
				activateSingleCVEScope(t, ctx, rawDB, now, scopeID, genID, factID, cveID)
			}
		}()
	}

	var maintWG sync.WaitGroup
	var totalTicks atomic.Int64
	for r := 0; r < 3; r++ {
		owner := fmt.Sprintf("replica-%d", r)
		maintWG.Add(1)
		go func() {
			defer maintWG.Done()
			m := reducerrollup.Maintainer{
				Store:        rollupStore,
				LeaseManager: leases,
				LeaseOwner:   owner,
				LeaseTTL:     30 * time.Second,
			}
			for {
				more, runErr := m.RunOnce(ctx)
				if runErr != nil {
					errCh <- fmt.Errorf("%s RunOnce: %w", owner, runErr)
					return
				}
				totalTicks.Add(1)
				if more {
					continue
				}
				if producersDone.Load() {
					_, rem, depthErr := rollupStore.DirtyQueueDepth(ctx)
					if depthErr != nil {
						errCh <- fmt.Errorf("%s DirtyQueueDepth: %w", owner, depthErr)
						return
					}
					if rem == 0 {
						return
					}
				}
				time.Sleep(5 * time.Millisecond)
			}
		}()
	}

	prodWG.Wait()
	producersDone.Store(true)
	maintWG.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("producer-consumer contention error: %v", err)
	}
	elapsed := time.Since(started)
	if elapsed > 20*time.Second {
		t.Fatalf("producer-consumer drain exceeded 20s bound: %s", elapsed)
	}
	_, remaining, err := rollupStore.DirtyQueueDepth(ctx)
	if err != nil || remaining != 0 {
		t.Fatalf("DirtyQueueDepth after contention drain = (%d, %v), want (0, nil)", remaining, err)
	}

	// 3. End-to-end HTTP read via SupplyChainHandler -> PostgresCatalogStore (read_route="rollup").
	mr := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(mr))
	inst, err := telemetry.NewInstruments(mp.Meter("test-rollup-http"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	catStore := advisory.NewPostgresCatalogStoreWithReadModel(sqlDB, true)
	catStore.Instruments = inst

	directPage, err := catStore.ListAdvisoryCatalog(ctx, advisory.CatalogFilter{Query: "CVE-2026-77", Limit: totalScopes + 5})
	if err != nil {
		t.Fatalf("direct ListAdvisoryCatalog: %v", err)
	}
	if directPage.ReadRoute != advisory.CatalogReadRouteRollup {
		t.Fatalf("direct ReadRoute = %q, want %q", directPage.ReadRoute, advisory.CatalogReadRouteRollup)
	}
	if len(directPage.Rows) != totalScopes {
		t.Fatalf("direct rows = %d, want %d", len(directPage.Rows), totalScopes)
	}

	handler := &SupplyChainHandler{AdvisoryCatalog: catStore}
	mux := http.NewServeMux()
	handler.Mount(mux)
	req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v0/supply-chain/advisories?q=CVE-2026-77&limit=%d", totalScopes+5), nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("HTTP GET advisories status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Count      int                   `json:"count"`
		Truncated  bool                  `json:"truncated"`
		Advisories []advisory.CatalogRow `json:"advisories"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal HTTP response: %v", err)
	}
	if resp.Count != totalScopes || resp.Truncated || len(resp.Advisories) != totalScopes {
		t.Fatalf("HTTP response count=%d len=%d truncated=%v, want %d/%d/false",
			resp.Count, len(resp.Advisories), resp.Truncated, totalScopes, totalScopes)
	}
	if resp.Advisories[0].Key != "CVE-2026-77000" || resp.Advisories[totalScopes-1].Key != "CVE-2026-77411" {
		t.Fatalf("HTTP advisory key bounds = [%s .. %s], want [CVE-2026-77000 .. CVE-2026-77411]",
			resp.Advisories[0].Key, resp.Advisories[totalScopes-1].Key)
	}

	var rm metricdata.ResourceMetrics
	if err := mr.Collect(ctx, &rm); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	var rollupRouteHits, fallbackRouteHits int64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_advisory_catalog_read_route_total" {
				continue
			}
			for _, dp := range m.Data.(metricdata.Sum[int64]).DataPoints {
				if v, ok := dp.Attributes.Value("route"); ok {
					switch v.AsString() {
					case advisory.CatalogReadRouteRollup:
						rollupRouteHits += dp.Value
					case advisory.CatalogReadRouteLiveFallback:
						fallbackRouteHits += dp.Value
					}
				}
			}
		}
	}
	if rollupRouteHits != 2 || fallbackRouteHits != 0 {
		t.Fatalf("read_route_total rollup=%d fallback=%d, want 2/0", rollupRouteHits, fallbackRouteHits)
	}

	t.Logf("P1-3 contention/producer-consumer/HTTP PASS: %d dirty scopes drained across 5 producers & 3 replicas (%d ticks) in %s (%.1f scopes/s); HTTP 200 count=%d read_route=rollup (hits=%d)",
		totalScopes, totalTicks.Load(), elapsed.Round(time.Millisecond), float64(totalScopes)/elapsed.Seconds(), resp.Count, rollupRouteHits)
}
