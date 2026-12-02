// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"reflect"
	"testing"
)

// TestScopedWritePublishesStampedFindingsOnly pins the #9779 writer rule: a
// scoped write upserts findings for stamped CVEs and drops everything else
// before the transaction, so rows outside the stamp are never republished.
func TestScopedWritePublishesStampedFindingsOnly(t *testing.T) {
	t.Parallel()

	write := SupplyChainImpactWrite{
		ScopeID:      "scope:s",
		GenerationID: "gen",
		ScopedCVEIDs: []string{"CVE-2026-9001"},
		Findings: []SupplyChainImpactFinding{
			{CVEID: "CVE-2026-9001", PackageID: "pkg-a"},
			{CVEID: "CVE-2026-9002", PackageID: "pkg-b"},
			{CVEID: "", PackageID: "pkg-c"},
		},
		FencingToken: 7,
	}
	got := filterSupplyChainImpactFindingsForScope(write)
	want := []SupplyChainImpactFinding{{CVEID: "CVE-2026-9001", PackageID: "pkg-a"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("scoped findings = %+v, want %+v", got, want)
	}
	full := write
	full.ScopedCVEIDs = nil
	if got := filterSupplyChainImpactFindingsForScope(full); !reflect.DeepEqual(got, write.Findings) {
		t.Fatalf("full findings = %+v, want everything", got)
	}
}

// TestDerivedCVEIDsCoversWritesAndRetractions pins the #9740 disjoint input:
// every written row plus every row the retraction will tombstone, so the
// fan-out never mistakes a touched copy for untouched.
func TestDerivedCVEIDsCoversWritesAndRetractions(t *testing.T) {
	t.Parallel()

	rows := []changedRow{
		{factID: "new-a", stableKey: "k-a", digest: "d1", cveID: "CVE-2026-9001"},
		{factID: "same-b", stableKey: "k-b", digest: "d-same", cveID: "CVE-2026-9002"},
	}
	stored := []storedFinding{
		{factID: "same-b", generationID: "gen", stableKey: "k-b", digest: "d-same", cveID: "CVE-2026-9002"},
		{factID: "gone-c", generationID: "gen", stableKey: "k-c", digest: "d-old", cveID: "CVE-2026-9003"},
		{factID: "fresh-c", generationID: "gen", stableKey: "k-d", digest: "d-new", cveID: "CVE-2026-9004", fencingToken: 9},
	}
	got := derivedCVEIDs(rows, stored, "gen", 7, true, nil)
	want := []string{"CVE-2026-9001", "CVE-2026-9002", "CVE-2026-9003"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("derived = %v, want %v (written plus retracted, fresher-token row excluded)", got, want)
	}
	if got := derivedCVEIDs(rows, stored, "gen", 7, false, nil); !reflect.DeepEqual(got, []string{"CVE-2026-9001", "CVE-2026-9002"}) {
		t.Fatalf("derived without retract = %v, want written only", got)
	}
	// A scoped pass's meta is already stamp-filtered by the writer; the
	// scope below restricts the retracted side only: the out-of-stamp
	// stored row is never tombstoned and must not be reported.
	scopedRows := []changedRow{
		{factID: "new-a", stableKey: "k-a", digest: "d1", cveID: "CVE-2026-9001"},
	}
	scopedStored := []storedFinding{
		{factID: "other", generationID: "gen", stableKey: "k-x", digest: "dx", cveID: "CVE-2026-9001"},
		{factID: "outside", generationID: "gen", stableKey: "k-y", digest: "dy", cveID: "CVE-2026-9002"},
	}
	if got := derivedCVEIDs(scopedRows, scopedStored, "gen", 7, true, []string{"CVE-2026-9001"}); !reflect.DeepEqual(got, []string{"CVE-2026-9001"}) {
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

	storedWithIdentity := func(w SupplyChainImpactWrite, f SupplyChainImpactFinding) fakeStoredFinding {
		row := storedLike(w, f)
		row.advisoryID = f.AdvisoryID
		row.members = append([]string(nil), f.AdvisoryGroupMembers...)
		row.identityDigest = identityDigestOf(supplyChainImpactTypedPayload(w, f))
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
			if result.StaleCopyRepairs != (StaleCopyRepairs{}) {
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

	mkStored := func(gen string) []storedFinding {
		return []storedFinding{
			{
				factID: "f-stamped", generationID: gen, stableKey: "k-stamped",
				digest: "d-stamped", cveID: "CVE-2026-9001", advisoryID: "GHSA-9001",
				fencingToken: 5, members: []string{"CVE-2026-9001"},
			},
			{
				factID: "f-other", generationID: gen, stableKey: "k-other",
				digest: "d-other", cveID: "CVE-2026-9002", advisoryID: "GHSA-9002",
				fencingToken: 5, members: []string{"CVE-2026-9002", "GHSA-9002"},
			},
			{
				factID: "f-cveless", generationID: gen, stableKey: "k-cveless",
				digest: "d-cveless", cveID: "", advisoryID: "GHSA-cveless",
				fencingToken: 5, members: []string{"GHSA-cveless"},
			},
		}
	}

	unchangedStamped := changedRow{
		factID: "f-stamped", stableKey: "k-stamped", digest: "d-stamped",
		cveID: "CVE-2026-9001", advisoryID: "GHSA-9001", members: []string{"CVE-2026-9001"},
	}
	modifiedStamped := changedRow{
		factID: "f-stamped", stableKey: "k-stamped", digest: "d-stamped-v2",
		cveID: "CVE-2026-9001", advisoryID: "GHSA-9001", members: []string{"CVE-2026-9001"},
	}
	newStamped := changedRow{
		factID: "f-new", stableKey: "k-new", digest: "d-new",
		cveID: "CVE-2026-9003", advisoryID: "GHSA-9003", members: []string{"CVE-2026-9003"},
	}

	tests := []struct {
		name        string
		rows        []changedRow
		scoped      []string
		wantChanged []string
		wantTouched []string
	}{
		{
			name:        "unchanged stamped row with out-of-stamp CVE and CVE-less rows",
			rows:        []changedRow{unchangedStamped},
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
			rows:        []changedRow{modifiedStamped},
			scoped:      []string{"CVE-2026-9001"},
			wantChanged: []string{"CVE-2026-9001"},
			wantTouched: []string{"CVE-2026-9001"},
		},
		{
			name:        "new stamped row reports change and excludes out-of-stamp rows",
			rows:        []changedRow{unchangedStamped, newStamped},
			scoped:      []string{"CVE-2026-9001", "CVE-2026-9003"},
			wantChanged: []string{"CVE-2026-9003"},
			wantTouched: []string{"CVE-2026-9003"},
		},
		{
			name:        "full pass retires all absent rows including CVE-less",
			rows:        []changedRow{unchangedStamped},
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
				gotChanged := changedCVEIDs(tc.rows, stored, "gen-cur", 7, true, tc.scoped)
				if !reflect.DeepEqual(gotChanged, tc.wantChanged) {
					t.Errorf("changedCVEIDs = %v, want %v", gotChanged, tc.wantChanged)
				}
				gotTouched := touchedGroupIDs(tc.rows, stored, "gen-cur", 7, true, tc.scoped)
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

	mkStored := func(gen string) []storedFinding {
		return []storedFinding{
			{
				factID: "f-stamped", generationID: gen, stableKey: "k-stamped",
				digest: "d-stamped", cveID: "CVE-2026-9001", advisoryID: "GHSA-9001",
				fencingToken: 5, members: []string{"CVE-2026-9001"},
			},
			{
				factID: "f-other", generationID: gen, stableKey: "k-other",
				digest: "d-other", cveID: "CVE-2026-9002", advisoryID: "GHSA-9002",
				fencingToken: 5, members: []string{"CVE-2026-9002"},
			},
			{
				factID: "f-cveless", generationID: gen, stableKey: "k-cveless",
				digest: "d-cveless", cveID: "", advisoryID: "GHSA-cveless",
				fencingToken: 5, members: []string{"GHSA-cveless"},
			},
		}
	}

	unchangedStamped := changedRow{
		factID: "f-stamped", stableKey: "k-stamped", digest: "d-stamped",
		cveID: "CVE-2026-9001", advisoryID: "GHSA-9001", members: []string{"CVE-2026-9001"},
	}
	memberRefreshedStamped := changedRow{
		factID: "f-stamped", stableKey: "k-stamped", digest: "d-stamped-v2",
		cveID: "CVE-2026-9001", advisoryID: "GHSA-9001", members: []string{"CVE-2026-9001", "GHSA-9001"},
	}

	tests := []struct {
		name   string
		rows   []changedRow
		scoped []string
		want   RekeyReport
	}{
		{
			name:   "unchanged stamped row stays silent despite out-of-stamp rows",
			rows:   []changedRow{unchangedStamped},
			scoped: []string{"CVE-2026-9001"},
			want:   RekeyReport{},
		},
		{
			name:   "genuinely retired stamped row reports retire_only for stamp only",
			rows:   nil,
			scoped: []string{"CVE-2026-9001"},
			want: RekeyReport{
				Outcome:    RekeyOutcomeRetireOnly,
				Groups:     []string{"CVE-2026-9001"},
				Tombstoned: 1,
				Count:      true,
			},
		},
		{
			name:   "member-only refresh on stamped row stays member_only",
			rows:   []changedRow{memberRefreshedStamped},
			scoped: []string{"CVE-2026-9001"},
			want: RekeyReport{
				Outcome:  RekeyOutcomeMemberOnly,
				Groups:   []string{"CVE-2026-9001"},
				Findings: 1,
				Count:    true,
			},
		},
		{
			name:   "full pass retires all absent groups including CVE-less",
			rows:   []changedRow{unchangedStamped},
			scoped: nil,
			want: RekeyReport{
				Outcome:    RekeyOutcomeRetireOnly,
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
				got := reportRekeyIdentity(tc.rows, mkStored(baseline.storedGen), "gen-cur", 7, true, tc.scoped)
				if !reflect.DeepEqual(got, tc.want) {
					t.Fatalf("reportRekeyIdentity = %+v, want %+v", got, tc.want)
				}
			})
		}
	}
}
