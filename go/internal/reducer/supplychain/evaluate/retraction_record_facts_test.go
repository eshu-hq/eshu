// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate_test

import (
	"reflect"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/findingtest"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
)

// The tests in this file pin arbiter ruling 9914-retract: a record is retracted as a
// whole, so a fact of a retracted record reads as that record does, whichever cve fact
// it paired with and whatever order the facts arrive in.

const (
	recordScope = "vuln-intel://ubuntu/feed"
	recordGen   = "gen-ubuntu"
)

// TestRetractedRecordWithSeveralFactsReadsAsItsOneFactControl is grid A of the ruling.
func TestRetractedRecordWithSeveralFactsReadsAsItsOneFactControl(t *testing.T) {
	t.Parallel()

	classes := []struct {
		name, source, advisory string
		anchor                 func() facts.Envelope
		one, sameLine          func() facts.Envelope
		lines                  []func() facts.Envelope
	}{
		{
			name: "vendor", source: "ubuntu", advisory: testutil.RecordVendor, anchor: testutil.RecordHost,
			one: func() facts.Envelope {
				return testutil.RecordVendorFact("a", testutil.RecordHostLine, testutil.RecordVersion, "1.0-5")
			},
			sameLine: func() facts.Envelope {
				return testutil.RecordVendorFact("b", testutil.RecordHostLine, testutil.RecordVersion, "1.0-6")
			},
			lines: []func() facts.Envelope{
				func() facts.Envelope { return testutil.RecordVendorFact("b", "ubuntu-20.04", "1.0-1", "1.0-2") },
				func() facts.Envelope { return testutil.RecordVendorFact("c", "ubuntu-24.04", "1.0-7", "1.0-8") },
			},
		},
		{
			name: "osv", source: "osv", advisory: testutil.RecordOSV, anchor: testutil.RecordHost,
			one: func() facts.Envelope {
				return testutil.RecordOSFact("a", "osv", testutil.RecordOSV, testutil.RecordHostLine, testutil.RecordVersion, "1.0-5")
			},
			sameLine: func() facts.Envelope {
				return testutil.RecordOSFact("b", "osv", testutil.RecordOSV, testutil.RecordHostLine, testutil.RecordVersion, "1.0-6")
			},
			lines: []func() facts.Envelope{
				func() facts.Envelope {
					return testutil.RecordOSFact("b", "osv", testutil.RecordOSV, "ubuntu-20.04", "1.0-1", "1.0-2")
				},
				func() facts.Envelope {
					return testutil.RecordOSFact("c", "osv", testutil.RecordOSV, "ubuntu-24.04", "1.0-7", "1.0-8")
				},
			},
		},
		{
			name: "npm", source: "osv", advisory: testutil.RecordGHSA, anchor: testutil.RecordConsumer,
			one:      func() facts.Envelope { return testutil.RecordNPMFact("a", testutil.RecordGHSA, "4.17.20", "4.17.21") },
			sameLine: func() facts.Envelope { return testutil.RecordNPMFact("b", testutil.RecordGHSA, "4.17.20", "4.17.22") },
			lines: []func() facts.Envelope{
				func() facts.Envelope { return testutil.RecordNPMFact("b", testutil.RecordGHSA, "4.17.10", "4.17.11") },
				func() facts.Envelope { return testutil.RecordNPMFact("c", testutil.RecordGHSA, "4.16.0", "4.16.1") },
			},
		},
	}
	lifecycles := map[string]func(id, source, advisory string) facts.Envelope{"withdrawn": testutil.RecordWithdrawn, "rejected": testutil.RecordRejected}

	for _, class := range classes {
		for lifecycleName, lifecycle := range lifecycles {
			for cveFacts := 1; cveFacts <= 2; cveFacts++ {
				cves := []facts.Envelope{lifecycle("cve-1", class.source, class.advisory)}
				if cveFacts == 2 {
					cves = append(cves, lifecycle("cve-2", class.source, class.advisory))
				}
				for shape, extra := range map[string][]func() facts.Envelope{
					"two on one line": {class.sameLine},
					"two lines":       class.lines[:1],
					"three lines":     class.lines,
				} {
					listed := []facts.Envelope{class.one()}
					ids := []string{"a"}
					for _, build := range extra {
						envelope := build()
						listed = append(listed, envelope)
						ids = append(ids, envelope.FactID)
					}
					name := class.name + "/" + lifecycleName + "/" + shape + "/" + string(rune('0'+cveFacts)) + " cve"
					t.Run("fleet/"+name, func(t *testing.T) {
						t.Parallel()
						control := findingtest.OneRecordFinding(t, evaluate.BuildSupplyChainImpactFindings(slices.Concat(cves, []facts.Envelope{class.anchor(), class.one()})))
						if control.AdvisoryRetraction == nil {
							t.Fatalf("control shows no retraction: %#v", control)
						}
						wantSources := control.AdvisorySources
						if class.name == "osv" && cveFacts == 2 {
							// One package fact leaves the second cve fact unpaired, and only a
							// paired cve fact takes the vendor label from its package's purl, so
							// this control lists ubuntu and osv for one record. Every row with two
							// or more facts pairs both cve facts and lists ubuntu once, so these cells
							// compare with the one-cve control. That labeling is not this rule's.
							wantSources = findingtest.OneRecordFinding(t, evaluate.BuildSupplyChainImpactFindings(
								slices.Concat(cves[:1], []facts.Envelope{class.anchor(), class.one()}),
							)).AdvisorySources
						}
						var first []finding.SupplyChainImpactFinding
						for _, order := range testutil.EveryOrder(slices.Concat(cves, []facts.Envelope{class.anchor()}, listed)) {
							findings := evaluate.BuildSupplyChainImpactFindings(order)
							got := findingtest.OneRecordFinding(t, findings)
							findingtest.AssertRetractedOffersNoFix(t, findings)
							if first == nil {
								first = findings
							} else if !reflect.DeepEqual(findings, first) {
								t.Fatalf("finding depends on fact order:\n got %#v\nwant %#v", findings, first)
							}
							if got.AdvisoryRetraction == nil {
								t.Fatalf("no retraction: fix %q, sources %#v", got.FixedVersion, got.AdvisorySources)
							}
							if got.Status != control.Status || got.MatchReason != control.MatchReason || got.AdvisoryID != control.AdvisoryID {
								t.Errorf("status/reason/advisory = %s/%s/%s, control %s/%s/%s", got.Status, got.MatchReason, got.AdvisoryID, control.Status, control.MatchReason, control.AdvisoryID)
							}
							if !reflect.DeepEqual(got.AdvisorySources, wantSources) {
								t.Errorf("advisory sources:\n got %#v\nwant %#v", got.AdvisorySources, wantSources)
							}
							for _, id := range ids {
								if !slices.Contains(got.EvidenceFactIDs, id) {
									t.Errorf("evidence %v is missing fact %s", got.EvidenceFactIDs, id)
								}
							}
							if t.Failed() {
								return
							}
						}
					})
					if class.name != "vendor" {
						continue
					}
					t.Run("authorized/"+name, func(t *testing.T) {
						t.Parallel()
						control := findingtest.OneRecordFinding(t, recordAuthorized(t, slices.Concat(cves, []facts.Envelope{class.one()})))
						// Two facts on the host's line with different fixes are an advisory
						// conflict, and the conflict withholds the fix. See ruling 3.2.
						wantConflict := shape == "two on one line"
						var first []finding.SupplyChainImpactFinding
						for _, order := range testutil.EveryOrder(slices.Concat(cves, listed)) {
							findings := recordAuthorized(t, order)
							got := findingtest.OneRecordFinding(t, findings)
							findingtest.AssertRetractedOffersNoFix(t, findings)
							if first == nil {
								first = findings
							} else if !reflect.DeepEqual(findings, first) {
								t.Fatalf("finding depends on fact order:\n got %#v\nwant %#v", findings, first)
							}
							if got.AdvisoryRetraction == nil || got.AdvisoryID != control.AdvisoryID {
								t.Fatalf("advisory/retraction = %q/%#v, want %q with a retraction", got.AdvisoryID, got.AdvisoryRetraction, control.AdvisoryID)
							}
							if isConflict := got.MatchReason == evaluate.SupplyChainVersionReasonAdvisoryFixedConflict; isConflict != wantConflict {
								t.Fatalf("conflict = %v (reason %q), want %v", isConflict, got.MatchReason, wantConflict)
							}
							if !wantConflict && (got.Status != control.Status || got.MatchReason != control.MatchReason) {
								t.Errorf("status/reason = %s/%s, control %s/%s", got.Status, got.MatchReason, control.Status, control.MatchReason)
							}
						}
					})
				}
			}
		}
	}
}

