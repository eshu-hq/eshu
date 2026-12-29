// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package writer

import (
	"fmt"
	"reflect"
	"testing"
)

// The #10411 touched-group set: coalesced (cve_id if non-blank, else
// advisory_id, trimmed) over the rows a pass changed, including the
// stored rows it retracts and the prior side of a row it rewrites under
// a different group. ChangedCVEIDs and the fan-out are untouched by it;
// these tests pin only the additive set.
func TestTouchedGroupIDs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		rows    []ChangedRow
		stored  []StoredFinding
		retract bool
		want    []string
	}{
		{
			name: "grouped row keys on its CVE",
			rows: []ChangedRow{
				{FactID: "a", StableKey: "k-a", Digest: "d1", CveID: "CVE-2026-0001", AdvisoryID: "GHSA-a"},
			},
			want: []string{"CVE-2026-0001"},
		},
		{
			name: "CVE-less row keys on its advisory id",
			rows: []ChangedRow{
				{FactID: "a", StableKey: "k-a", Digest: "d1", CveID: " ", AdvisoryID: " DEBIAN-CVE-2026-0001 "},
			},
			want: []string{"DEBIAN-CVE-2026-0001"},
		},
		{
			name: "row with neither id names no group",
			rows: []ChangedRow{
				{FactID: "a", StableKey: "k-a", Digest: "d1"},
			},
			want: nil,
		},
		{
			name: "unchanged rewrite touches nothing",
			rows: []ChangedRow{
				{FactID: "same", StableKey: "k-a", Digest: "d-same", CveID: "CVE-2026-0001", AdvisoryID: "GHSA-a"},
			},
			stored: []StoredFinding{
				{FactID: "same", GenerationID: "gen", StableKey: "k-a", Digest: "d-same", CveID: "CVE-2026-0001", AdvisoryID: "GHSA-a"},
			},
			want: nil,
		},
		{
			name: "changed row touches the old group as well as the new",
			rows: []ChangedRow{
				{FactID: "same", StableKey: "k-a", Digest: "d-new", CveID: "CVE-2026-0002", AdvisoryID: "GHSA-b"},
			},
			stored: []StoredFinding{
				{FactID: "same", GenerationID: "gen", StableKey: "k-a", Digest: "d-old", CveID: "CVE-2026-0001", AdvisoryID: "GHSA-a"},
			},
			want: []string{"CVE-2026-0001", "CVE-2026-0002"},
		},
		{
			name: "retracted stored row touches its advisory-keyed group",
			rows: []ChangedRow{
				{FactID: "kept", StableKey: "k-a", Digest: "d1", CveID: "CVE-2026-0001"},
			},
			stored: []StoredFinding{
				{FactID: "kept", GenerationID: "gen", StableKey: "k-a", Digest: "d0", CveID: "CVE-2026-0001"},
				{FactID: "gone", GenerationID: "gen", StableKey: "k-b", Digest: "d2", AdvisoryID: "DSA-6000-1"},
			},
			retract: true,
			want:    []string{"CVE-2026-0001", "DSA-6000-1"},
		},
		{
			name: "partial pass retracts nothing and proves no removal",
			rows: []ChangedRow{
				{FactID: "kept", StableKey: "k-a", Digest: "d1", CveID: "CVE-2026-0001"},
			},
			stored: []StoredFinding{
				{FactID: "kept", GenerationID: "gen", StableKey: "k-a", Digest: "d0", CveID: "CVE-2026-0001"},
				{FactID: "gone", GenerationID: "gen", StableKey: "k-b", Digest: "d2", AdvisoryID: "DSA-6000-1"},
			},
			retract: false,
			want:    []string{"CVE-2026-0001"},
		},
		{
			name: "first pass judges the previous generation by stable key",
			rows: []ChangedRow{
				{FactID: "new", StableKey: "k-a", Digest: "d1", AdvisoryID: "GHSA-new"},
			},
			stored: []StoredFinding{
				{FactID: "prior-a", GenerationID: "prior", StableKey: "k-a", Digest: "d0", AdvisoryID: "GHSA-old"},
				{FactID: "prior-b", GenerationID: "prior", StableKey: "k-b", Digest: "d2", CveID: "CVE-2026-0009"},
			},
			retract: true,
			want:    []string{"CVE-2026-0009", "GHSA-new", "GHSA-old"},
		},
		{
			name: "row a fresher fencing token protects is not a retraction",
			rows: []ChangedRow{
				{FactID: "kept", StableKey: "k-a", Digest: "d1", CveID: "CVE-2026-0001"},
			},
			stored: []StoredFinding{
				{FactID: "kept", GenerationID: "gen", StableKey: "k-a", Digest: "d0", CveID: "CVE-2026-0001"},
				{FactID: "fresh", GenerationID: "gen", StableKey: "k-b", Digest: "d2", CveID: "CVE-2026-0002", FencingToken: 9},
			},
			retract: true,
			want:    []string{"CVE-2026-0001"},
		},
		{
			name: "standalone eol findings name no advisory group",
			rows: []ChangedRow{
				{FactID: "eol-1", StableKey: "k-eol-1", Digest: "d1", AdvisoryID: "eol:nodejs:18"},
				{FactID: "eol-2", StableKey: "k-eol-2", Digest: "d2", AdvisoryID: "eol:python:3.12"},
			},
			stored: []StoredFinding{
				{FactID: "eol-old", GenerationID: "gen", StableKey: "k-eol-old", Digest: "d0", AdvisoryID: "eol:nodejs:20"},
			},
			retract: true,
			want:    nil,
		},
		{
			name: "CVE and GHSA findings still enqueue alongside standalone eol findings",
			rows: []ChangedRow{
				{FactID: "cve-1", StableKey: "k-cve-1", Digest: "d1", CveID: "CVE-2026-0001", AdvisoryID: "GHSA-a"},
				{FactID: "ghsa-1", StableKey: "k-ghsa-1", Digest: "d2", AdvisoryID: "GHSA-b"},
				{FactID: "eol-1", StableKey: "k-eol-1", Digest: "d3", AdvisoryID: "eol:nodejs:18"},
			},
			want: []string{"CVE-2026-0001", "GHSA-b"},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			got := TouchedGroupIDs(test.rows, test.stored, "gen", 7, test.retract, nil)
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("touchedGroupIDs = %v, want %v", got, test.want)
			}
		})
	}
}

