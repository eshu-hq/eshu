// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func boolPtr(b bool) *bool { return &b }

func TestNormalizeSHA256Digest(t *testing.T) {
	t.Parallel()

	validHex := strings.Repeat("a1", 32)
	validUpper := "  SHA256:" + strings.ToUpper(validHex) + "  "
	got, ok := NormalizeSHA256Digest(validUpper)
	if !ok || got != "sha256:"+validHex {
		t.Fatalf("NormalizeSHA256Digest(valid) = (%q, %v), want (%q, true)", got, ok, "sha256:"+validHex)
	}

	invalid := []string{
		"",
		"   ",
		"latest",
		"myrepo:v1.2.3",
		"sha512:" + strings.Repeat("a", 128),
		"sha256:" + strings.Repeat("a", 63),
		"sha256:" + strings.Repeat("a", 65),
		"sha256:" + strings.Repeat("g", 64),
	}
	for _, raw := range invalid {
		if d, ok := NormalizeSHA256Digest(raw); ok || d != "" {
			t.Fatalf("NormalizeSHA256Digest(%q) = (%q, %v), want (\"\", false)", raw, d, ok)
		}
	}
}

func TestMergeContributionsEnrichmentAndImageEdges(t *testing.T) {
	t.Parallel()

	digestA := "sha256:" + strings.Repeat("a", 64)
	digestB := "sha256:" + strings.Repeat("b", 64)

	inspectorKey := ContributionKey("aws:123456789012:us-east-1:inspector2", "inspector2")
	shKey := ContributionKey("aws:123456789012:us-east-1:securityhub", "securityhub")

	insp := Contribution{
		ScopeID:           "aws:123456789012:us-east-1:inspector2",
		SourceService:     "inspector2",
		GenerationID:      "gen-insp",
		Provider:          "aws",
		AccountID:         "123456789012",
		Region:            "us-east-1",
		FindingID:         "insp-1",
		DedupKey:          "cve-dedup-1",
		FindingType:       "PACKAGE_VULNERABILITY",
		SeverityLabel:     "HIGH",
		RecordState:       "ACTIVE",
		FixAvailable:      boolPtr(true),
		ExploitAvailable:  boolPtr(true),
		EPSSScore:         floatPtr(0.42),
		CVEID:             strPtr("CVE-2026-12345"),
		PackageName:       strPtr("openssl"),
		InstalledVersion:  strPtr("3.0.1"),
		FixedVersion:      strPtr("3.0.2"),
		RemediationAction: strPtr("Upgrade openssl to 3.0.2"),
		ArchivedCount:     int64Ptr(2),
		Platform:          strPtr("LINUX_AMD64"),
		ImageDigest:       strPtr(digestA),
		AffectedImageEdges: []ImageEdge{
			{ImageDigest: digestB, ImageUID: "img-b", Platform: "LINUX_ARM64"},
			{ImageDigest: digestA, ImageUID: "img-a", Platform: "LINUX_AMD64", RepositoryName: "payments"},
		},
	}
	sh := Contribution{
		ScopeID:       "aws:123456789012:us-east-1:securityhub",
		SourceService: "securityhub",
		GenerationID:  "gen-sh",
		Provider:      "aws",
		AccountID:     "123456789012",
		Region:        "us-east-1",
		FindingID:     "sh-1",
		DedupKey:      "cve-dedup-1",
		FindingType:   "PACKAGE_VULNERABILITY",
		SeverityLabel: "CRITICAL",
		RecordState:   "ACTIVE",
		FixAvailable:  boolPtr(false),
		EPSSScore:     floatPtr(0.87),
		ArchivedCount: int64Ptr(5),
		AffectedImageEdges: []ImageEdge{
			{ImageDigest: digestA, ImageUID: "img-a", Platform: "LINUX_AMD64"},
		},
	}

	merged, err := MergeContributions("uid-enriched", map[string]Contribution{shKey: sh}, map[string]Contribution{inspectorKey: insp})
	if err != nil {
		t.Fatalf("MergeContributions() error = %v", err)
	}
	if merged.FixAvailable == nil || !*merged.FixAvailable {
		t.Fatalf("FixAvailable = %v, want true (inspector2 priority)", merged.FixAvailable)
	}
	if merged.ExploitAvailable == nil || !*merged.ExploitAvailable {
		t.Fatalf("ExploitAvailable = %v, want true", merged.ExploitAvailable)
	}
	if merged.EPSSScore == nil || *merged.EPSSScore != 0.87 {
		t.Fatalf("EPSSScore = %v, want max 0.87", merged.EPSSScore)
	}
	if merged.ArchivedCount == nil || *merged.ArchivedCount != 5 {
		t.Fatalf("ArchivedCount = %v, want max 5", merged.ArchivedCount)
	}
	if derefStr(merged.CVEID) != "CVE-2026-12345" || derefStr(merged.PackageName) != "openssl" ||
		derefStr(merged.InstalledVersion) != "3.0.1" || derefStr(merged.FixedVersion) != "3.0.2" ||
		derefStr(merged.RemediationAction) != "Upgrade openssl to 3.0.2" ||
		derefStr(merged.Platform) != "LINUX_AMD64" || derefStr(merged.ImageDigest) != digestA {
		t.Fatalf("unexpected enrichment fields: %+v", merged)
	}
	if len(merged.AffectedImageEdges) != 2 || merged.AffectedImageEdges[0].ImageDigest != digestA || merged.AffectedImageEdges[1].ImageDigest != digestB {
		t.Fatalf("AffectedImageEdges = %#v, want sorted [digestA, digestB]", merged.AffectedImageEdges)
	}

	owner, ok := PreferredContributorForImage(merged.Contributions, digestA, "img-a")
	if !ok || owner.SourceService != "inspector2" {
		t.Fatalf("PreferredContributorForImage(digestA) = (%+v, %v), want inspector2", owner, ok)
	}
	if _, ok := PreferredContributorForImage(merged.Contributions, "", ""); ok {
		t.Fatal("PreferredContributorForImage(empty) = true, want false")
	}
	if _, ok := PreferredContributorForImage(merged.Contributions, digestA, "img-other"); ok {
		t.Fatal("PreferredContributorForImage(wrong uid) = true, want false")
	}

	roundTrip := RowToContribution(merged)
	if roundTrip.CVEID == nil || *roundTrip.CVEID != "CVE-2026-12345" || len(roundTrip.AffectedImageEdges) != 2 {
		t.Fatalf("RowToContribution() lost enrichment or image edges: %+v", roundTrip)
	}
}

