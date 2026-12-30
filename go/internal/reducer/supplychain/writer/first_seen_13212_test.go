// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package writer_test

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	factwrite "github.com/eshu-hq/eshu/go/internal/reducer/facts/write"
	scevaluate "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/writer"
)

// Failing-first proof for eshu-hq/eshu#13212: canonical CVE re-keying
// (#13106) and delayed CVE assignment move stable_fact_key, so a
// canonicalized claim must carry prior alias keys to inherit the earliest
// durable stamp; not_affected_known_fixed findings leave every publish
// cohort as a counted known-fixed exclusion.

// TestFirstSeenClaimsForWriteFallbackKeys13212 pins the alias fallback set:
// only CVE-canonicalized findings (upstreamCVEKey(CVEID) with AdvisoryID ==
// CVEID) emit the three prior-key shapes per distinct non-CVE alias, sorted
// and deduped.
func TestFirstSeenClaimsForWriteFallbackKeys13212(t *testing.T) {
	t.Parallel()

	writeBase := writer.SupplyChainImpactWrite{IntentID: "i", ScopeID: "s", GenerationID: "g"}
	canonical := scfinding.SupplyChainImpactFinding{
		CVEID: "CVE-2026-13212", AdvisoryID: "CVE-2026-13212",
		PackageID: "pkg:npm/example", PURL: "pkg:npm/example@1.2.3",
		ObservedVersion: "1.2.3", Status: scfinding.SupplyChainImpactAffectedExact,
		RepositoryID: "repository:example", AdvisoryPublishSource: "ghsa",
		AdvisoryGroupMembers: []string{"", "   ", "CVE-2026-13212", "GHSA-bbbb", "CVE-2026-9999", " GHSA-aaaa "},
		AdvisorySources: []scfinding.AdvisorySourceObservation{
			{Source: "ghsa", AdvisoryID: "GHSA-bbbb"},
			{Source: "osv", AdvisoryID: "GHSA-aaaa"},
			{Source: "nvd", AdvisoryID: "cve-2026-13212"},
		},
	}
	stableKey := writer.SupplyChainImpactStableFactKey(writeBase, canonical)
	write := writeBase
	write.Findings = []scfinding.SupplyChainImpactFinding{canonical}
	rows := []factwrite.VersionedRow{{FactID: "f1", StableFactKey: stableKey, Payload: `{}`}}

	claims := writer.FirstSeenClaimsForWrite(write, rows)
	if len(claims) != 1 {
		t.Fatalf("len(claims) = %d, want 1", len(claims))
	}
	if claims[0].StableKey != stableKey || claims[0].PublishSource != "ghsa" {
		t.Fatalf("claim = %+v, want stable key and ghsa source", claims[0])
	}
	want := []string{}
	for _, alias := range []string{"GHSA-aaaa", "GHSA-bbbb"} {
		withCVE := canonical
		withCVE.AdvisoryID = alias
		want = append(want, writer.SupplyChainImpactStableFactKey(write, withCVE))
		aliasAsCVE := canonical
		aliasAsCVE.CVEID = alias
		aliasAsCVE.AdvisoryID = alias
		want = append(want, writer.SupplyChainImpactStableFactKey(write, aliasAsCVE))
		noCVE := canonical
		noCVE.CVEID = ""
		noCVE.AdvisoryID = alias
		want = append(want, writer.SupplyChainImpactStableFactKey(write, noCVE))
	}
	if !reflect.DeepEqual(claims[0].FallbackKeys, want) {
		t.Fatalf("FallbackKeys = %#v\nwant %#v", claims[0].FallbackKeys, want)
	}
	for _, key := range claims[0].FallbackKeys {
		if key == stableKey {
			t.Fatalf("fallback key equals primary stable key %q", key)
		}
	}

	// Non-canonical findings never emit fallbacks: a GHSA-keyed finding is
	// itself the alias-era identity, and a real CVE-less multi-alias finding
	// (where BuildSupplyChainImpactFindings sets CVEID == AdvisoryID == alias)
	// must stay on the zero-fallback fast path.
	for name, finding := range map[string]scfinding.SupplyChainImpactFinding{
		"ghsa advisory":        {CVEID: "CVE-2026-13212", AdvisoryID: "GHSA-aaaa", AdvisoryGroupMembers: []string{"GHSA-bbbb"}},
		"no cve":               {CVEID: "", AdvisoryID: "GHSA-aaaa", AdvisoryGroupMembers: []string{"GHSA-bbbb"}},
		"cve-less multi-alias": {CVEID: "GHSA-aaaa", AdvisoryID: "GHSA-aaaa", AdvisoryGroupMembers: []string{"GHSA-aaaa", "PYSEC-2026-1"}},
		"empty":                {},
	} {
		w := writeBase
		w.Findings = []scfinding.SupplyChainImpactFinding{finding}
		key := writer.SupplyChainImpactStableFactKey(w, finding)
		got := writer.FirstSeenClaimsForWrite(w, []factwrite.VersionedRow{{FactID: "f", StableFactKey: key, Payload: `{}`}})
		if len(got) != 1 || len(got[0].FallbackKeys) != 0 {
			t.Fatalf("%s: claims = %+v, want one claim without fallbacks", name, got)
		}
	}

	// FirstSeenClaimsForRows (cassette caller) stays fallback-free.
	plain := writer.FirstSeenClaimsForRows(rows, []string{"ghsa"})
	if len(plain) != 1 || len(plain[0].FallbackKeys) != 0 {
		t.Fatalf("FirstSeenClaimsForRows = %+v, want no fallbacks", plain)
	}
}

