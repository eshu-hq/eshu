// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package serviceintelhttp

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract/packet"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
	"github.com/eshu-hq/eshu/go/internal/serviceintel"
)

func matchesFindingEOL(row impact.FindingRow) bool {
	return (row.EOLRisk != nil && row.EOLRisk.Status != "") || strings.HasPrefix(row.AdvisoryID, "eol:")
}

func filterFakeFindingRows(rows []impact.FindingRow, filter impact.FindingFilter) []impact.FindingRow {
	filtered := make([]impact.FindingRow, 0, len(rows))
	for _, row := range rows {
		if filter.DetectionProfile != "" && row.DetectionProfile != filter.DetectionProfile {
			continue
		}
		if filter.OnlyEOL && !matchesFindingEOL(row) {
			continue
		}
		if filter.AfterFindingID != "" && row.FindingID <= filter.AfterFindingID {
			continue
		}
		filtered = append(filtered, row)
	}
	slices.SortFunc(filtered, func(a, b impact.FindingRow) int {
		return strings.Compare(a.FindingID, b.FindingID)
	})
	if filter.Limit > 0 && len(filtered) > filter.Limit {
		filtered = filtered[:filter.Limit]
	}
	return filtered
}

type fakeFindingsLister struct {
	rows        []impact.FindingRow
	filters     []impact.FindingFilter
	gotFilter   impact.FindingFilter
	pagedByPage [][]impact.FindingRow
}

func (f *fakeFindingsLister) ListSupplyChainImpactFindings(_ context.Context, filter impact.FindingFilter) ([]impact.FindingRow, error) {
	f.gotFilter = filter
	f.filters = append(f.filters, filter)
	if len(f.pagedByPage) > 0 {
		idx := len(f.filters) - 1
		if idx < len(f.pagedByPage) {
			return filterFakeFindingRows(f.pagedByPage[idx], filter), nil
		}
		return nil, nil
	}
	return filterFakeFindingRows(f.rows, filter), nil
}

type stubLimitQueryer struct {
	sentinel  error
	calls     int
	lastQuery string
}

func (s *stubLimitQueryer) QueryContext(_ context.Context, query string, _ ...any) (*sql.Rows, error) {
	s.calls++
	s.lastQuery = query
	return nil, s.sentinel
}

func TestDurableSupplyChainEvidenceSourceSurfacesEOLRisks(t *testing.T) {
	t.Parallel()

	agg := &fakeSupplyChainAggregateStore{
		rows: []impact.InventoryRow{{Value: "affected_exact", Count: 1}},
	}
	findings := &fakeFindingsLister{
		rows: []impact.FindingRow{
			{
				FindingID:        "f-seam-precise-cve",
				DetectionProfile: impact.ProfilePrecise,
				EOLRisk: &packet.EOLRisk{
					Status:            "eol",
					Cycle:             "2",
					EOLDate:           "2013-07-31",
					MaintenanceStatus: "unmaintained",
					Product:           "seam",
					Vendor:            "redhat",
					Reason:            "JBoss Seam 2.x is unmaintained",
				},
			},
		},
	}

	source := NewDurableSupplyChainEvidenceSource(agg, nil).WithFindingsStore(findings)
	inv, err := source.SupplyChainInventoryForWorkload(context.Background(), "wl:legacy")
	if err != nil {
		t.Fatalf("SupplyChainInventoryForWorkload() error = %v", err)
	}
	if _, ok := inv["eol_risks"]; !ok {
		t.Fatalf("inventory missing eol_risks: %+v", inv)
	}
	sec := serviceintel.FromSupplyChainInventory(inv, serviceintel.ReportSubject{ServiceName: "legacy"}, nil)
	if len(sec.EOLRisks) != 1 || sec.EOLRisks[0].Product != "seam" {
		t.Fatalf("sec.EOLRisks = %+v, want seam eol from precise profile", sec.EOLRisks)
	}
	if findings.gotFilter.DetectionProfile != "" {
		t.Fatalf("findings DetectionProfile = %q, want empty string so precise-profile CVE findings with eol_risk are returned", findings.gotFilter.DetectionProfile)
	}
	if !findings.gotFilter.OnlyEOL {
		t.Fatalf("findings OnlyEOL = false, want true")
	}
	if findings.gotFilter.Limit <= 0 || findings.gotFilter.Limit > 200 {
		t.Fatalf("findings Limit = %d, want 1..200", findings.gotFilter.Limit)
	}
}

