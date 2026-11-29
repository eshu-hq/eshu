// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package advisory

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/advisory/rollup"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type scriptedCatalogReader struct {
	queries []string
	fn      func(call int, query string, args ...any) (db.Rows, error)
}

func (r *scriptedCatalogReader) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	r.queries = append(r.queries, query)
	return r.fn(len(r.queries), query, args...)
}

type singleBoolRows struct {
	val  bool
	done bool
}

func (r *singleBoolRows) Next() bool {
	if r.done {
		return false
	}
	r.done = true
	return true
}

func (r *singleBoolRows) Scan(dest ...any) error {
	*dest[0].(*bool) = r.val
	return nil
}

func (r *singleBoolRows) Err() error   { return nil }
func (r *singleBoolRows) Close() error { return nil }

type emptyCatalogRows struct{}

func (emptyCatalogRows) Next() bool        { return false }
func (emptyCatalogRows) Scan(...any) error { return nil }
func (emptyCatalogRows) Err() error        { return nil }
func (emptyCatalogRows) Close() error      { return nil }

type failingCatalogRows struct {
	nextCalls int
	scanErr   error
	rowsErr   error
}

func (r *failingCatalogRows) Next() bool {
	if r.scanErr != nil && r.nextCalls == 0 {
		r.nextCalls++
		return true
	}
	return false
}

func (r *failingCatalogRows) Scan(...any) error { return r.scanErr }
func (r *failingCatalogRows) Err() error        { return r.rowsErr }
func (r *failingCatalogRows) Close() error      { return nil }

func TestRollupSharedCTEConstantsMatchGHSANewestCopyByteForByte(t *testing.T) {
	t.Parallel()

	if rollup.GHSARFC3339Pattern != AdvisoryGHSARFC3339Pattern {
		t.Fatal("rollup.GHSARFC3339Pattern drifted from AdvisoryGHSARFC3339Pattern")
	}
	if rollup.GHSACopyNormExprSQL != advisoryGHSACopyNormSQL {
		t.Fatal("rollup.GHSACopyNormExprSQL drifted from advisoryGHSACopyNormSQL")
	}
	if rollup.GHSACopyModifiedExprSQL != advisoryGHSACopyModifiedSQL {
		t.Fatal("rollup.GHSACopyModifiedExprSQL drifted from advisoryGHSACopyModifiedSQL")
	}
	if rollup.GHSACopyRetractedExprSQL != advisoryGHSACopyRetractedSQL {
		t.Fatal("rollup.GHSACopyRetractedExprSQL drifted from advisoryGHSACopyRetractedSQL")
	}
	if rollup.GHSANewestCopyCTE != advisoryGHSANewestCopyCTE {
		t.Fatal("rollup.GHSANewestCopyCTE drifted from advisoryGHSANewestCopyCTE")
	}
	if rollup.GHSACopyKeepPredicate != advisoryGHSACopyKeepPredicate {
		t.Fatal("rollup.GHSACopyKeepPredicate drifted from advisoryGHSACopyKeepPredicate")
	}
}

func TestRollupReadEnabledDefaultsTrue(t *testing.T) {
	t.Parallel()

	for _, raw := range []string{"", " ", "true", "TRUE", "1", "yes", "on", "unknown"} {
		if !RollupReadEnabled(raw) {
			t.Fatalf("RollupReadEnabled(%q) = false, want true", raw)
		}
	}
	for _, raw := range []string{"false", "FALSE", "0", "no", "off", " f "} {
		if RollupReadEnabled(raw) {
			t.Fatalf("RollupReadEnabled(%q) = true, want false", raw)
		}
	}
}

