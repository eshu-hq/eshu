// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package writer_test

import (
	"context"
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"

	scwriter "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/writer"
)

// TestScopedWritePublishesStampedFindingsOnly pins the #9779 writer rule: a
// scoped write upserts findings for stamped CVEs and drops everything else
// before the transaction, so rows outside the stamp are never republished.
func TestScopedWritePublishesStampedFindingsOnly(t *testing.T) {
	t.Parallel()

	write := scwriter.SupplyChainImpactWrite{
		ScopeID:      "scope:s",
		GenerationID: "gen",
		ScopedCVEIDs: []string{"CVE-2026-9001"},
		Findings: []finding.SupplyChainImpactFinding{
			{CVEID: "CVE-2026-9001", PackageID: "pkg-a"},
			{CVEID: "CVE-2026-9002", PackageID: "pkg-b"},
			{CVEID: "", PackageID: "pkg-c"},
		},
		FencingToken: 7,
	}
	got := scwriter.FilterSupplyChainImpactFindingsForScope(write)
	want := []finding.SupplyChainImpactFinding{{CVEID: "CVE-2026-9001", PackageID: "pkg-a"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("scoped findings = %+v, want %+v", got, want)
	}
	full := write
	full.ScopedCVEIDs = nil
	if got := scwriter.FilterSupplyChainImpactFindingsForScope(full); !reflect.DeepEqual(got, write.Findings) {
		t.Fatalf("full findings = %+v, want everything", got)
	}
}

// TestDerivedCVEIDsCoversWritesAndRetractions pins the #9740 disjoint input:
// every written row plus every row the retraction will tombstone, so the
// fan-out never mistakes a touched copy for untouched.
func TestDerivedCVEIDsCoversWritesAndRetractions(t *testing.T) {
	t.Parallel()

	rows := []scwriter.ChangedRow{
		{FactID: "new-a", StableKey: "k-a", Digest: "d1", CveID: "CVE-2026-9001"},
		{FactID: "same-b", StableKey: "k-b", Digest: "d-same", CveID: "CVE-2026-9002"},
	}
	stored := []scwriter.StoredFinding{
		{FactID: "same-b", GenerationID: "gen", StableKey: "k-b", Digest: "d-same", CveID: "CVE-2026-9002"},
		{FactID: "gone-c", GenerationID: "gen", StableKey: "k-c", Digest: "d-old", CveID: "CVE-2026-9003"},
		{FactID: "fresh-c", GenerationID: "gen", StableKey: "k-d", Digest: "d-new", CveID: "CVE-2026-9004", FencingToken: 9},
	}
	got := scwriter.DerivedCVEIDs(rows, stored, "gen", 7, true, nil)
	want := []string{"CVE-2026-9001", "CVE-2026-9002", "CVE-2026-9003"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("derived = %v, want %v (written plus retracted, fresher-token row excluded)", got, want)
	}
	if got := scwriter.DerivedCVEIDs(rows, stored, "gen", 7, false, nil); !reflect.DeepEqual(got, []string{"CVE-2026-9001", "CVE-2026-9002"}) {
		t.Fatalf("derived without retract = %v, want written only", got)
	}
	// A scoped pass's meta is already stamp-filtered by the writer; the
	// scope below restricts the retracted side only: the out-of-stamp
	// stored row is never tombstoned and must not be reported.
	scopedRows := []scwriter.ChangedRow{
		{FactID: "new-a", StableKey: "k-a", Digest: "d1", CveID: "CVE-2026-9001"},
	}
	scopedStored := []scwriter.StoredFinding{
		{FactID: "other", GenerationID: "gen", StableKey: "k-x", Digest: "dx", CveID: "CVE-2026-9001"},
		{FactID: "outside", GenerationID: "gen", StableKey: "k-y", Digest: "dy", CveID: "CVE-2026-9002"},
	}
	if got := scwriter.DerivedCVEIDs(scopedRows, scopedStored, "gen", 7, true, []string{"CVE-2026-9001"}); !reflect.DeepEqual(got, []string{"CVE-2026-9001"}) {
		t.Fatalf("scoped derived = %v, want the stamp only: rows outside it are never tombstoned", got)
	}
}

// TestScopedWriteExcludesUntouchedOutOfStampRowsEndToEnd pins #11978 end to
// end through PostgresSupplyChainImpactWriter: a complete scoped pass with an
// unchanged stamped row and untouched out-of-stamp stored rows (both CVE-keyed
// and CVE-less advisory-only) must report empty ChangedCVEIDs, TouchedGroupIDs,
// IdentityChangedCVEIDs, IdentityTouchedGroupIDs, silent Rekey, zero
// StaleCopyRepairs, and make zero Owed writes.
func TestScopedWriteExcludesUntouchedOutOfStampRowsEndToEnd(t *testing.T) {
	t.Parallel()

	stamped := changedTestFinding("CVE-2026-9001")
	stamped.AdvisoryID = "GHSA-9001"
	stamped.AdvisoryGroupMembers = []string{"CVE-2026-9001"}

	outOfStamp := changedTestFinding("CVE-2026-9002")
	outOfStamp.PackageID = "pkg:npm/other"
	outOfStamp.AdvisoryID = "GHSA-9002"
	outOfStamp.AdvisoryGroupMembers = []string{"CVE-2026-9002"}

	cveLess := changedTestFinding("")
	cveLess.PackageID = "pkg:npm/cveless"
	cveLess.AdvisoryID = "GHSA-out-of-stamp"
	cveLess.AdvisoryGroupMembers = []string{"GHSA-out-of-stamp"}

	storedWithIdentity := func(w scwriter.SupplyChainImpactWrite, f finding.SupplyChainImpactFinding) fakeStoredFinding {
		row := storedLike(w, f)
		row.advisoryID = f.AdvisoryID
		row.members = append([]string(nil), f.AdvisoryGroupMembers...)
		row.identityDigest = scwriter.IdentityDigestOf(scwriter.SupplyChainImpactTypedPayload(w, f))
		return row
	}

	for _, tc := range []struct {
		name  string
		prior bool
	}{
		{name: "rerun own-generation baseline", prior: false},
		{name: "first-pass prior-generation baseline", prior: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			write := changedTestWrite(stamped)
			write.ScopedCVEIDs = []string{"CVE-2026-9001"}
			owed := &fakeOwedRecorder{}
			write.Owed = owed

			baselineWrite := write
			if tc.prior {
				baselineWrite.GenerationID = "generation-prior"
			}
			writer, beginner := changedTestWriter()
			beginner.state.stored = []fakeStoredFinding{
				storedWithIdentity(baselineWrite, stamped),
				storedWithIdentity(baselineWrite, outOfStamp),
				storedWithIdentity(baselineWrite, cveLess),
			}

			result, err := writer.WriteSupplyChainImpactFindings(context.Background(), write)
			if err != nil {
				t.Fatalf("WriteSupplyChainImpactFindings() error = %v", err)
			}
			if len(result.ChangedCVEIDs) != 0 {
				t.Errorf("ChangedCVEIDs = %v, want empty", result.ChangedCVEIDs)
			}
			if len(result.TouchedGroupIDs) != 0 {
				t.Errorf("TouchedGroupIDs = %v, want empty", result.TouchedGroupIDs)
			}
			if len(result.IdentityChangedCVEIDs) != 0 {
				t.Errorf("IdentityChangedCVEIDs = %v, want empty", result.IdentityChangedCVEIDs)
			}
			if len(result.IdentityTouchedGroupIDs) != 0 {
				t.Errorf("IdentityTouchedGroupIDs = %v, want empty", result.IdentityTouchedGroupIDs)
			}
			if result.Rekey.Count || result.Rekey.Outcome != "" || len(result.Rekey.Groups) != 0 || result.Rekey.Tombstoned != 0 {
				t.Errorf("Rekey = %+v, want silent zero report", result.Rekey)
			}
			if result.StaleCopyRepairs != (scwriter.StaleCopyRepairs{}) {
				t.Errorf("StaleCopyRepairs = %+v, want zero", result.StaleCopyRepairs)
			}
			if owed.calls != 0 {
				t.Errorf("Owed recorder calls = %d, want 0", owed.calls)
			}
		})
	}
}