func TestDurableSupplyChainEvidenceSourcePassesRealPostgresLimitAndPaginates(t *testing.T) {
	t.Parallel()

	agg := &fakeSupplyChainAggregateStore{
		rows: []impact.InventoryRow{{Value: "affected_exact", Count: 1}},
	}

	for _, winners := range []bool{false, true} {
		sentinel := errors.New("db reached after limit check")
		queryer := &stubLimitQueryer{sentinel: sentinel}
		pgStore := impact.NewPostgresFindingStoreWithReadModel(queryer, winners)
		_, err := NewDurableSupplyChainEvidenceSource(agg, nil).
			WithFindingsStore(pgStore).
			SupplyChainInventoryForWorkload(context.Background(), "wl:legacy")
		if !errors.Is(err, sentinel) {
			t.Fatalf("winners=%v real PostgresFindingStore validation rejected filter before DB query: err = %v, want %v", winners, err, sentinel)
		}
		if queryer.calls != 1 {
			t.Fatalf("winners=%v queryer calls = %d, want 1", winners, queryer.calls)
		}
		if !strings.Contains(queryer.lastQuery, "eol_risk") {
			t.Fatalf("winners=%v query missing EOL predicate:\n%s", winners, queryer.lastQuery)
		}
	}

	page1 := make([]impact.FindingRow, serviceIntelEOLFindingsPageSize)
	for i := range page1 {
		page1[i] = impact.FindingRow{
			FindingID: fmt.Sprintf("f-%03d", i),
			EOLRisk: &packet.EOLRisk{
				Status:  "eol",
				Cycle:   "2",
				Product: "seam",
				Vendor:  "redhat",
			},
		}
	}
	page2 := []impact.FindingRow{
		{
			FindingID:        "f-200",
			DetectionProfile: impact.ProfilePrecise,
			EOLRisk: &packet.EOLRisk{
				Status:            "eol",
				Cycle:             "8.5",
				EOLDate:           "2024-03-31",
				MaintenanceStatus: "eol",
				Product:           "tomcat",
				Vendor:            "apache",
				Reason:            "Apache Tomcat 8.5 EOL",
			},
		},
	}
	paged := &fakeFindingsLister{pagedByPage: [][]impact.FindingRow{page1, page2}}
	inv, err := NewDurableSupplyChainEvidenceSource(agg, nil).
		WithFindingsStore(paged).
		SupplyChainInventoryForWorkload(context.Background(), "wl:paged")
	if err != nil {
		t.Fatalf("paginated load error = %v", err)
	}
	if len(paged.filters) != 2 {
		t.Fatalf("pagination calls = %d, want 2", len(paged.filters))
	}
	if paged.filters[1].AfterFindingID != "f-199" {
		t.Fatalf("page 2 cursor = %q, want f-199", paged.filters[1].AfterFindingID)
	}
	risks, _ := inv["eol_risks"].([]packet.EOLRisk)
	if len(risks) != 2 || risks[1].Product != "tomcat" {
		t.Fatalf("paginated eol_risks = %+v, want [seam, tomcat]", risks)
	}
}

func TestDurableSupplyChainEvidenceSourceMarksEOLTruncationAtMaxPages(t *testing.T) {
	t.Parallel()

	agg := &fakeSupplyChainAggregateStore{
		rows: []impact.InventoryRow{{Value: "affected_exact", Count: 1}},
	}
	pages := make([][]impact.FindingRow, serviceIntelEOLFindingsMaxPages)
	for p := 0; p < serviceIntelEOLFindingsMaxPages; p++ {
		page := make([]impact.FindingRow, serviceIntelEOLFindingsPageSize)
		for i := 0; i < serviceIntelEOLFindingsPageSize; i++ {
			page[i] = impact.FindingRow{
				FindingID: fmt.Sprintf("f-%02d-%03d", p, i),
				EOLRisk: &packet.EOLRisk{
					Status:  "eol",
					Product: "tomcat",
					Vendor:  "apache",
					Cycle:   "8.5",
				},
			}
		}
		pages[p] = page
	}
	lister := &fakeFindingsLister{pagedByPage: pages}
	inv, err := NewDurableSupplyChainEvidenceSource(agg, nil).
		WithFindingsStore(lister).
		SupplyChainInventoryForWorkload(context.Background(), "wl:eol-trunc")
	if err != nil {
		t.Fatalf("SupplyChainInventoryForWorkload() error = %v", err)
	}
	if truncated, _ := inv["truncated"].(bool); !truncated {
		t.Fatalf("inventory[truncated] = %v, want true when %d full %d-row pages are hit",
			inv["truncated"], serviceIntelEOLFindingsMaxPages, serviceIntelEOLFindingsPageSize)
	}
}

func TestDurableSupplyChainEvidenceSourceSkipsOver2000NonEOLFindingsWithOnlyEOL(t *testing.T) {
	t.Parallel()

	agg := &fakeSupplyChainAggregateStore{
		rows: []impact.InventoryRow{{Value: "affected_exact", Count: 2501}},
	}
	rows := make([]impact.FindingRow, 0, 2501)
	for i := 0; i < 2500; i++ {
		rows = append(rows, impact.FindingRow{
			FindingID: fmt.Sprintf("f-%04d", i),
			CVEID:     fmt.Sprintf("CVE-2026-%04d", i),
		})
	}
	rows = append(rows, impact.FindingRow{
		FindingID:  "f-2500-eol",
		AdvisoryID: "eol:java:8",
		EOLRisk: &packet.EOLRisk{
			Status:            "eol",
			Cycle:             "8",
			EOLDate:           "2026-03-31",
			MaintenanceStatus: "eol",
			Product:           "java",
			Vendor:            "oracle",
			Reason:            "Oracle JDK 8 EOL",
		},
	})
	findings := &fakeFindingsLister{rows: rows}

	inv, err := NewDurableSupplyChainEvidenceSource(agg, nil).
		WithFindingsStore(findings).
		SupplyChainInventoryForWorkload(context.Background(), "wl:large")
	if err != nil {
		t.Fatalf("SupplyChainInventoryForWorkload() error = %v", err)
	}
	if truncated, _ := inv["truncated"].(bool); truncated {
		t.Fatalf("inventory[truncated] = true, want false because non-EOL CVEs are filtered server-side")
	}
	if len(findings.filters) != 1 || !findings.filters[0].OnlyEOL {
		t.Fatalf("filters = %+v, want single page with OnlyEOL=true", findings.filters)
	}
	sec := serviceintel.FromSupplyChainInventory(inv, serviceintel.ReportSubject{ServiceName: "large"}, nil)
	if len(sec.EOLRisks) != 1 || sec.EOLRisks[0].Product != "java" || sec.EOLRisks[0].Cycle != "8" {
		t.Fatalf("sec.EOLRisks = %+v, want [java 8 eol]", sec.EOLRisks)
	}
}
