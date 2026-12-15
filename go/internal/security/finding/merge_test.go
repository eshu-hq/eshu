// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"slices"
	"testing"
)

func strPtr(s string) *string     { return &s }
func floatPtr(f float64) *float64 { return &f }
func int64Ptr(n int64) *int64     { return &n }

func TestContributionKeyAndSeverityRank(t *testing.T) {
	t.Parallel()

	if got := ContributionKey(" AWS:111:us-east-1:guardduty ", " GuardDuty "); got != "AWS:111:us-east-1:guardduty|guardduty" {
		t.Fatalf("ContributionKey() = %q", got)
	}
	if got := ContributionKey("", "GuardDuty"); got != "|guardduty" {
		t.Fatalf("ContributionKey(empty scope) = %q", got)
	}

	ranks := []string{"CRITICAL", "high", "MEDIUM", "low", "informational", "other"}
	prev := 999
	for _, label := range ranks {
		rank := SeverityRank(label)
		if rank >= prev {
			t.Fatalf("SeverityRank(%q) = %d not strictly decreasing from %d", label, rank, prev)
		}
		prev = rank
	}
}

func TestMergeContributionsErrorsOnEmpty(t *testing.T) {
	t.Parallel()

	if _, err := MergeContributions("uid-empty", nil, nil); err == nil {
		t.Fatalf("expected error on empty contribution set")
	}
}

func TestMergeContributionsPriorityAndAggregation(t *testing.T) {
	t.Parallel()

	shKey := ContributionKey("aws:111:us-east-1:securityhub", "securityhub")
	gdKey := ContributionKey("aws:111:us-east-1:guardduty", "guardduty")

	sh := Contribution{
		ScopeID:       "aws:111:us-east-1:securityhub",
		SourceService: "securityhub",
		GenerationID:  "gen-sh",
		Provider:      "aws",
		AccountID:     "111",
		Region:        "us-east-1",
		FindingID:     "sh-finding-1",
		DedupKey:      "dedup-1",
		FindingType:   "UnauthorizedAccess:IAMUser/ConsoleLogin",
		SeverityLabel: "HIGH",
		RecordState:   "ACTIVE",
		Title:         strPtr("SecurityHub Title"),
		ConsoleURL:    strPtr("https://console.aws.amazon.com/securityhub/1"),
		SeverityScore: floatPtr(70),
		EventCount:    int64Ptr(2),
		FirstSeenAt:   strPtr("2026-12-08T10:00:00Z"),
		LastSeenAt:    strPtr("2026-12-08T11:00:00Z"),
		ActionSummary: &ActionSummary{ServiceName: strPtr("sts")},
		AffectedResourceEdges: []ResourceEdge{{
			ResourceUID: "arn:aws:ec2:us-east-1:111:instance/i-1",
			ResourceID:  "i-1",
		}},
	}
	gd := Contribution{
		ScopeID:       "aws:111:us-east-1:guardduty",
		SourceService: "guardduty",
		GenerationID:  "gen-gd",
		Provider:      "aws",
		AccountID:     "111",
		Region:        "us-east-1",
		FindingID:     "gd-finding-1",
		DedupKey:      "dedup-1",
		FindingType:   "UnauthorizedAccess:IAMUser/ConsoleLogin",
		SeverityLabel: "CRITICAL",
		RecordState:   "ACTIVE",
		SeverityScore: floatPtr(90),
		EventCount:    int64Ptr(5),
		FirstSeenAt:   strPtr("2026-12-08T09:00:00Z"),
		LastSeenAt:    strPtr("2026-12-08T12:00:00Z"),
		ActorSummary:  &ActorSummary{PrincipalARN: strPtr("arn:aws:iam::111:user/alice")},
		AffectedResourceEdges: []ResourceEdge{{
			ResourceUID: "arn:aws:iam::111:user/alice",
			ResourceID:  "alice",
		}},
	}

	merged, err := MergeContributions("finding-uid-1", map[string]Contribution{shKey: sh}, map[string]Contribution{gdKey: gd})
	if err != nil {
		t.Fatalf("MergeContributions() error = %v", err)
	}
	if merged.SourceService != "guardduty" {
		t.Fatalf("primary SourceService = %q, want guardduty", merged.SourceService)
	}
	if merged.SeverityLabel != "CRITICAL" || merged.SeverityRank != SeverityRank("CRITICAL") {
		t.Fatalf("Severity = (%q, %d), want CRITICAL", merged.SeverityLabel, merged.SeverityRank)
	}
	if merged.Title == nil || *merged.Title != "SecurityHub Title" {
		t.Fatalf("Title fallback lost: %#v", merged.Title)
	}
	if merged.EventCount == nil || *merged.EventCount != 5 {
		t.Fatalf("EventCount = %v, want 5", merged.EventCount)
	}
	if merged.SeverityScore == nil || *merged.SeverityScore != 90 {
		t.Fatalf("SeverityScore = %v, want 90", merged.SeverityScore)
	}
	if merged.ActionSummary == nil || merged.ActionSummary.ServiceName == nil || *merged.ActionSummary.ServiceName != "sts" {
		t.Fatalf("ActionSummary = %#v, want sts fallback", merged.ActionSummary)
	}
	if merged.ActorSummary == nil || merged.ActorSummary.PrincipalARN == nil {
		t.Fatalf("ActorSummary = %#v, want non-nil", merged.ActorSummary)
	}
	wantSources := []string{"guardduty", "securityhub"}
	if !slices.Equal(merged.SourceServices, wantSources) {
		t.Fatalf("SourceServices = %v, want %v", merged.SourceServices, wantSources)
	}
	wantScopes := []string{"aws:111:us-east-1:guardduty", "aws:111:us-east-1:securityhub"}
	if !slices.Equal(merged.ScopeIDs, wantScopes) {
		t.Fatalf("ScopeIDs = %v, want %v", merged.ScopeIDs, wantScopes)
	}
	if len(merged.AffectedResourceEdges) != 2 {
		t.Fatalf("AffectedResourceEdges len = %d, want 2: %#v", len(merged.AffectedResourceEdges), merged.AffectedResourceEdges)
	}
}

