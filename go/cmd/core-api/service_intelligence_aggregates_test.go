// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/query/entity"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// zeroRow answers every aggregate scan with zero counts and empty bucket maps.
type zeroRow struct{}

func (zeroRow) Scan(dest ...any) error {
	for i := range dest {
		switch target := dest[i].(type) {
		case *sql.NullInt64:
			*target = sql.NullInt64{Valid: true}
		case *[]byte:
			*target = []byte(`[]`)
		}
	}
	return nil
}

// countingReader is a read store whose single-row reads answer zero counts.
type countingReader struct{}

func (countingReader) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return nil, sql.ErrConnDone
}
func (countingReader) QueryRowContext(context.Context, string, ...any) db.Row { return zeroRow{} }
func (countingReader) BeginReadOnlySnapshot(context.Context) (db.ReadTransaction, error) {
	return nil, sql.ErrConnDone
}

// TestServiceIntelligenceAggregatesRecordTheirReads pins that the service
// intelligence report's aggregate store carries the instruments: a count through it
// increments eshu_dp_supply_chain_impact_read_route_total and records a duration
// sample for its route. Without them the report's route V reads (precise profile
// plus a workload, gate on) would be neither counted nor timed.
func TestServiceIntelligenceAggregatesRecordTheirReads(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	instruments, err := telemetry.NewInstruments(provider.Meter("service-intelligence-aggregates-test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	// Gate off: the legacy route needs no readiness probe, so the count is one
	// statement the zero-row reader answers.
	store := serviceIntelligenceAggregates(countingReader{}, false, nil, instruments)
	if _, err := store.CountSupplyChainImpactFindings(t.Context(), impact.AggregateFilter{DetectionProfile: impact.ProfilePrecise, WorkloadID: "workload:w"}); err != nil {
		t.Fatalf("count = %v", err)
	}
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect: %v", err)
	}
	seen := map[string]bool{}
	for _, scope := range rm.ScopeMetrics {
		for _, record := range scope.Metrics {
			if record.Name == "eshu_dp_supply_chain_impact_read_route_total" || record.Name == "eshu_dp_supply_chain_impact_read_duration_seconds" {
				seen[record.Name] = true
			}
		}
	}
	if len(seen) != 2 {
		t.Fatalf("recorded instruments %v, want both the route counter and the duration histogram", seen)
	}
}

type coreServiceIntelGraph struct {
	workloadID string
	name       string
}

func (g coreServiceIntelGraph) Run(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	if strings.Contains(cypher, "MATCH (w:Workload)") {
		if svc, _ := params["service_name"].(string); svc == g.name || svc == g.workloadID {
			return []map[string]any{g.workloadRow()}, nil
		}
		if wid, _ := params["workload_id"].(string); wid == g.workloadID {
			return []map[string]any{g.workloadRow()}, nil
		}
	}
	return nil, nil
}

func (g coreServiceIntelGraph) RunSingle(_ context.Context, cypher string, params map[string]any) (map[string]any, error) {
	if strings.Contains(cypher, "MATCH (w:Workload)") {
		if wid, _ := params["workload_id"].(string); wid == g.workloadID {
			return g.workloadRow(), nil
		}
	}
	return nil, nil
}

func (g coreServiceIntelGraph) workloadRow() map[string]any {
	return map[string]any{
		"id":          g.workloadID,
		"name":        g.name,
		"kind":        "service",
		"repo_id":     "",
		"repo_name":   "",
		"environment": "",
	}
}

type coreEmptyDriver struct{}

func (coreEmptyDriver) Open(string) (driver.Conn, error) {
	return nil, errors.New("coreEmptyDriver: use sql.OpenDB")
}

type coreRecordingConnector struct {
	mu      sync.Mutex
	queries []string
}

func (c *coreRecordingConnector) Connect(context.Context) (driver.Conn, error) {
	return &coreRecordingConn{connector: c}, nil
}

func (c *coreRecordingConnector) Driver() driver.Driver { return coreEmptyDriver{} }

func (c *coreRecordingConnector) record(query string) {
	c.mu.Lock()
	c.queries = append(c.queries, query)
	c.mu.Unlock()
}

func (c *coreRecordingConnector) recordedQueries() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]string, len(c.queries))
	copy(out, c.queries)
	return out
}