func TestBuildCatalogRollupQueryContractMarkers(t *testing.T) {
	t.Parallel()

	unfilteredSQL, unfilteredArgs := BuildCatalogRollupQuery(CatalogFilter{Limit: 21})
	if strings.Contains(unfilteredSQL, "WHERE") || strings.Contains(unfilteredSQL, "prefix_keys") || strings.Contains(unfilteredSQL, "= '' OR") {
		t.Fatalf("unfiltered rollup query should have no WHERE or OR barriers:\n%s", unfilteredSQL)
	}
	if len(unfilteredArgs) != 1 || unfilteredArgs[0] != 21 {
		t.Fatalf("unfiltered args = %v, want [21]", unfilteredArgs)
	}

	filteredSQL, filteredArgs := BuildCatalogRollupQuery(CatalogFilter{
		Severity:  "CRITICAL",
		Ecosystem: "npm",
		Query:     "pkg:npm/lib-0001",
		KEVOnly:   true,
		AfterCVSS: 7.5,
		AfterKey:  "CVE-2026-01000",
		Limit:     21,
	})
	for _, marker := range []string{
		"WITH prefix_keys AS",
		"k.advisory_key ~>=~ $1 AND k.advisory_key ~<~ $2",
		"p.token_lower ~>=~ $3 AND p.token_lower ~<~ $4",
		"FROM advisory_catalog_rollup_packages AS p",
		"r.severity_label IS NOT NULL AND LOWER(r.severity_label) = LOWER($5)",
		"r.ecosystems @> ARRAY[LOWER(($6) COLLATE \"C\") COLLATE \"default\"]::text[]",
		"r.kev = TRUE",
		"r.cvss_score <= $7::numeric AND (r.cvss_score < $7::numeric OR r.advisory_key > $8)",
		"ORDER BY r.cvss_score DESC, r.advisory_key ASC",
		"LIMIT $9",
	} {
		if !strings.Contains(filteredSQL, marker) {
			t.Fatalf("filtered BuildCatalogRollupQuery missing marker %q:\n%s", marker, filteredSQL)
		}
	}
	if strings.Contains(filteredSQL, "= '' OR") || strings.Contains(filteredSQL, "= FALSE OR") {
		t.Fatalf("filtered BuildCatalogRollupQuery must not emit generic-plan OR barriers:\n%s", filteredSQL)
	}
	if len(filteredArgs) != 9 || filteredArgs[0] != "PKG:NPM/LIB-0001" || filteredArgs[1] != "PKG:NPM/LIB-0002" || filteredArgs[2] != "pkg:npm/lib-0001" || filteredArgs[3] != "pkg:npm/lib-0002" {
		t.Fatalf("filtered args = %v", filteredArgs)
	}

	wildcardSQL, wildcardArgs := BuildCatalogRollupQuery(CatalogFilter{Query: "CVE-2026-950_", Limit: 10})
	if !strings.Contains(wildcardSQL, "LIKE UPPER($1) || '%'") || !strings.Contains(wildcardSQL, "LIKE LOWER($1) || '%'") {
		t.Fatalf("wildcard query must preserve LIKE semantics:\n%s", wildcardSQL)
	}
	if len(wildcardArgs) != 2 || wildcardArgs[0] != "CVE-2026-950_" || wildcardArgs[1] != 10 {
		t.Fatalf("wildcard args = %v", wildcardArgs)
	}

	ecoSQL, ecoArgs := BuildCatalogRollupQuery(CatalogFilter{Ecosystem: "erlang", Limit: 21})
	if !strings.Contains(ecoSQL, "WITH eco_matches AS MATERIALIZED") {
		t.Fatalf("ecosystem-only rollup query must keep load-bearing AS MATERIALIZED boundary for generic-plan GIN engagement:\n%s", ecoSQL)
	}
	if len(ecoArgs) != 2 || ecoArgs[0] != "erlang" || ecoArgs[1] != 21 {
		t.Fatalf("eco args = %v", ecoArgs)
	}
}