// TestFirstSeenAliasInheritanceThroughStub13212 proves the stub store (the
// production claim contract in memory) inherits the earliest alias stamp
// atomically and never overwrites an existing canonical stamp.
func TestFirstSeenAliasInheritanceThroughStub13212(t *testing.T) {
	t.Parallel()

	store := newStubFirstSeenStore()
	aliasAt := time.Date(2026, 12, 2, 8, 0, 0, 0, time.UTC)
	now := aliasAt.Add(72 * time.Hour)
	aliasKey := "supply_chain_impact:CVE-2026-13212:GHSA-aaaa:pkg"
	canonicalKey := "supply_chain_impact:CVE-2026-13212:CVE-2026-13212:pkg"

	if _, err := store.ClaimSupplyChainImpactFirstSeen(context.Background(), []writer.SupplyChainImpactFirstSeenClaim{
		{StableKey: aliasKey, PublishSource: "ghsa"},
	}, aliasAt); err != nil {
		t.Fatalf("alias claim: %v", err)
	}
	got, err := store.ClaimSupplyChainImpactFirstSeen(context.Background(), []writer.SupplyChainImpactFirstSeenClaim{
		{StableKey: canonicalKey, PublishSource: "nvd", FallbackKeys: []string{aliasKey}},
	}, now)
	if err != nil {
		t.Fatalf("canonical claim: %v", err)
	}
	if stamp := got[canonicalKey]; !stamp.FirstSeenAt.Equal(aliasAt) || stamp.PublishSource != "ghsa" {
		t.Fatalf("canonical stamp = %+v, want atomic alias (%v, ghsa)", stamp, aliasAt)
	}
	// Earlier cassette offer beats a later fallback.
	earlier := aliasAt.Add(-time.Hour)
	got, err = store.ClaimSupplyChainImpactFirstSeen(context.Background(), []writer.SupplyChainImpactFirstSeenClaim{
		{StableKey: "k-offer", PublishSource: "osv", OfferedAt: earlier, FallbackKeys: []string{aliasKey}},
	}, now)
	if err != nil {
		t.Fatalf("offer claim: %v", err)
	}
	if stamp := got["k-offer"]; !stamp.FirstSeenAt.Equal(earlier) || stamp.PublishSource != "osv" {
		t.Fatalf("offer stamp = %+v, want (%v, osv)", stamp, earlier)
	}
	// Existing canonical stamp is never overwritten even by a strictly earlier fallback.
	earlierAliasKey := "supply_chain_impact:CVE-2026-13212:GHSA-earlier:pkg"
	if _, err := store.ClaimSupplyChainImpactFirstSeen(context.Background(), []writer.SupplyChainImpactFirstSeenClaim{
		{StableKey: earlierAliasKey, PublishSource: "osv"},
	}, aliasAt.Add(-24*time.Hour)); err != nil {
		t.Fatalf("earlier alias claim: %v", err)
	}
	got, err = store.ClaimSupplyChainImpactFirstSeen(context.Background(), []writer.SupplyChainImpactFirstSeenClaim{
		{StableKey: canonicalKey, PublishSource: "nvd", FallbackKeys: []string{earlierAliasKey, aliasKey}},
	}, now.Add(time.Hour))
	if err != nil {
		t.Fatalf("re-claim: %v", err)
	}
	if stamp := got[canonicalKey]; !stamp.FirstSeenAt.Equal(aliasAt) || stamp.PublishSource != "ghsa" {
		t.Fatalf("re-claim stamp = %+v, want unchanged (%v, ghsa) despite earlier fallback", stamp, aliasAt)
	}
}