type coreRecordingConn struct {
	connector *coreRecordingConnector
}

var _ driver.QueryerContext = (*coreRecordingConn)(nil)

func (c *coreRecordingConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("coreRecordingConn: Prepare not supported")
}

func (c *coreRecordingConn) Close() error              { return nil }
func (c *coreRecordingConn) Begin() (driver.Tx, error) { return nil, errors.New("Begin not supported") }

func (c *coreRecordingConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	c.connector.record(query)
	return coreEmptyDriverRows{}, nil
}

type coreEmptyDriverRows struct{}

func (coreEmptyDriverRows) Columns() []string         { return []string{} }
func (coreEmptyDriverRows) Close() error              { return nil }
func (coreEmptyDriverRows) Next([]driver.Value) error { return io.EOF }

// TestMountCoreServiceIntelligenceWiresFindingsStoreAndInstruments proves
// mountCoreServiceIntelligence attaches the bounded PostgresFindingStore via
// WithFindingsStore and shares Instruments with it: serving GET
// /api/v0/services/{service}/intelligence-report issues
// impact.ListEOLFindingsQuery after the aggregate inventory read and emits two
// legacy route counter and duration samples (one aggregate, one findings).
func TestMountCoreServiceIntelligenceWiresFindingsStoreAndInstruments(t *testing.T) {
	t.Parallel()

	metricReader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(metricReader))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	instruments, err := telemetry.NewInstruments(provider.Meter("core-service-intel-wiring-test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}

	connector := &coreRecordingConnector{}
	rawDB := sql.OpenDB(connector)
	t.Cleanup(func() { _ = rawDB.Close() })

	// Nil router must remain a no-op.
	nilMux := http.NewServeMux()
	mountCoreServiceIntelligence(rawDB, nil, false, instruments)(nilMux, nil)

	mux := http.NewServeMux()
	router := &query.APIRouter{
		Entities: &entity.Handler{
			Neo4j:   coreServiceIntelGraph{workloadID: "workload:checkout", name: "checkout"},
			Profile: querycontract.ProfileProduction,
		},
	}
	mountCoreServiceIntelligence(rawDB, nil, false, instruments)(mux, router)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/services/checkout/intelligence-report", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET intelligence-report status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}

	sawFindingsQuery := false
	for _, q := range connector.recordedQueries() {
		if q == impact.ListEOLFindingsQuery {
			sawFindingsQuery = true
			break
		}
	}
	if !sawFindingsQuery {
		t.Fatalf("recorded SQL queries did not include impact.ListEOLFindingsQuery (WithFindingsStore missing); queries=%d", len(connector.recordedQueries()))
	}

	var rm metricdata.ResourceMetrics
	if err := metricReader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	var legacyRoutes int64
	var legacyDurations uint64
	for _, scope := range rm.ScopeMetrics {
		for _, record := range scope.Metrics {
			switch record.Name {
			case "eshu_dp_supply_chain_impact_read_route_total":
				sum, ok := record.Data.(metricdata.Sum[int64])
				if !ok {
					t.Fatalf("counter data = %T, want Sum[int64]", record.Data)
				}
				for _, pt := range sum.DataPoints {
					if route, _ := pt.Attributes.Value("route"); route.AsString() == "legacy" {
						legacyRoutes += pt.Value
					}
				}
			case "eshu_dp_supply_chain_impact_read_duration_seconds":
				hist, ok := record.Data.(metricdata.Histogram[float64])
				if !ok {
					t.Fatalf("histogram data = %T, want Histogram[float64]", record.Data)
				}
				for _, pt := range hist.DataPoints {
					if route, _ := pt.Attributes.Value("route"); route.AsString() == "legacy" {
						legacyDurations += pt.Count
					}
				}
			}
		}
	}
	if legacyRoutes != 2 {
		t.Fatalf("read_route_total{route=legacy} = %d, want 2 (aggregate + findings store)", legacyRoutes)
	}
	if legacyDurations != 2 {
		t.Fatalf("read_duration_seconds{route=legacy} count = %d, want 2 (aggregate + findings store)", legacyDurations)
	}
}