// recordAuthorized builds the authorized findings of the Ubuntu host from advisories.
func recordAuthorized(t *testing.T, advisories []facts.Envelope) []finding.SupplyChainImpactFinding {
	t.Helper()
	placed := make([]facts.Envelope, 0, len(advisories))
	for _, envelope := range advisories {
		envelope.ScopeID, envelope.GenerationID = recordScope, recordGen
		envelope.SourceRef.SourceRecordID = envelope.FactID
		placed = append(placed, envelope)
	}
	authority := []finding.AdvisoryAuthorityDependency{{
		Kind: "public_registration", ID: "registration-ubuntu", RevisionID: "revision-ubuntu",
		AdvisoryScopeID: recordScope, AdvisoryGenerationID: recordGen, ConfigFingerprint: "config-ubuntu",
		ProviderID: "ubuntu", TrustedSourceClass: "ubuntu", ContentProfile: "supply_chain_impact_v1",
	}}
	findings, err := evaluate.BuildAuthorizedScanImpactFindings(nil, []evaluate.AuthorizedScanImpactEvidence{
		authorizedOSVTarget(0, placed, authority, testutil.UbuntuCurl("22.04", testutil.RecordVersion)),
	})
	if err != nil {
		t.Fatalf("build findings: %v", err)
	}
	return findings
}

