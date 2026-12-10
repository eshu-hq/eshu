// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package remediation

import (
	"slices"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
)

func TestCorrelateRegressionAmbiguousNotOverriddenByCVEOrTAAndNoFabricatedECRLink(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	accounts := []cloudposture.AccountMetadataRow{
		{AccountID: "111111111111", Alias: "dup-prod"},
		{AccountID: "222222222222", Alias: "dup-prod"},
		{AccountID: "333333333333", Alias: "other-prod"},
	}
	posture := []cloudposture.PostureRow{
		{AccountID: "111111111111", Region: "us-east-1", ResourceType: "AWS_ECR_CONTAINER_IMAGE", ResourceID: "sha256:a", RepositoryName: "shared-repo", ScanStatus: "ACTIVE", LastScannedAt: timePtr(now)},
		{AccountID: "222222222222", Region: "us-east-1", ResourceType: "AWS_ECR_CONTAINER_IMAGE", ResourceID: "sha256:b", RepositoryName: "shared-repo", ScanStatus: "ACTIVE", LastScannedAt: timePtr(now)},
	}
	taChecks := []cloudposture.TrustedAdvisorCheckRow{
		{AccountID: "111111111111", CheckID: "ta-chk-unique", Status: "ERROR", LastUpdatedAt: timePtr(now)},
	}

	items := []WorkItem{
		// Ambiguous alias + CVE MUST stay MatchAmbiguous!
		{WorkItemKey: "SEC-A1", Title: "Patch CVE-2026-0001 in dup-prod"},
		// Ambiguous ECR repo + CVE MUST stay MatchAmbiguous!
		{WorkItemKey: "SEC-A2", Title: "Patch CVE-2026-0002 in shared-repo"},
		// Ambiguous alias + TA check MUST stay MatchAmbiguous!
		{WorkItemKey: "SEC-A3", Title: "Fix ta-chk-unique in dup-prod"},
		// Disjoint explicit account (333333333333) + shared-repo (only in 111/222) MUST NOT fabricate shared-repo ownership in 333333333333!
		{WorkItemKey: "SEC-A4", Title: "Audit account 333333333333 and compare shared-repo"},
	}

	res := CorrelateWorkItems(CorrelationInput{
		WorkItems:            items,
		Accounts:             accounts,
		Posture:              posture,
		TrustedAdvisorChecks: taChecks,
	})
	byKey := map[string]TicketCorrelation{}
	for _, c := range res.Correlations {
		byKey[c.WorkItemKey] = c
	}

	for _, key := range []string{"SEC-A1", "SEC-A2", "SEC-A3"} {
		if c := byKey[key]; c.MatchStatus != MatchAmbiguous {
			t.Fatalf("%s must be MatchAmbiguous even with CVE/TA ID, got %+v", key, c)
		}
	}
	if c := byKey["SEC-A4"]; len(c.ECRRepositories) != 0 || !slices.Equal(c.AccountIDs, []string{"333333333333"}) {
		t.Fatalf("SEC-A4 must not fabricate shared-repo link onto disjoint account 333333333333, got %+v", c)
	}
}