func TestMergeContributionsPrefersActiveOverSuppressedAndHigherLastSeen(t *testing.T) {
	t.Parallel()

	gdArchived := Contribution{
		ScopeID:       "aws:111:us-east-1:guardduty",
		SourceService: "guardduty",
		RecordState:   "ARCHIVED",
		SeverityLabel: "CRITICAL",
		LastSeenAt:    strPtr("2026-12-08T12:00:00Z"),
	}
	shActive := Contribution{
		ScopeID:       "aws:111:us-east-1:securityhub",
		SourceService: "securityhub",
		RecordState:   "ACTIVE",
		SeverityLabel: "HIGH",
		LastSeenAt:    strPtr("2026-12-08T11:00:00Z"),
	}
	merged, err := MergeContributions("uid-active-vs-archived", nil, map[string]Contribution{
		ContributionKey(gdArchived.ScopeID, gdArchived.SourceService): gdArchived,
		ContributionKey(shActive.ScopeID, shActive.SourceService):     shActive,
	})
	if err != nil {
		t.Fatalf("MergeContributions() error = %v", err)
	}
	if merged.SourceService != "securityhub" || merged.RecordState != "ACTIVE" {
		t.Fatalf("primary = (%q, %q), want (securityhub, ACTIVE)", merged.SourceService, merged.RecordState)
	}
}