// TestRetractedRecordWithSeveralFactsBesideOtherRecords is set B of the ruling: the
// same defect with another record in the group. Each row must read as its twin, the
// same group with one fact fewer on the retracted record.
func TestRetractedRecordWithSeveralFactsBesideOtherRecords(t *testing.T) {
	t.Parallel()

	withdrawnGHSA := func() facts.Envelope { return testutil.RecordWithdrawn("ghsa-cve", "osv", testutil.RecordGHSA) }
	withdrawnUSN := func() facts.Envelope { return testutil.RecordWithdrawn("cve-own", "ubuntu", testutil.RecordVendor) }
	withdrawnGHSA2 := func() facts.Envelope { return testutil.RecordWithdrawn("w2", "osv", "GHSA-2") }
	withdrawnUSN2 := func() facts.Envelope { return testutil.RecordWithdrawn("w2", "ubuntu", "USN-9991-1") }
	ghsa := func(id, fix string) facts.Envelope {
		return testutil.RecordNPMFact(id, testutil.RecordGHSA, "4.17.20", fix)
	}
	ghsa2 := func(id, fix string) facts.Envelope { return testutil.RecordNPMFact(id, "GHSA-2", "4.17.20", fix) }
	usn := func(id string, fix ...any) facts.Envelope {
		return testutil.RecordVendorFact(id, testutil.RecordHostLine, testutil.RecordVersion, fix...)
	}
	usn2 := func(id string, fix ...any) facts.Envelope {
		return testutil.RecordOSFact(id, "ubuntu", "USN-9991-1", testutil.RecordHostLine, testutil.RecordVersion, fix...)
	}
	liveNVD := func() facts.Envelope { return testutil.RecordLive("nvd", "nvd", testutil.RecordCVE) }
	liveExt := func() facts.Envelope { return testutil.RecordLive("cve-other", "nvd", "EXT-1") }
	livePkg := func() facts.Envelope {
		return facts.Envelope{FactID: "affected-other", FactKind: chain.VulnerabilityAffectedPackageFactKind, Payload: map[string]any{
			"cve_id": testutil.RecordCVE, "advisory_id": "EXT-1", "source": "nvd", "ecosystem": "os",
			"package_id": testutil.RecordPackage, "package_name": "curl", "fixed_versions": []any{"1.0-2"},
		}}
	}
	quarantined := func() facts.Envelope {
		return testutil.QuarantinedCVEFact("q", testutil.RecordCVE, "osv", testutil.RecordGHSA)
	}

	for _, tc := range []struct {
		name, wantAdvisory string
		wantRetraction     bool
		row, twin          []facts.Envelope
	}{
		{
			name: "X4 the second record has two facts", wantAdvisory: testutil.RecordCVE, wantRetraction: true,
			row:  []facts.Envelope{withdrawnGHSA(), withdrawnGHSA2(), testutil.RecordConsumer(), ghsa("p1", "4.17.21"), ghsa2("p2", "4.17.23"), ghsa2("p2b", "4.17.24")},
			twin: []facts.Envelope{withdrawnGHSA(), withdrawnGHSA2(), testutil.RecordConsumer(), ghsa("p1", "4.17.21"), ghsa2("p2", "4.17.23")},
		},
		{
			name: "X5 the first record has two facts", wantAdvisory: testutil.RecordCVE, wantRetraction: true,
			row:  []facts.Envelope{withdrawnGHSA(), withdrawnGHSA2(), testutil.RecordConsumer(), ghsa("p1", "4.17.21"), ghsa("p1b", "4.17.22"), ghsa2("p2", "4.17.23")},
			twin: []facts.Envelope{withdrawnGHSA(), withdrawnGHSA2(), testutil.RecordConsumer(), ghsa("p1", "4.17.21"), ghsa2("p2", "4.17.23")},
		},
		{
			name: "X6 two OS records, one with two facts", wantAdvisory: testutil.RecordVendor, wantRetraction: true,
			row:  []facts.Envelope{withdrawnUSN(), withdrawnUSN2(), testutil.RecordHost(), usn("a", "1.0-5"), usn2("l", "1.0-7"), usn2("l2", "1.0-8")},
			twin: []facts.Envelope{withdrawnUSN(), withdrawnUSN2(), testutil.RecordHost(), usn("a", "1.0-5"), usn2("l", "1.0-7")},
		},
		{
			name: "N1 npm beside a cve-only live record", wantAdvisory: testutil.RecordCVE,
			row:  []facts.Envelope{withdrawnGHSA(), liveNVD(), testutil.RecordConsumer(), ghsa("p1", "4.17.21"), ghsa("p2", "4.17.22")},
			twin: []facts.Envelope{withdrawnGHSA(), liveNVD(), testutil.RecordConsumer(), ghsa("p1", "4.17.21")},
		},
		{
			name: "N2 OS beside a cve-only live record", wantAdvisory: testutil.RecordVendor, wantRetraction: true,
			row:  []facts.Envelope{withdrawnUSN(), liveNVD(), testutil.RecordHost(), usn("a", "1.0-5"), usn("b", "1.0-6")},
			twin: []facts.Envelope{withdrawnUSN(), liveNVD(), testutil.RecordHost(), usn("a", "1.0-5")},
		},
		{
			name: "S2 two withdrawn cve facts, three package facts", wantAdvisory: testutil.RecordCVE, wantRetraction: true,
			row:  []facts.Envelope{withdrawnGHSA(), testutil.RecordWithdrawn("ghsa-cve2", "osv", testutil.RecordGHSA), testutil.RecordConsumer(), ghsa("p1", "4.17.21"), ghsa("p2", "4.17.21"), ghsa("p3", "4.17.22")},
			twin: []facts.Envelope{withdrawnGHSA(), testutil.RecordWithdrawn("ghsa-cve2", "osv", testutil.RecordGHSA), testutil.RecordConsumer(), ghsa("p1", "4.17.21")},
		},
		{
			name: "R5-2 beside a live record that cannot join", wantAdvisory: testutil.RecordVendor, wantRetraction: true,
			row:  []facts.Envelope{withdrawnUSN(), liveExt(), livePkg(), testutil.RecordHost(), usn("a", "1.0-5"), usn("b", "1.0-6")},
			twin: []facts.Envelope{withdrawnUSN(), liveExt(), livePkg(), testutil.RecordHost(), usn("a", "1.0-5")},
		},
		{
			name: "R5-2n the same with no fix listed", wantAdvisory: testutil.RecordVendor, wantRetraction: true,
			row:  []facts.Envelope{withdrawnUSN(), liveExt(), livePkg(), testutil.RecordHost(), usn("a"), usn("b")},
			twin: []facts.Envelope{withdrawnUSN(), liveExt(), livePkg(), testutil.RecordHost(), usn("a")},
		},
		{
			name: "R5-0 beside a cve-only live record from another advisory", wantAdvisory: testutil.RecordVendor, wantRetraction: true,
			row:  []facts.Envelope{withdrawnUSN(), liveExt(), testutil.RecordHost(), usn("a", "1.0-5"), usn("b", "1.0-6")},
			twin: []facts.Envelope{withdrawnUSN(), liveExt(), testutil.RecordHost(), usn("a", "1.0-5")},
		},
		{
			name: "Q1 a quarantined sibling cve fact still blocks the retraction", wantAdvisory: testutil.RecordCVE,
			row:  []facts.Envelope{withdrawnGHSA(), quarantined(), testutil.RecordConsumer(), ghsa("p1", "4.17.21"), ghsa("p2", "4.17.22")},
			twin: []facts.Envelope{withdrawnGHSA(), quarantined(), testutil.RecordConsumer(), ghsa("p1", "4.17.21")},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			twin := findingtest.OneRecordFinding(t, evaluate.BuildSupplyChainImpactFindings(slices.Clone(tc.twin)))
			var first []finding.SupplyChainImpactFinding
			for _, order := range testutil.EveryOrder(tc.row) {
				findings := evaluate.BuildSupplyChainImpactFindings(order)
				got := findingtest.OneRecordFinding(t, findings)
				findingtest.AssertRetractedOffersNoFix(t, findings)
				if first == nil {
					first = findings
				} else if !reflect.DeepEqual(findings, first) {
					t.Fatalf("finding depends on fact order:\n got %#v\nwant %#v", findings, first)
				}
				if got.AdvisoryID != tc.wantAdvisory || (got.AdvisoryRetraction != nil) != tc.wantRetraction {
					t.Fatalf("advisory/retraction = %q/%v, want %q/%v", got.AdvisoryID, got.AdvisoryRetraction != nil, tc.wantAdvisory, tc.wantRetraction)
				}
				if got.FixedVersion != "" || len(got.FixedVersionBranches) != 0 {
					t.Fatalf("offers fix %q and branches %#v", got.FixedVersion, got.FixedVersionBranches)
				}
				if got.Status != twin.Status || got.MatchReason != twin.MatchReason || got.AdvisoryID != twin.AdvisoryID || (got.AdvisoryRetraction != nil) != (twin.AdvisoryRetraction != nil) {
					t.Fatalf("differs from its twin: %s/%s/%s/%v against %s/%s/%s/%v", got.Status, got.MatchReason, got.AdvisoryID, got.AdvisoryRetraction != nil, twin.Status, twin.MatchReason, twin.AdvisoryID, twin.AdvisoryRetraction != nil)
				}
			}
		})
	}
}