// TestScopedChangedAndTouchedGroupIDs pins #11978 for changedCVEIDs and
// touchedGroupIDs across both rerun (own-generation) and first-pass
// (prior-generation) baselines:
// (a) unchanged stamped row + untouched out-of-stamp CVE & CVE-less rows -> empty
// (b) genuinely retired stamped row -> reported, out-of-stamp excluded
// (c) modified/new stamped row -> reported, out-of-stamp excluded
// (d) full pass (scoped == nil) -> unchanged full-pass semantics (retires all absent rows including CVE-less).
func TestScopedChangedAndTouchedGroupIDs(t *testing.T) {
	t.Parallel()

	mkStored := func(gen string) []scwriter.StoredFinding {
		return []scwriter.StoredFinding{
			{
				FactID: "f-stamped", GenerationID: gen, StableKey: "k-stamped",
				Digest: "d-stamped", CveID: "CVE-2026-9001", AdvisoryID: "GHSA-9001",
				FencingToken: 5, Members: []string{"CVE-2026-9001"},
			},
			{
				FactID: "f-other", GenerationID: gen, StableKey: "k-other",
				Digest: "d-other", CveID: "CVE-2026-9002", AdvisoryID: "GHSA-9002",
				FencingToken: 5, Members: []string{"CVE-2026-9002", "GHSA-9002"},
			},
			{
				FactID: "f-cveless", GenerationID: gen, StableKey: "k-cveless",
				Digest: "d-cveless", CveID: "", AdvisoryID: "GHSA-cveless",
				FencingToken: 5, Members: []string{"GHSA-cveless"},
			},
		}
	}

	unchangedStamped := scwriter.ChangedRow{
		FactID: "f-stamped", StableKey: "k-stamped", Digest: "d-stamped",
		CveID: "CVE-2026-9001", AdvisoryID: "GHSA-9001", Members: []string{"CVE-2026-9001"},
	}
	modifiedStamped := scwriter.ChangedRow{
		FactID: "f-stamped", StableKey: "k-stamped", Digest: "d-stamped-v2",
		CveID: "CVE-2026-9001", AdvisoryID: "GHSA-9001", Members: []string{"CVE-2026-9001"},
	}
	newStamped := scwriter.ChangedRow{
		FactID: "f-new", StableKey: "k-new", Digest: "d-new",
		CveID: "CVE-2026-9003", AdvisoryID: "GHSA-9003", Members: []string{"CVE-2026-9003"},
	}

	tests := []struct {
		name        string
		rows        []scwriter.ChangedRow
		scoped      []string
		wantChanged []string
		wantTouched []string
	}{
		{
			name:        "unchanged stamped row with out-of-stamp CVE and CVE-less rows",
			rows:        []scwriter.ChangedRow{unchangedStamped},
			scoped:      []string{"CVE-2026-9001"},
			wantChanged: nil,
			wantTouched: nil,
		},
		{
			name:        "genuinely retired stamped row excludes out-of-stamp rows",
			rows:        nil,
			scoped:      []string{"CVE-2026-9001"},
			wantChanged: []string{"CVE-2026-9001"},
			wantTouched: []string{"CVE-2026-9001"},
		},
		{
			name:        "modified stamped row reports change and excludes out-of-stamp rows",
			rows:        []scwriter.ChangedRow{modifiedStamped},
			scoped:      []string{"CVE-2026-9001"},
			wantChanged: []string{"CVE-2026-9001"},
			wantTouched: []string{"CVE-2026-9001"},
		},
		{
			name:        "new stamped row reports change and excludes out-of-stamp rows",
			rows:        []scwriter.ChangedRow{unchangedStamped, newStamped},
			scoped:      []string{"CVE-2026-9001", "CVE-2026-9003"},
			wantChanged: []string{"CVE-2026-9003"},
			wantTouched: []string{"CVE-2026-9003"},
		},
		{
			name:        "full pass retires all absent rows including CVE-less",
			rows:        []scwriter.ChangedRow{unchangedStamped},
			scoped:      nil,
			wantChanged: []string{"CVE-2026-9002", "GHSA-9002", "GHSA-cveless"},
			wantTouched: []string{"CVE-2026-9002", "GHSA-cveless"},
		},
	}

	for _, baseline := range []struct {
		name      string
		storedGen string
	}{
		{name: "rerun-own", storedGen: "gen-cur"},
		{name: "first-pass-prior", storedGen: "gen-prior"},
	} {
		for _, tc := range tests {
			t.Run(baseline.name+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				stored := mkStored(baseline.storedGen)
				gotChanged := scwriter.ChangedCVEIDs(tc.rows, stored, "gen-cur", 7, true, tc.scoped)
				if !reflect.DeepEqual(gotChanged, tc.wantChanged) {
					t.Errorf("changedCVEIDs = %v, want %v", gotChanged, tc.wantChanged)
				}
				gotTouched := scwriter.TouchedGroupIDs(tc.rows, stored, "gen-cur", 7, true, tc.scoped)
				if !reflect.DeepEqual(gotTouched, tc.wantTouched) {
					t.Errorf("touchedGroupIDs = %v, want %v", gotTouched, tc.wantTouched)
				}
			})
		}
	}
}