// TestFirstSeenDelayedCVEAssignmentEndToEnd13212 drives the real production
// BuildSupplyChainImpactFindings -> firstSeenClaimsForWrite path across a
// Day-1 pure GHSA advisory (empty cve_id, which builds CVEID==AdvisoryID==GHSA)
// and a Day-2 CVE-assigned canonical finding, proving Day-2 inherits Day-1's
// stamp atomically without synthetic key stand-ins.
func TestFirstSeenDelayedCVEAssignmentEndToEnd13212(t *testing.T) {
	t.Parallel()

	const (
		alias = "GHSA-delay-1321-2026"
		cve   = "CVE-2026-13212"
	)
	day1 := time.Date(2026, time.December, 15, 22, 0, 0, 0, time.UTC)
	day2 := day1.Add(96 * time.Hour)
	store := newStubFirstSeenStore()

	// Day 1: pure GHSA advisory before CVE assignment (empty cve_id).
	day1Findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		{FactID: "ghsa-day1", FactKind: "vulnerability.cve", Payload: map[string]any{
			"cve_id": "", "advisory_id": alias, "source": "ghsa",
			"published_at": "2026-12-15T21:00:00Z", "cvss_score": 7.5,
			"aliases": []any{alias},
		}},
		testutil.VulnerabilityAffectedPackageFact("affected-day1", alias, testutil.PackageID, "npm", "example", "1.2.3", "1.3.0"),
		testutil.PackageConsumptionFactWithChain("consume-day1", testutil.PackageID, testutil.RepositoryID, "1.2.3", []string{"example"}, 1, true),
	})
	if len(day1Findings) != 1 || day1Findings[0].CVEID != alias || day1Findings[0].AdvisoryID != alias {
		t.Fatalf("day1 findings = %#v, want single pure GHSA finding with CVEID==AdvisoryID==%s", day1Findings, alias)
	}
	w1 := writer.SupplyChainImpactWrite{IntentID: "i1", ScopeID: "s", GenerationID: "g1", Findings: day1Findings}
	day1Key := writer.SupplyChainImpactStableFactKey(w1, day1Findings[0])
	day1Claims := writer.FirstSeenClaimsForWrite(w1, []factwrite.VersionedRow{{FactID: "f1", StableFactKey: day1Key, Payload: `{}`}})
	if len(day1Claims[0].FallbackKeys) != 0 {
		t.Fatalf("day1 pure GHSA claim emitted unexpected fallbacks: %#v", day1Claims[0].FallbackKeys)
	}
	if _, err := store.ClaimSupplyChainImpactFirstSeen(context.Background(), day1Claims, day1); err != nil {
		t.Fatalf("day1 claim: %v", err)
	}

	// Day 2: GitHub assigns CVE-2026-13212 to the same GHSA advisory.
	day2Findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		{FactID: "ghsa-day2", FactKind: "vulnerability.cve", Payload: map[string]any{
			"cve_id": cve, "advisory_id": alias, "source": "ghsa",
			"published_at": "2026-12-15T21:00:00Z", "cvss_score": 7.5,
			"aliases": []any{cve, alias},
		}},
		testutil.VulnerabilityAffectedPackageFact("affected-day2", cve, testutil.PackageID, "npm", "example", "1.2.3", "1.3.0"),
		testutil.PackageConsumptionFactWithChain("consume-day2", testutil.PackageID, testutil.RepositoryID, "1.2.3", []string{"example"}, 1, true),
	})
	if len(day2Findings) != 1 || day2Findings[0].CVEID != cve || day2Findings[0].AdvisoryID != cve {
		t.Fatalf("day2 findings = %#v, want canonical CVE finding", day2Findings)
	}
	w2 := writer.SupplyChainImpactWrite{IntentID: "i2", ScopeID: "s", GenerationID: "g2", Findings: day2Findings}
	day2Key := writer.SupplyChainImpactStableFactKey(w2, day2Findings[0])
	if day2Key == day1Key {
		t.Fatalf("expected day2 canonical key %q to differ from day1 alias key %q", day2Key, day1Key)
	}
	day2Claims := writer.FirstSeenClaimsForWrite(w2, []factwrite.VersionedRow{{FactID: "f2", StableFactKey: day2Key, Payload: `{}`}})
	got, err := store.ClaimSupplyChainImpactFirstSeen(context.Background(), day2Claims, day2)
	if err != nil {
		t.Fatalf("day2 claim: %v", err)
	}
	if stamp := got[day2Key]; !stamp.FirstSeenAt.Equal(day1) || stamp.PublishSource != "ghsa" {
		t.Fatalf("day2 canonical stamp = %+v, want inherited day1 (%v, ghsa)", stamp, day1)
	}
}