// BenchmarkTouchedGroupIDs measures the additive per-pass cost the
// touched-group set adds next to changedCVEIDs over the same rows: one
// extra linear pass with map inserts, no I/O.
func BenchmarkTouchedGroupIDs(b *testing.B) {
	const n = 1000
	rows := make([]ChangedRow, 0, n)
	stored := make([]StoredFinding, 0, n)
	for i := range n {
		id := fmt.Sprintf("%04d", i)
		rows = append(rows, ChangedRow{
			FactID: "f" + id, StableKey: "k" + id, Digest: "d-new",
			CveID: "CVE-2026-0001", AdvisoryID: "GHSA-a",
		})
		stored = append(stored, StoredFinding{
			FactID: "f" + id, GenerationID: "gen", StableKey: "k" + id, Digest: "d-old",
			CveID: "CVE-2026-0001", AdvisoryID: "GHSA-a",
		})
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		_ = TouchedGroupIDs(rows, stored, "gen", 7, true, nil)
	}
}

// BenchmarkChangedCVEIDsBaseline is the pre-#10411 change-set cost over
// the same shape, so the touched-group overhead reads against the work
// the writer already paid every pass.
func BenchmarkChangedCVEIDsBaseline(b *testing.B) {
	const n = 1000
	rows := make([]ChangedRow, 0, n)
	stored := make([]StoredFinding, 0, n)
	for i := range n {
		id := fmt.Sprintf("%04d", i)
		rows = append(rows, ChangedRow{
			FactID: "f" + id, StableKey: "k" + id, Digest: "d-new", CveID: "CVE-2026-0001",
		})
		stored = append(stored, StoredFinding{
			FactID: "f" + id, GenerationID: "gen", StableKey: "k" + id, Digest: "d-old", CveID: "CVE-2026-0001",
		})
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		_ = ChangedCVEIDs(rows, stored, "gen", 7, true, nil)
	}
}

func TestCoalescedFindingGroupID(t *testing.T) {
	t.Parallel()
	tests := []struct {
		cveID      string
		advisoryID string
		want       string
	}{
		{cveID: "CVE-2026-0001", advisoryID: "GHSA-a", want: "CVE-2026-0001"},
		{cveID: " CVE-2026-0001 ", advisoryID: "GHSA-a", want: "CVE-2026-0001"},
		{cveID: "", advisoryID: "GHSA-a", want: "GHSA-a"},
		{cveID: "  ", advisoryID: " GHSA-a ", want: "GHSA-a"},
		{cveID: "", advisoryID: "", want: ""},
		{cveID: "", advisoryID: "eol:nodejs:18", want: ""},
		{cveID: "  ", advisoryID: " eol:python:3.12 ", want: ""},
		{cveID: "", advisoryID: "EOL:java:8", want: ""},
		{cveID: "", advisoryID: "eol:seam", want: ""},
		{cveID: "CVE-2026-0001", advisoryID: "eol:nodejs:18", want: "CVE-2026-0001"},
		{cveID: "", advisoryID: "eole-2026-0001", want: "eole-2026-0001"},
	}
	for _, test := range tests {
		if got := coalescedFindingGroupID(test.cveID, test.advisoryID); got != test.want {
			t.Fatalf("coalescedFindingGroupID(%q, %q) = %q, want %q", test.cveID, test.advisoryID, got, test.want)
		}
	}
}
