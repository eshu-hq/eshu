// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"strings"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/advisory"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// catalogRollupAdmissionStore is a guarded read store stub that answers the
// advisory_catalog_rollup_state readiness probe with a scripted ready flag
// and every other statement with empty rows, so each catalog route through
// the D6 admission is observable without a database.
type catalogRollupAdmissionStore struct {
	queries []string
	ready   bool
}

func (s *catalogRollupAdmissionStore) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	s.queries = append(s.queries, query)
	if strings.Contains(query, "advisory_catalog_rollup_state") {
		return &catalogRollupAdmissionReadyRows{val: s.ready}, nil
	}
	return catalogRollupAdmissionEmptyRows{}, nil
}

func (s *catalogRollupAdmissionStore) QueryRowContext(context.Context, string, ...any) db.Row {
	return successSupplyWireRow{}
}

func (s *catalogRollupAdmissionStore) BeginReadOnlySnapshot(context.Context) (db.ReadTransaction, error) {
	return successSupplyWireTx{}, nil
}

type catalogRollupAdmissionReadyRows struct {
	val  bool
	done bool
}

func (r *catalogRollupAdmissionReadyRows) Next() bool {
	if r.done {
		return false
	}
	r.done = true
	return true
}

func (r *catalogRollupAdmissionReadyRows) Scan(dest ...any) error {
	*dest[0].(*bool) = r.val
	return nil
}

func (r *catalogRollupAdmissionReadyRows) Err() error   { return nil }
func (r *catalogRollupAdmissionReadyRows) Close() error { return nil }

type catalogRollupAdmissionEmptyRows struct{}

func (catalogRollupAdmissionEmptyRows) Next() bool        { return false }
func (catalogRollupAdmissionEmptyRows) Scan(...any) error { return nil }
func (catalogRollupAdmissionEmptyRows) Err() error        { return nil }
func (catalogRollupAdmissionEmptyRows) Close() error      { return nil }

var _ db.ReadStore = (*catalogRollupAdmissionStore)(nil)

// catalogRollupAdmissionRouteCount reads
// eshu_dp_advisory_catalog_read_route_total for one route, asserting the
// production telemetry contract (counter name plus the single route label
// the catalog store records in recordReadRoute).
func catalogRollupAdmissionRouteCount(t *testing.T, reader *sdkmetric.ManualReader, route string) int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	for _, scope := range rm.ScopeMetrics {
		for _, record := range scope.Metrics {
			if record.Name != "eshu_dp_advisory_catalog_read_route_total" {
				continue
			}
			sum, ok := record.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("counter data = %T, want Sum[int64]", record.Data)
			}
			for _, point := range sum.DataPoints {
				if point.Attributes.Len() != 1 {
					t.Fatalf("datapoint attributes = %d, want 1 (route)", point.Attributes.Len())
				}
				if v, ok := point.Attributes.Value("route"); ok && v.AsString() == route {
					return point.Value
				}
			}
		}
	}
	return 0
}

// TestSupplyChainReadAdmissionRoutesCatalogThroughRollupReadModel pins all
// three catalog routes through the D6 admission (#12329): the admission must
// carry the rollup read-model flag to the catalog port the way it already
// carries the winners flag to the impact ports, matching both live satellite
// paths (serve_router.go, cmd/eshu-local-api wiring_handlers.go).
func TestSupplyChainReadAdmissionRoutesCatalogThroughRollupReadModel(t *testing.T) {
	t.Parallel()

	filter := advisory.CatalogFilter{Limit: 10}
	wantRollupSQL, _ := advisory.BuildCatalogRollupQuery(filter)

	for _, tc := range []struct {
		name               string
		readFromRollup     bool
		rollupReady        bool
		wantRoute          string
		wantQueries        int
		probesRollupState  bool
		wantSecondQuerySQL string
	}{
		{
			name:               "rollup ready serves rollup",
			readFromRollup:     true,
			rollupReady:        true,
			wantRoute:          advisory.CatalogReadRouteRollup,
			wantQueries:        2,
			probesRollupState:  true,
			wantSecondQuerySQL: wantRollupSQL,
		},
		{
			name:               "rollup unready falls back to live",
			readFromRollup:     true,
			rollupReady:        false,
			wantRoute:          advisory.CatalogReadRouteLiveFallback,
			wantQueries:        2,
			probesRollupState:  true,
			wantSecondQuerySQL: advisory.ListCatalogQuery,
		},
		{
			name:               "rollup disabled forces live without a readiness probe",
			readFromRollup:     false,
			rollupReady:        true,
			wantRoute:          advisory.CatalogReadRouteLiveForced,
			wantQueries:        1,
			probesRollupState:  false,
			wantSecondQuerySQL: advisory.ListCatalogQuery,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			instruments, reader := supplyWireInstrumentsHarness(t)
			store := &catalogRollupAdmissionStore{ready: tc.rollupReady}
			admission := NewSupplyChainReadAdmissionWithReadStore(store, true, tc.readFromRollup, nil, instruments)
			if admission == nil {
				t.Fatal("NewSupplyChainReadAdmissionWithReadStore() = nil, want a SupplyChainReadAdmission")
			}
			impl, ok := admission.(*supplyChainReadAdmission)
			if !ok {
				t.Fatalf("admission = %T, want *supplyChainReadAdmission", admission)
			}
			catalog, ok := impl.CatalogStore.(advisory.PostgresCatalogStore)
			if !ok {
				t.Fatalf("CatalogStore = %T, want advisory.PostgresCatalogStore", impl.CatalogStore)
			}
			if catalog.ReadFromRollup != tc.readFromRollup {
				t.Fatalf("CatalogStore.ReadFromRollup = %v, want %v", catalog.ReadFromRollup, tc.readFromRollup)
			}

			page, err := admission.ListAdvisoryCatalog(context.Background(), filter)
			if err != nil {
				t.Fatalf("ListAdvisoryCatalog: %v", err)
			}
			if page.ReadRoute != tc.wantRoute {
				t.Fatalf("ReadRoute = %q, want %q", page.ReadRoute, tc.wantRoute)
			}
			if len(store.queries) != tc.wantQueries {
				t.Fatalf("issued %d queries %v, want %d", len(store.queries), store.queries, tc.wantQueries)
			}
			probed := false
			for _, q := range store.queries {
				if strings.Contains(q, "advisory_catalog_rollup_state") {
					probed = true
				}
			}
			if probed != tc.probesRollupState {
				t.Fatalf("readiness probe issued = %v, want %v (queries %v)", probed, tc.probesRollupState, store.queries)
			}
			if last := store.queries[len(store.queries)-1]; last != tc.wantSecondQuerySQL {
				t.Fatalf("serving query mismatch:\n got: %.120s\nwant: %.120s", last, tc.wantSecondQuerySQL)
			}
			if got := catalogRollupAdmissionRouteCount(t, reader, tc.wantRoute); got != 1 {
				t.Fatalf("read_route_total{route=%q} = %d, want 1", tc.wantRoute, got)
			}
		})
	}
}