func TestCorrelateRegressionAdjacentAccountsUUIDMaskingAndSpoofing(t *testing.T) {
	t.Parallel()

	accounts := []cloudposture.AccountMetadataRow{
		{AccountID: "111111111111", Alias: "prod-one"},
		{AccountID: "222222222222", Alias: "prod-two"},
		{AccountID: "333333333333", Alias: "dup-env"},
		{AccountID: "444444444444", Alias: "dup-env"},
	}
	items := []WorkItem{
		// Adjacent comma-separated and space-separated account IDs must extract BOTH!
		{WorkItemKey: "SEC-B1", Title: "Patch 111111111111,222222222222"},
		{WorkItemKey: "SEC-B2", Title: "Patch 111111111111 222222222222"},
		// UUID ending in 12 digits matching a known account must be masked!
		{WorkItemKey: "SEC-B3", Title: "Trace request 550e8400-e29b-41d4-a716-111111111111"},
		// Hyphenated AWS resource IDs (vol-, sg-, snap-) with 12 digits must be masked!
		{WorkItemKey: "SEC-B4", Title: "Check vol-111111111111 and sg-222222222222"},
		// Bare 12-digit timestamp must NOT spoof account ID or suppress alias ambiguity!
		{WorkItemKey: "SEC-B5", Title: "Deploy build 202606151200 to dup-env"},
		// Bare 12-digit order number with no known account / no context must stay unlinked!
		{WorkItemKey: "SEC-B6", Title: "Invoice 202606151200 received"},
	}

	res := CorrelateWorkItems(CorrelationInput{
		WorkItems: items,
		Accounts:  accounts,
	})
	byKey := map[string]TicketCorrelation{}
	for _, c := range res.Correlations {
		byKey[c.WorkItemKey] = c
	}

	if c := byKey["SEC-B1"]; !slices.Equal(c.AccountIDs, []string{"111111111111", "222222222222"}) {
		t.Fatalf("SEC-B1 comma-separated accounts must extract both, got %+v", c)
	}
	if c := byKey["SEC-B2"]; !slices.Equal(c.AccountIDs, []string{"111111111111", "222222222222"}) {
		t.Fatalf("SEC-B2 space-separated accounts must extract both, got %+v", c)
	}
	if c := byKey["SEC-B3"]; c.MatchStatus != MatchUnlinked || len(c.AccountIDs) != 0 {
		t.Fatalf("SEC-B3 UUID must not match account ID, got %+v", c)
	}
	if c := byKey["SEC-B4"]; c.MatchStatus != MatchUnlinked || len(c.AccountIDs) != 0 {
		t.Fatalf("SEC-B4 vol-/sg- resource IDs must not match account ID, got %+v", c)
	}
	if c := byKey["SEC-B5"]; c.MatchStatus != MatchAmbiguous || len(c.AccountIDs) != 0 {
		t.Fatalf("SEC-B5 12-digit timestamp must not spoof account or skip dup-env ambiguity, got %+v", c)
	}
	if c := byKey["SEC-B6"]; c.MatchStatus != MatchUnlinked {
		t.Fatalf("SEC-B6 12-digit invoice number must stay unlinked, got %+v", c)
	}
}

func TestCorrelateRegressionARNWrappedInstanceAndExternalLinkURLNoise(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	accounts := []cloudposture.AccountMetadataRow{
		{AccountID: "111111111111", Alias: "dev"},
	}
	posture := []cloudposture.PostureRow{
		{
			AccountID: "123456789012", Region: "us-east-1", ResourceType: "AWS_EC2_INSTANCE",
			ResourceID: "arn:aws:ec2:us-east-1:123456789012:instance/i-0abc123456789def0",
			ScanStatus: "ACTIVE", LastScannedAt: timePtr(now),
		},
		{
			AccountID: "222222222222", Region: "us-east-1", ResourceType: "AWS_ECR_CONTAINER_IMAGE",
			ResourceID: "sha256:abc", RepositoryName: "api",
			ScanStatus: "ACTIVE", LastScannedAt: timePtr(now),
		},
	}

	items := []WorkItem{
		// Ticket mentions bare instance ID; posture stored ARN-wrapped ResourceID -> must resolve account 123456789012!
		{WorkItemKey: "SEC-C1", Title: "Patch i-0abc123456789def0"},
		// Unrelated ticket with ExternalLinks URL containing /dev/api/ must NOT match alias "dev" or repo "api"!
		{
			WorkItemKey:   "DOC-C2",
			Title:         "Update onboarding runbook",
			ExternalLinks: []string{"https://docs.example.com/dev/api/getting-started"},
		},
	}

	res := CorrelateWorkItems(CorrelationInput{
		WorkItems: items,
		Accounts:  accounts,
		Posture:   posture,
	})
	byKey := map[string]TicketCorrelation{}
	for _, c := range res.Correlations {
		byKey[c.WorkItemKey] = c
	}

	if c := byKey["SEC-C1"]; c.MatchStatus != MatchMatched || !slices.Equal(c.AccountIDs, []string{"123456789012"}) {
		t.Fatalf("SEC-C1 must resolve account from ARN-wrapped instance posture, got %+v", c)
	}
	if c := byKey["DOC-C2"]; c.MatchStatus != MatchUnlinked {
		t.Fatalf("DOC-C2 doc URL /dev/api/ must not false-match alias/repo, got %+v", c)
	}
}