func TestMergeTrustedAdvisorChecks(t *testing.T) {
	t.Parallel()

	if empty := MergeTrustedAdvisorChecks(nil); empty.UID != "" {
		t.Fatalf("MergeTrustedAdvisorChecks(nil) = %+v, want zero", empty)
	}

	shRow := TrustedAdvisorCheckRow{
		UID:                            "cloud_trusted_advisor_check:u1",
		ScopeID:                        "aws:123456789012:us-east-1:trustedadvisor",
		GenerationID:                   "gen-1",
		Provider:                       "aws",
		AccountID:                      "123456789012",
		Region:                         "us-east-1",
		CheckID:                        "sh-check-1",
		DedupKey:                       "shared-dedup-1",
		Name:                           "S3 Public Access",
		Status:                         "ERROR",
		Source:                         "security_hub",
		Pillars:                        []string{"security"},
		Description:                    strPtr("Security Hub check description"),
		ErrorCount:                     3,
		WarningCount:                   1,
		OKCount:                        10,
		SuppressedCount:                2,
		LastUpdatedAt:                  strPtr("2026-12-09T10:00:00Z"),
		CanonicalFindingUID:            "cloud_security_finding:sh-finding-1",
		DeduplicatedAgainstSecurityHub: true,
		AffectedResourceEdges: []ResourceEdge{
			{ResourceUID: "res-2", ResourceID: "b-2"},
		},
	}
	taRow := TrustedAdvisorCheckRow{
		UID:               "cloud_trusted_advisor_check:u1",
		ScopeID:           "aws:123456789012:us-east-1:trustedadvisor",
		GenerationID:      "gen-1",
		Provider:          "aws",
		AccountID:         "123456789012",
		CheckID:           "ta-check-1",
		DedupKey:          "shared-dedup-1",
		Name:              "S3 Bucket Permissions",
		Status:            "WARNING",
		Source:            "ta_check",
		AWSService:        strPtr("s3"),
		Category:          strPtr("security"),
		Pillars:           []string{"security", "operational_excellence"},
		RecommendedAction: strPtr("Enable Block Public Access"),
		ErrorCount:        1,
		WarningCount:      4,
		LastUpdatedAt:     strPtr("2026-12-08T10:00:00Z"),
		AffectedResourceEdges: []ResourceEdge{
			{ResourceUID: "res-1", ResourceID: "b-1"},
			{ResourceUID: "res-2", ResourceID: "b-2"},
		},
	}

	merged := MergeTrustedAdvisorChecks([]TrustedAdvisorCheckRow{shRow, taRow})
	if merged.Source != "ta_check" {
		t.Fatalf("primary Source = %q, want ta_check", merged.Source)
	}
	if !slices.Equal(merged.Sources, []string{"security_hub", "ta_check"}) {
		t.Fatalf("Sources = %v, want [security_hub ta_check]", merged.Sources)
	}
	if merged.Status != "ERROR" {
		t.Fatalf("Status = %q, want worst status ERROR", merged.Status)
	}
	if merged.Region != "us-east-1" {
		t.Fatalf("Region = %q, want us-east-1 fallback", merged.Region)
	}
	if merged.ErrorCount != 3 || merged.WarningCount != 4 || merged.OKCount != 10 || merged.SuppressedCount != 2 {
		t.Fatalf("counts = (%d,%d,%d,%d), want (3,4,10,2)", merged.ErrorCount, merged.WarningCount, merged.OKCount, merged.SuppressedCount)
	}
	if derefStr(merged.Description) != "Security Hub check description" || derefStr(merged.RecommendedAction) != "Enable Block Public Access" {
		t.Fatalf("merged text fields = (%q, %q)", derefStr(merged.Description), derefStr(merged.RecommendedAction))
	}
	if derefStr(merged.LastUpdatedAt) != "2026-12-09T10:00:00Z" {
		t.Fatalf("LastUpdatedAt = %q, want latest", derefStr(merged.LastUpdatedAt))
	}
	if !merged.DeduplicatedAgainstSecurityHub || merged.CanonicalFindingUID != "cloud_security_finding:sh-finding-1" {
		t.Fatalf("dedup linkage lost: %+v", merged)
	}
	if !slices.Equal(merged.Pillars, []string{"operational_excellence", "security"}) {
		t.Fatalf("Pillars = %v", merged.Pillars)
	}
	if len(merged.AffectedResourceEdges) != 2 || merged.AffectedResourceEdges[0].ResourceUID != "res-1" || merged.AffectedResourceEdges[1].ResourceUID != "res-2" {
		t.Fatalf("AffectedResourceEdges = %#v", merged.AffectedResourceEdges)
	}

	if TrustedAdvisorStatusRank("ERROR") <= TrustedAdvisorStatusRank("WARNING") ||
		TrustedAdvisorStatusRank("WARNING") <= TrustedAdvisorStatusRank("OK") ||
		TrustedAdvisorStatusRank("OK") <= TrustedAdvisorStatusRank("UNKNOWN") {
		t.Fatal("TrustedAdvisorStatusRank order violated")
	}
}