// TestScopedReportRekeyIdentity pins #11978 for reportRekeyIdentity: out-of-stamp
// stored rows (both CVE-keyed and CVE-less) must never trigger retire_only or
// pollute RekeyReport.Groups/Tombstoned on a scoped pass, while genuine in-stamp
// retirements, member-only refreshes, and full passes keep their exact semantics.
func TestScopedReportRekeyIdentity(t *testing.T) {
	t.Parallel()

	mkStored := func(gen string) []scwriter.StoredFinding {
		return []scwriter.StoredFinding{
			{
				FactID: "f-stamped", GenerationID: gen, StableKey: "k-stamped",
				Digest: "d-stamped", CveID: "CVE-2026-9001", AdvisoryID: "GHSA-9001",
				FencingToken: 5, Members: []string{"CVE-2026-9001"},
			},
			{
				FactID: "f-other", GenerationID: gen, StableKey: "k-other",
				Digest: "d-other", CveID: "CVE-2026-9002", AdvisoryID: "GHSA-9002",
				FencingToken: 5, Members: []string{"CVE-2026-9002"},
			},
			{
				FactID: "f-cveless", GenerationID: gen, StableKey: "k-cveless",
				Digest: "d-cveless", CveID: "", AdvisoryID: "GHSA-cveless",
				FencingToken: 5, Members: []string{"GHSA-cveless"},
			},
		}
	}

	unchangedStamped := scwriter.ChangedRow{
		FactID: "f-stamped", StableKey: "k-stamped", Digest: "d-stamped",
		CveID: "CVE-2026-9001", AdvisoryID: "GHSA-9001", Members: []string{"CVE-2026-9001"},
	}
	memberRefreshedStamped := scwriter.ChangedRow{
		FactID: "f-stamped", StableKey: "k-stamped", Digest: "d-stamped-v2",
		CveID: "CVE-2026-9001", AdvisoryID: "GHSA-9001", Members: []string{"CVE-2026-9001", "GHSA-9001"},
	}

	tests := []struct {
		name   string
		rows   []scwriter.ChangedRow
		scoped []string
		want   scwriter.RekeyReport
	}{
		{
			name:   "unchanged stamped row stays silent despite out-of-stamp rows",
			rows:   []scwriter.ChangedRow{unchangedStamped},
			scoped: []string{"CVE-2026-9001"},
			want:   scwriter.RekeyReport{},
		},
		{
			name:   "genuinely retired stamped row reports retire_only for stamp only",
			rows:   nil,
			scoped: []string{"CVE-2026-9001"},
			want: scwriter.RekeyReport{
				Outcome:    scwriter.RekeyOutcomeRetireOnly,
				Groups:     []string{"CVE-2026-9001"},
				Tombstoned: 1,
				Count:      true,
			},
		},
		{
			name:   "member-only refresh on stamped row stays member_only",
			rows:   []scwriter.ChangedRow{memberRefreshedStamped},
			scoped: []string{"CVE-2026-9001"},
			want: scwriter.RekeyReport{
				Outcome:  scwriter.RekeyOutcomeMemberOnly,
				Groups:   []string{"CVE-2026-9001"},
				Findings: 1,
				Count:    true,
			},
		},
		{
			name:   "full pass retires all absent groups including CVE-less",
			rows:   []scwriter.ChangedRow{unchangedStamped},
			scoped: nil,
			want: scwriter.RekeyReport{
				Outcome:    scwriter.RekeyOutcomeRetireOnly,
				Groups:     []string{"CVE-2026-9002", "GHSA-cveless"},
				Tombstoned: 2,
				Count:      true,
			},
		},
	}

	for _, baseline := range []struct {
		name      string
		storedGen string
	}{
		{name: "rerun-own", storedGen: "gen-cur"},
		{name: "first-pass-prior", storedGen: "gen-prior"},
	} {
		for _, tc := range tests {
			t.Run(baseline.name+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				got := scwriter.ReportRekeyIdentity(tc.rows, mkStored(baseline.storedGen), "gen-cur", 7, true, tc.scoped)
				if !reflect.DeepEqual(got, tc.want) {
					t.Fatalf("reportRekeyIdentity = %+v, want %+v", got, tc.want)
				}
			})
		}
	}
}