func TestPostgresCatalogStoreAutoSwitchRoutingAndTelemetry(t *testing.T) {
	t.Parallel()

	newInstruments := func(t *testing.T) (*telemetry.Instruments, *sdkmetric.ManualReader) {
		t.Helper()
		mr := sdkmetric.NewManualReader()
		mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(mr))
		inst, err := telemetry.NewInstruments(mp.Meter("test"))
		if err != nil {
			t.Fatalf("NewInstruments: %v", err)
		}
		return inst, mr
	}

	routeCount := func(t *testing.T, mr *sdkmetric.ManualReader, route string) int64 {
		t.Helper()
		var rm metricdata.ResourceMetrics
		if err := mr.Collect(context.Background(), &rm); err != nil {
			t.Fatalf("Collect: %v", err)
		}
		for _, sm := range rm.ScopeMetrics {
			for _, m := range sm.Metrics {
				if m.Name != "eshu_dp_advisory_catalog_read_route_total" {
					continue
				}
				sum := m.Data.(metricdata.Sum[int64])
				for _, dp := range sum.DataPoints {
					if v, ok := dp.Attributes.Value("route"); ok && v.AsString() == route {
						return dp.Value
					}
				}
			}
		}
		return 0
	}

	t.Run("routes to rollup when ready", func(t *testing.T) {
		t.Parallel()
		inst, mr := newInstruments(t)
		reader := &scriptedCatalogReader{
			fn: func(call int, query string, _ ...any) (db.Rows, error) {
				if call == 1 {
					return &singleBoolRows{val: true}, nil
				}
				return emptyCatalogRows{}, nil
			},
		}
		store := NewPostgresCatalogStoreWithReadModel(reader, true)
		store.Instruments = inst
		page, err := store.ListAdvisoryCatalog(context.Background(), CatalogFilter{Limit: 10})
		if err != nil {
			t.Fatalf("ListAdvisoryCatalog: %v", err)
		}
		if page.ReadRoute != CatalogReadRouteRollup {
			t.Fatalf("ReadRoute = %q, want %q", page.ReadRoute, CatalogReadRouteRollup)
		}
		wantRollupSQL, _ := BuildCatalogRollupQuery(CatalogFilter{Limit: 10})
		if len(reader.queries) != 2 || reader.queries[1] != wantRollupSQL {
			t.Fatalf("queries = %d, second = %q; want rollup query %q", len(reader.queries), reader.queries[len(reader.queries)-1], wantRollupSQL)
		}
		if got := routeCount(t, mr, CatalogReadRouteRollup); got != 1 {
			t.Fatalf("read_route_total{route=rollup} = %d, want 1", got)
		}
	})

	t.Run("falls back to live when unready", func(t *testing.T) {
		t.Parallel()
		inst, mr := newInstruments(t)
		reader := &scriptedCatalogReader{
			fn: func(call int, _ string, _ ...any) (db.Rows, error) {
				if call == 1 {
					return &singleBoolRows{val: false}, nil
				}
				return emptyCatalogRows{}, nil
			},
		}
		store := NewPostgresCatalogStoreWithReadModel(reader, true)
		store.Instruments = inst
		page, err := store.ListAdvisoryCatalog(context.Background(), CatalogFilter{Limit: 10})
		if err != nil {
			t.Fatalf("ListAdvisoryCatalog: %v", err)
		}
		if page.ReadRoute != CatalogReadRouteLiveFallback {
			t.Fatalf("ReadRoute = %q, want %q", page.ReadRoute, CatalogReadRouteLiveFallback)
		}
		if len(reader.queries) != 2 || reader.queries[1] != ListCatalogQuery {
			t.Fatalf("second query did not fall back to ListCatalogQuery")
		}
		if got := routeCount(t, mr, CatalogReadRouteLiveFallback); got != 1 {
			t.Fatalf("read_route_total{route=live_fallback} = %d, want 1", got)
		}
	})

	t.Run("falls back to live on 42P01 undefined table", func(t *testing.T) {
		t.Parallel()
		inst, mr := newInstruments(t)
		reader := &scriptedCatalogReader{
			fn: func(call int, _ string, _ ...any) (db.Rows, error) {
				if call == 1 {
					return nil, &pgconn.PgError{Code: "42P01", Message: "undefined table"}
				}
				return emptyCatalogRows{}, nil
			},
		}
		store := NewPostgresCatalogStoreWithReadModel(reader, true)
		store.Instruments = inst
		page, err := store.ListAdvisoryCatalog(context.Background(), CatalogFilter{Limit: 10, Severity: "CRITICAL"})
		if err != nil {
			t.Fatalf("ListAdvisoryCatalog: %v", err)
		}
		if page.ReadRoute != CatalogReadRouteLiveFallback {
			t.Fatalf("ReadRoute = %q, want %q", page.ReadRoute, CatalogReadRouteLiveFallback)
		}
		if len(reader.queries) != 2 || reader.queries[1] != ListCatalogFilteredQuery {
			t.Fatalf("second query did not fall back to ListCatalogFilteredQuery")
		}
		if got := routeCount(t, mr, CatalogReadRouteLiveFallback); got != 1 {
			t.Fatalf("read_route_total{route=live_fallback} = %d, want 1", got)
		}
	})

	t.Run("uses live_forced when rollup disabled", func(t *testing.T) {
		t.Parallel()
		inst, mr := newInstruments(t)
		reader := &scriptedCatalogReader{
			fn: func(_ int, _ string, _ ...any) (db.Rows, error) {
				return emptyCatalogRows{}, nil
			},
		}
		store := NewPostgresCatalogStoreWithReadModel(reader, false)
		store.Instruments = inst
		page, err := store.ListAdvisoryCatalog(context.Background(), CatalogFilter{Limit: 10})
		if err != nil {
			t.Fatalf("ListAdvisoryCatalog: %v", err)
		}
		if page.ReadRoute != CatalogReadRouteLiveForced {
			t.Fatalf("ReadRoute = %q, want %q", page.ReadRoute, CatalogReadRouteLiveForced)
		}
		if len(reader.queries) != 1 || reader.queries[0] != ListCatalogQuery {
			t.Fatalf("expected single live query without state check, got %d queries", len(reader.queries))
		}
		if got := routeCount(t, mr, CatalogReadRouteLiveForced); got != 1 {
			t.Fatalf("read_route_total{route=live_forced} = %d, want 1", got)
		}
	})

	t.Run("propagates non-42P01 readiness errors", func(t *testing.T) {
		t.Parallel()
		wantErr := errors.New("db unavailable")
		reader := &scriptedCatalogReader{
			fn: func(_ int, _ string, _ ...any) (db.Rows, error) {
				return nil, wantErr
			},
		}
		store := NewPostgresCatalogStoreWithReadModel(reader, true)
		_, err := store.ListAdvisoryCatalog(context.Background(), CatalogFilter{Limit: 10})
		if !errors.Is(err, wantErr) {
			t.Fatalf("err = %v, want %v", err, wantErr)
		}
	})

	t.Run("preserves ReadRoute on rows.Scan error", func(t *testing.T) {
		t.Parallel()
		wantErr := errors.New("scan column boom")
		reader := &scriptedCatalogReader{
			fn: func(call int, _ string, _ ...any) (db.Rows, error) {
				if call == 1 {
					return &singleBoolRows{val: true}, nil
				}
				return &failingCatalogRows{scanErr: wantErr}, nil
			},
		}
		store := NewPostgresCatalogStoreWithReadModel(reader, true)
		page, err := store.ListAdvisoryCatalog(context.Background(), CatalogFilter{Limit: 10})
		if !errors.Is(err, wantErr) {
			t.Fatalf("err = %v, want %v", err, wantErr)
		}
		if page.ReadRoute != CatalogReadRouteRollup {
			t.Fatalf("ReadRoute = %q, want %q on scan error", page.ReadRoute, CatalogReadRouteRollup)
		}
	})

	t.Run("preserves ReadRoute on rows.Err error", func(t *testing.T) {
		t.Parallel()
		wantErr := errors.New("stream truncated boom")
		reader := &scriptedCatalogReader{
			fn: func(call int, _ string, _ ...any) (db.Rows, error) {
				if call == 1 {
					return &singleBoolRows{val: true}, nil
				}
				return &failingCatalogRows{rowsErr: wantErr}, nil
			},
		}
		store := NewPostgresCatalogStoreWithReadModel(reader, true)
		page, err := store.ListAdvisoryCatalog(context.Background(), CatalogFilter{Limit: 10})
		if !errors.Is(err, wantErr) {
			t.Fatalf("err = %v, want %v", err, wantErr)
		}
		if page.ReadRoute != CatalogReadRouteRollup {
			t.Fatalf("ReadRoute = %q, want %q on rows.Err", page.ReadRoute, CatalogReadRouteRollup)
		}
	})
}