func TestMergeContributionsComparesRFC3339InstantsAcrossOffsetsAndFractionalSeconds(t *testing.T) {
	t.Parallel()

	// Fractional seconds vs Z: 09:00:00Z is EARLIER than 09:00:00.5Z even though 'Z' > '.' in ASCII.
	// Timezone offset: 10:00:00+02:00 == 08:00:00Z, which is EARLIER than 09:00:00Z even though "10" > "09" in ASCII.
	earlyOffset := Contribution{
		ScopeID:       "scope-a",
		SourceService: "guardduty",
		RecordState:   "ACTIVE",
		FirstSeenAt:   strPtr("2026-12-08T10:00:00+02:00"), // 08:00:00Z
		LastSeenAt:    strPtr("2026-12-08T09:00:00Z"),      // 09:00:00Z
	}
	laterFractional := Contribution{
		ScopeID:       "scope-b",
		SourceService: "securityhub",
		RecordState:   "ACTIVE",
		FirstSeenAt:   strPtr("2026-12-08T09:00:00Z"),     // 09:00:00Z
		LastSeenAt:    strPtr("2026-12-08T09:00:00.500Z"), // 09:00:00.500Z
	}

	merged, err := MergeContributions("uid-rfc3339", nil, map[string]Contribution{
		ContributionKey(earlyOffset.ScopeID, earlyOffset.SourceService):         earlyOffset,
		ContributionKey(laterFractional.ScopeID, laterFractional.SourceService): laterFractional,
	})
	if err != nil {
		t.Fatalf("MergeContributions() error = %v", err)
	}
	if merged.FirstSeenAt == nil || *merged.FirstSeenAt != "2026-12-08T10:00:00+02:00" {
		t.Fatalf("FirstSeenAt = %v, want 2026-12-08T10:00:00+02:00 (08:00:00Z)", derefStr(merged.FirstSeenAt))
	}
	if merged.LastSeenAt == nil || *merged.LastSeenAt != "2026-12-08T09:00:00.500Z" {
		t.Fatalf("LastSeenAt = %v, want 2026-12-08T09:00:00.500Z", derefStr(merged.LastSeenAt))
	}

	// Tie-breaker order between identical source_service across two scopes must also use parsed instant.
	olderScope := Contribution{
		ScopeID:       "scope-older",
		SourceService: "guardduty",
		RecordState:   "ACTIVE",
		LastSeenAt:    strPtr("2026-12-08T09:00:00Z"),
	}
	newerScope := Contribution{
		ScopeID:       "scope-newer",
		SourceService: "guardduty",
		RecordState:   "ACTIVE",
		LastSeenAt:    strPtr("2026-12-08T09:00:00.250Z"),
	}
	tieBroken, err := MergeContributions("uid-rfc3339-tie", nil, map[string]Contribution{
		ContributionKey(olderScope.ScopeID, olderScope.SourceService): olderScope,
		ContributionKey(newerScope.ScopeID, newerScope.SourceService): newerScope,
	})
	if err != nil {
		t.Fatalf("MergeContributions(tie) error = %v", err)
	}
	if tieBroken.ScopeID != "scope-newer" {
		t.Fatalf("primary ScopeID = %q, want scope-newer (09:00:00.250Z > 09:00:00Z)", tieBroken.ScopeID)
	}
}

func TestMergeContributionsTimestampParseFallback(t *testing.T) {
	t.Parallel()

	c1 := Contribution{
		ScopeID:       "s1",
		SourceService: "guardduty",
		RecordState:   "ACTIVE",
		FirstSeenAt:   strPtr("2026-12-07-alpha"),
		LastSeenAt:    strPtr("2026-12-08-alpha"),
	}
	c2 := Contribution{
		ScopeID:       "s2",
		SourceService: "securityhub",
		RecordState:   "ACTIVE",
		FirstSeenAt:   strPtr("2026-12-08-beta"),
		LastSeenAt:    strPtr("2026-12-09-beta"),
	}
	merged, err := MergeContributions("uid-fallback", nil, map[string]Contribution{
		ContributionKey(c1.ScopeID, c1.SourceService): c1,
		ContributionKey(c2.ScopeID, c2.SourceService): c2,
	})
	if err != nil {
		t.Fatalf("MergeContributions() error = %v", err)
	}
	if derefStr(merged.FirstSeenAt) != "2026-12-07-alpha" || derefStr(merged.LastSeenAt) != "2026-12-09-beta" {
		t.Fatalf("fallback timestamps = (%q, %q), want (2026-12-07-alpha, 2026-12-09-beta)",
			derefStr(merged.FirstSeenAt), derefStr(merged.LastSeenAt))
	}
}

func TestRowToContributionPreservesFields(t *testing.T) {
	t.Parallel()

	row := Row{
		UID:           "uid-1",
		ScopeID:       "aws:111:us-east-1:guardduty",
		SourceService: " GuardDuty ",
		GenerationID:  "gen-1",
		AccountID:     "111",
		Region:        "us-east-1",
		FindingID:     "f-1",
		DedupKey:      "d-1",
		RecordState:   "ACTIVE",
		Title:         strPtr("Title"),
		AffectedResourceEdges: []ResourceEdge{{
			ResourceUID: "r-1",
		}},
	}
	contrib := RowToContribution(row)
	if contrib.SourceService != "guardduty" || contrib.ScopeID != row.ScopeID || len(contrib.AffectedResourceEdges) != 1 {
		t.Fatalf("RowToContribution() = %+v", contrib)
	}
}