// TestPublishCohortKnownFixedExclusion13212 pins the counted known-fixed
// exclusion: it judges first (population definition), case/space
// insensitive, and every other status delegates unchanged.
func TestPublishCohortKnownFixedExclusion13212(t *testing.T) {
	t.Parallel()

	if writer.PublishCohortExclusionKnownFixed != "known-fixed" {
		t.Fatalf("PublishCohortExclusionKnownFixed = %q, want known-fixed", writer.PublishCohortExclusionKnownFixed)
	}
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	firstSeen := time.Date(2026, 12, 10, 11, 30, 0, 0, time.UTC)

	for _, status := range []string{"not_affected_known_fixed", " NOT_AFFECTED_KNOWN_FIXED ", string(scfinding.SupplyChainImpactNotAffectedKnownFixed)} {
		got := writer.ClassifyPublishCohortSampleWithImpactStatus(status, "2026-12-10T10:00:00Z", "", firstSeen, t0)
		if got.InCohort || got.ExclusionReason != writer.PublishCohortExclusionKnownFixed {
			t.Fatalf("status %q verdict = %+v, want known-fixed exclusion", status, got)
		}
	}
	// Population definition precedes no-stamp and unparseable-publish.
	got := writer.ClassifyPublishCohortSampleWithImpactStatus("not_affected_known_fixed", "", "", time.Time{}, t0)
	if got.ExclusionReason != writer.PublishCohortExclusionKnownFixed {
		t.Fatalf("precedence verdict = %+v, want known-fixed first", got)
	}
	// Other statuses delegate byte-identically to the modified classifier.
	for _, status := range []string{"", "affected_exact", "possibly_affected", "unknown_impact"} {
		got := writer.ClassifyPublishCohortSampleWithImpactStatus(status, "2026-12-10T10:00:00Z", "2026-12-11T10:00:01Z", firstSeen, t0)
		want := writer.ClassifyPublishCohortSampleWithModified("2026-12-10T10:00:00Z", "2026-12-11T10:00:01Z", firstSeen, t0)
		if got != want {
			t.Fatalf("status %q verdict = %+v, want delegated %+v", status, got, want)
		}
	}
	inCohort := writer.ClassifyPublishCohortSampleWithImpactStatus("affected_exact", "2026-12-10T10:00:00Z", "", firstSeen, t0)
	if !inCohort.InCohort || inCohort.Lag != 90*time.Minute {
		t.Fatalf("affected verdict = %+v, want in-cohort 90m", inCohort)
	}
}

// TestPublishLatencyGHSAReRatifyTrigger13212 pins Decision 4: no 30-day
// soak; re-ratify on the first post-#13212 QA cohort read meeting the
// sufficiency floors, with ceilings and tier unchanged.
func TestPublishLatencyGHSAReRatifyTrigger13212(t *testing.T) {
	t.Parallel()

	note := writer.PublishLatencyGHSAProvisionalNote
	if strings.Contains(note, "30 days") {
		t.Fatalf("note still carries the 30-day soak: %q", note)
	}
	for _, want := range []string{"first post-#13212 QA cohort read", "100", "10", "2", "separate arbiter ruling", "known-fixed"} {
		if !strings.Contains(note, want) {
			t.Fatalf("note = %q, want it to mention %q", note, want)
		}
	}
	budget := writer.PublishLatencyBudgetForSource("ghsa")
	if budget.Tier != writer.PublishLatencyTierProvisional || budget.P50Ceiling != 24*time.Hour || budget.P95Ceiling != 7*24*time.Hour {
		t.Fatalf("ghsa budget = %+v, want provisional p50<=24h p95<=7d", budget)
	}
}

// TestPublishCohortDocContractParity13212 guards the documented QA cohort
// contract in security-intelligence-source-coverage.md against drifting away
// from the executable exclusion constants, predicate, and GHSA ceilings.
func TestPublishCohortDocContractParity13212(t *testing.T) {
	t.Parallel()

	docPath := filepath.Join("..", "..", "..", "..", "..", "docs", "public", "reference", "security-intelligence-source-coverage.md")
	raw, err := os.ReadFile(docPath)
	if err != nil {
		t.Fatalf("read %s: %v", docPath, err)
	}
	doc := string(raw)
	for _, want := range []string{
		writer.PublishCohortExclusionKnownFixed,
		string(scfinding.SupplyChainImpactNotAffectedKnownFixed),
		"impact_status <> 'not_affected_known_fixed'",
		"ClassifyPublishCohortSampleWithImpactStatus",
		"ClassifyPublishCohortSampleWithModified",
		"modified_at - published_at > 24h",
		"p50 <= 24h",
		"p95 <= 7d",
	} {
		if !strings.Contains(doc, want) {
			t.Fatalf("%s missing required cohort contract token %q", docPath, want)
		}
	}
}