func TestDeduplicateDetectorArchivedSummariesMonotonicPrecedence(t *testing.T) {
	t.Parallel()

	if got := DetectorArchivedSummaryObservedAtUnix(time.Time{}); got != 0 {
		t.Fatalf("zero time unix = %d, want 0", got)
	}
	t1 := time.Date(2026, 4, 15, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(time.Minute)
	if got := DetectorArchivedSummaryObservedAtUnix(t1); got != t1.UTC().UnixNano() {
		t.Fatalf("non-zero time unix = %d, want %d", got, t1.UTC().UnixNano())
	}

	if got := DeduplicateDetectorArchivedSummaries(nil); got != nil {
		t.Fatalf("nil input = %v, want nil", got)
	}
	if got := DeduplicateDetectorArchivedSummaries([]DetectorArchivedSummary{{DetectorUID: "  "}}); got != nil {
		t.Fatalf("blank uid input = %v, want nil", got)
	}

	// Token > ObservedAt > GenerationID > ArchivedFindingCount > len(ArchivedCountsByType).
	lowToken := DetectorArchivedSummary{DetectorUID: "d-b", FencingToken: 1, ObservedAt: t2, GenerationID: "gen-9", ArchivedFindingCount: 99}
	highToken := DetectorArchivedSummary{DetectorUID: "d-b", FencingToken: 2, ObservedAt: t1, GenerationID: "gen-1", ArchivedFindingCount: 3}
	highTokenNewObs := DetectorArchivedSummary{DetectorUID: "d-b", FencingToken: 2, ObservedAt: t2, GenerationID: "gen-1", ArchivedFindingCount: 4}
	highTokenNewGen := DetectorArchivedSummary{DetectorUID: "d-b", FencingToken: 2, ObservedAt: t2, GenerationID: "gen-2", ArchivedFindingCount: 5}
	tieHigherCount := DetectorArchivedSummary{DetectorUID: "d-a", FencingToken: 1, ObservedAt: t1, GenerationID: "gen-1", ArchivedFindingCount: 8}
	tieLowerCount := DetectorArchivedSummary{DetectorUID: "d-a", FencingToken: 1, ObservedAt: t1, GenerationID: "gen-1", ArchivedFindingCount: 2}

	got := DeduplicateDetectorArchivedSummaries([]DetectorArchivedSummary{
		highTokenNewGen, lowToken, highToken, highTokenNewObs, tieLowerCount, tieHigherCount,
	})
	if len(got) != 2 || got[0].DetectorUID != "d-a" || got[1].DetectorUID != "d-b" {
		t.Fatalf("sorted deduped UIDs mismatch: %+v", got)
	}
	if got[0].ArchivedFindingCount != 8 {
		t.Fatalf("d-a tie-breaker count = %d, want 8", got[0].ArchivedFindingCount)
	}
	if got[1].GenerationID != "gen-2" || got[1].ArchivedFindingCount != 5 {
		t.Fatalf("d-b winner = %+v, want gen-2 count=5", got[1])
	}
}