func TestMergeContributionsActorSessionIdentityAndIsSample(t *testing.T) {
	t.Parallel()

	boolPtr := func(b bool) *bool { return &b }

	t.Run("coalesces actor session identity across sources", func(t *testing.T) {
		t.Parallel()
		gd := Contribution{
			ScopeID:       "aws:123:us-east-1:guardduty",
			SourceService: "guardduty",
			RecordState:   "ACTIVE",
			ActorSummary: &ActorSummary{
				PrincipalARN:    strPtr("arn:aws:sts::123:assumed-role/app/alice@example.com"),
				PrincipalID:     strPtr("AROAEXAMPLE:alice@example.com"),
				RoleSessionName: strPtr("alice@example.com"),
			},
		}
		sh := Contribution{
			ScopeID:       "aws:123:us-east-1:securityhub",
			SourceService: "securityhub",
			RecordState:   "ACTIVE",
			ActorSummary: &ActorSummary{
				PrincipalID:     strPtr("AROAOTHER:bob"),
				RoleSessionName: strPtr("bob"),
				UserName:        strPtr("app"),
				AccessKeyID:     strPtr("ASIAEXAMPLE123"),
			},
		}
		merged, err := MergeContributions("uid-actor-session", nil, map[string]Contribution{
			ContributionKey(gd.ScopeID, gd.SourceService): gd,
			ContributionKey(sh.ScopeID, sh.SourceService): sh,
		})
		if err != nil {
			t.Fatalf("MergeContributions() error = %v", err)
		}
		if merged.ActorSummary == nil {
			t.Fatal("ActorSummary = nil, want populated")
		}
		if got := derefStr(merged.ActorSummary.PrincipalID); got != "AROAEXAMPLE:alice@example.com" {
			t.Fatalf("PrincipalID = %q, want AROAEXAMPLE:alice@example.com", got)
		}
		if got := derefStr(merged.ActorSummary.RoleSessionName); got != "alice@example.com" {
			t.Fatalf("RoleSessionName = %q, want alice@example.com", got)
		}
		if got := derefStr(merged.ActorSummary.UserName); got != "app" {
			t.Fatalf("UserName = %q, want app (fallback from securityhub)", got)
		}
		if got := derefStr(merged.ActorSummary.AccessKeyID); got != "ASIAEXAMPLE123" {
			t.Fatalf("AccessKeyID = %q, want ASIAEXAMPLE123", got)
		}
	})

	t.Run("is_sample coalescing matrix", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name     string
			contribs []Contribution
			want     *bool
		}{
			{
				name: "active true beats active false regardless of priority",
				contribs: []Contribution{
					{ScopeID: "s1", SourceService: "guardduty", RecordState: "ACTIVE", IsSample: boolPtr(false)},
					{ScopeID: "s2", SourceService: "securityhub", RecordState: "ACTIVE", IsSample: boolPtr(true)},
				},
				want: boolPtr(true),
			},
			{
				name: "active true beats active nil",
				contribs: []Contribution{
					{ScopeID: "s1", SourceService: "guardduty", RecordState: "ACTIVE", IsSample: boolPtr(true)},
					{ScopeID: "s2", SourceService: "securityhub", RecordState: "ACTIVE", IsSample: nil},
				},
				want: boolPtr(true),
			},
			{
				name: "active false beats active nil",
				contribs: []Contribution{
					{ScopeID: "s1", SourceService: "guardduty", RecordState: "ACTIVE", IsSample: nil},
					{ScopeID: "s2", SourceService: "securityhub", RecordState: "ACTIVE", IsSample: boolPtr(false)},
				},
				want: boolPtr(false),
			},
			{
				name: "all unset remains nil without fabricating false",
				contribs: []Contribution{
					{ScopeID: "s1", SourceService: "guardduty", RecordState: "ACTIVE", IsSample: nil},
					{ScopeID: "s2", SourceService: "securityhub", RecordState: "ACTIVE", IsSample: nil},
				},
				want: nil,
			},
			{
				name: "archived true does not override active false",
				contribs: []Contribution{
					{ScopeID: "s1", SourceService: "guardduty", RecordState: "ARCHIVED", IsSample: boolPtr(true)},
					{ScopeID: "s2", SourceService: "securityhub", RecordState: "ACTIVE", IsSample: boolPtr(false)},
				},
				want: boolPtr(false),
			},
			{
				name: "archived true does not override active nil",
				contribs: []Contribution{
					{ScopeID: "s1", SourceService: "guardduty", RecordState: "ARCHIVED", IsSample: boolPtr(true)},
					{ScopeID: "s2", SourceService: "securityhub", RecordState: "ACTIVE", IsSample: nil},
				},
				want: nil,
			},
			{
				name: "archived only preserves true",
				contribs: []Contribution{
					{ScopeID: "s1", SourceService: "guardduty", RecordState: "ARCHIVED", IsSample: boolPtr(true)},
				},
				want: boolPtr(true),
			},
		}
		for _, tc := range cases {
			tc := tc
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				in := make(map[string]Contribution, len(tc.contribs))
				for _, c := range tc.contribs {
					in[ContributionKey(c.ScopeID, c.SourceService)] = c
				}
				merged, err := MergeContributions("uid-"+tc.name, nil, in)
				if err != nil {
					t.Fatalf("MergeContributions() error = %v", err)
				}
				if tc.want == nil {
					if merged.IsSample != nil {
						t.Fatalf("IsSample = %v, want nil", *merged.IsSample)
					}
					return
				}
				if merged.IsSample == nil || *merged.IsSample != *tc.want {
					t.Fatalf("IsSample = %v, want %v", merged.IsSample, *tc.want)
				}
			})
		}
	})

	t.Run("RowToContribution preserves IsSample and ActorSummary", func(t *testing.T) {
		t.Parallel()
		row := Row{
			UID:           "uid-row-sample",
			ScopeID:       "aws:123:us-east-1:guardduty",
			SourceService: "guardduty",
			RecordState:   "ACTIVE",
			IsSample:      boolPtr(true),
			ActorSummary: &ActorSummary{
				PrincipalID:     strPtr("AROA:alice"),
				RoleSessionName: strPtr("alice"),
				UserName:        strPtr("app-role"),
			},
		}
		c := RowToContribution(row)
		if c.IsSample == nil || !*c.IsSample {
			t.Fatalf("RowToContribution().IsSample = %v, want true", c.IsSample)
		}
		if c.ActorSummary == nil || derefStr(c.ActorSummary.RoleSessionName) != "alice" {
			t.Fatalf("RowToContribution().ActorSummary = %+v", c.ActorSummary)
		}
	})
}