// TestSupplyChainReadAdmissionCatalogRollupParityWithSatellites proves the
// admission flag plumbing matches live satellite wiring identically: it builds
// the live core satellite router through BuildCoreRouter (serve_router.go) with
// each representative ESHU_ADVISORY_CATALOG_ROLLUP_READ_ENABLED value and
// asserts that NewSupplyChainReadAdmissionWithReadStore yields the exact same
// ReadFromRollup setting as router.SupplyChain.AdvisoryCatalog. Package
// cmd/eshu-local-api/wiring_handlers.go cannot be imported from internal/query
// and uses the same advisory.RollupReadEnabled(getenv(advisory.RollupReadEnv))
// call.
func TestSupplyChainReadAdmissionCatalogRollupParityWithSatellites(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		env  string
		want bool
	}{
		{env: "", want: true},
		{env: "true", want: true},
		{env: "1", want: true},
		{env: "bogus", want: true},
		{env: "false", want: false},
		{env: "0", want: false},
		{env: "off", want: false},
	} {
		t.Run("env="+tc.env, func(t *testing.T) {
			t.Parallel()

			router, err := BuildCoreRouter(CoreServeDeps{
				Profile: ProfileProduction,
				Getenv: func(key string) string {
					if key == advisory.RollupReadEnv {
						return tc.env
					}
					return ""
				},
			})
			if err != nil {
				t.Fatalf("BuildCoreRouter(env=%q) error = %v", tc.env, err)
			}
			if router.SupplyChain == nil {
				t.Fatalf("BuildCoreRouter(env=%q).SupplyChain = nil", tc.env)
			}
			routerCatalog, ok := router.SupplyChain.AdvisoryCatalog.(advisory.PostgresCatalogStore)
			if !ok {
				t.Fatalf("router.SupplyChain.AdvisoryCatalog = %T, want advisory.PostgresCatalogStore", router.SupplyChain.AdvisoryCatalog)
			}

			admission := NewSupplyChainReadAdmissionWithReadStore(successSupplyWireStore{}, true, advisory.RollupReadEnabled(tc.env), nil, nil)
			if admission == nil {
				t.Fatalf("NewSupplyChainReadAdmissionWithReadStore(env=%q) = nil", tc.env)
			}
			catalog, ok := admission.(*supplyChainReadAdmission).CatalogStore.(advisory.PostgresCatalogStore)
			if !ok {
				t.Fatalf("CatalogStore = %T, want advisory.PostgresCatalogStore", admission.(*supplyChainReadAdmission).CatalogStore)
			}
			if catalog.ReadFromRollup != routerCatalog.ReadFromRollup {
				t.Fatalf("CatalogStore.ReadFromRollup = %v, router.SupplyChain.AdvisoryCatalog.ReadFromRollup = %v for env %q",
					catalog.ReadFromRollup, routerCatalog.ReadFromRollup, tc.env)
			}
			if catalog.ReadFromRollup != tc.want {
				t.Fatalf("CatalogStore.ReadFromRollup = %v, want %v for env %q", catalog.ReadFromRollup, tc.want, tc.env)
			}
		})
	}
}