func TestCanonicalizeTimestampLexicographicalOrder(t *testing.T) {
	t.Parallel()

	// All 3 boundary cases where variable-width RFC3339 strings disagree with
	// chronological order under lexicographical comparison:
	for _, tc := range []struct {
		name   string
		a, b   string
		wantLT bool
		wantGT bool
	}{
		{
			name:   "fractional stored after whole-second until",
			a:      "2026-12-15T12:00:00.123Z",
			b:      "2026-12-15T12:00:00Z",
			wantGT: true,
		},
		{
			name:   "whole-second stored before fractional since",
			a:      "2026-12-15T12:00:00Z",
			b:      "2026-12-15T12:00:00.123Z",
			wantLT: true,
		},
		{
			name:   "positive timezone offset before UTC since",
			a:      "2026-12-08T10:00:00+02:00",
			b:      "2026-12-08T09:00:00Z",
			wantLT: true,
		},
		{
			name: "equivalent instants across offset and fractional width compare equal",
			a:    "2026-12-08T10:00:00+02:00",
			b:    "2026-12-08T08:00:00.000Z",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ca, cb := CanonicalizeTimestamp(tc.a), CanonicalizeTimestamp(tc.b)
			if (ca < cb) != tc.wantLT || (ca > cb) != tc.wantGT {
				t.Fatalf("CanonicalizeTimestamp(%q)=%q vs (%q)=%q: lt=%v gt=%v, want lt=%v gt=%v",
					tc.a, ca, tc.b, cb, ca < cb, ca > cb, tc.wantLT, tc.wantGT)
			}
		})
	}

	if got := CanonicalizeTimestamp(""); got != "" {
		t.Fatalf("CanonicalizeTimestamp(empty) = %q, want empty", got)
	}
	if got := CanonicalizeTimestamp("legacy-non-rfc3339"); got != "legacy-non-rfc3339" {
		t.Fatalf("CanonicalizeTimestamp(invalid) = %q, want untouched", got)
	}
}
