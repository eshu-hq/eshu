// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package remediation

import (
	"slices"
	"testing"
	"time"

	workitemv1 "github.com/eshu-hq/eshu-sdk/factschema/workitem/v1"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
)

func strPtr(s string) *string { return &s }
func boolPtr(b bool) *bool    { return &b }

func TestCorrelateWorkItemsPositiveNegativeAndAmbiguous(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)

	accounts := []cloudposture.AccountMetadataRow{
		{
			AccountID: "123456789012", Alias: "app-prod-account",
			Environment: cloudposture.AccountEnvProd,
			Tags:        map[string]string{"team": "checkout", "tier": "shared-web"},
		},
		{
			AccountID: "222222222222", Alias: "app-stage-account",
			Environment: cloudposture.AccountEnvNonProd,
			Tags:        map[string]string{"team": "billing", "tier": "shared-web"},
		},
		{
			AccountID: "333333333333", Alias: "dup-alias-account",
			Environment: cloudposture.AccountEnvProd,
		},
		{
			AccountID: "444444444444", Alias: "dup-alias-account",
			Environment: cloudposture.AccountEnvNonProd,
		},
	}

	posture := []cloudposture.PostureRow{
		{
			AccountID: "123456789012", Region: "us-east-1", ResourceType: "AWS_EC2_INSTANCE",
			ResourceID: "i-0123456789abcdef0", ScanStatus: "ACTIVE", LastScannedAt: timePtr(now),
		},
		{
			AccountID: "123456789012", Region: "us-east-1", ResourceType: "AWS_ECR_CONTAINER_IMAGE",
			ResourceID: "sha256:aaa", RepositoryName: "checkout-api", ScanStatus: "ACTIVE", LastScannedAt: timePtr(now),
		},
		{
			AccountID: "123456789012", Region: "us-east-1", ResourceType: "AWS_ECR_CONTAINER_IMAGE",
			ResourceID: "sha256:bbb", RepositoryName: "shared-base-image", ScanStatus: "ACTIVE", LastScannedAt: timePtr(now),
		},
		{
			AccountID: "222222222222", Region: "us-east-1", ResourceType: "AWS_ECR_CONTAINER_IMAGE",
			ResourceID: "sha256:ccc", RepositoryName: "shared-base-image", ScanStatus: "ACTIVE", LastScannedAt: timePtr(now),
		},
	}

	taChecks := []cloudposture.TrustedAdvisorCheckRow{
		{AccountID: "123456789012", CheckID: "ta-chk-s3-public", Name: "S3 Public Access", Status: "ERROR"},
	}

	regressions := []AMIRegressionSignal{
		{
			AccountID:        "123456789012",
			Region:           "us-east-1",
			LaunchTemplateID: "lt-0a1b2c3d4e5f67890",
			AutoScalingGroup: "checkout-web-asg",
			PreviousAMIID:    "ami-0aaaa1111bbbb2222",
			RegressedAMIID:   "ami-0cccc3333dddd4444",
			ReintroducedCVEs: []string{"CVE-2026-5555"},
		},
	}

	items := []WorkItem{
		// Positive 1: Exact 12-digit account ID + CVE
		{WorkItemKey: "SEC-101", Title: "Patch CVE-2026-0001 in account 123456789012"},
		// Positive 2: Unique account alias
		{WorkItemKey: "SEC-102", Title: "Harden OS baseline", Labels: []string{"app-prod-account"}},
		// Positive 3: Exact EC2 instance ID (must NOT falsely trigger 12-digit account regex even if numeric)
		{WorkItemKey: "SEC-103", Title: "Rebuild i-0123456789abcdef0"},
		// Positive 4: Unique ECR repository name
		{WorkItemKey: "SEC-104", Title: "Upgrade base layer for checkout-api"},
		// Positive 5: Trusted Advisor check ID
		{WorkItemKey: "SEC-105", Title: "Remediate Trusted Advisor ta-chk-s3-public"},
		// Positive 6: Fleet / ASG + Launch Template ID
		{WorkItemKey: "SEC-106", Title: "Roll checkout-web-asg onto patched AMI", Description: "Template lt-0a1b2c3d4e5f67890"},
		// Positive 7: Unique account tag match
		{WorkItemKey: "SEC-107", Title: "Patch fleet", Labels: []string{"checkout"}},
		// Negative 1: Completely unrelated ticket (must stay unlinked, never fabricated)
		{WorkItemKey: "UI-201", Title: "Update homepage footer copy", Labels: []string{"frontend", "q2"}},
		// Negative 2: Timestamp (14 digits) must NOT match as 12-digit AWS account ID
		{WorkItemKey: "UI-202", Title: "Release build 20260615120000 deployment notes"},
		// Ambiguous 1: Duplicate alias across accounts 333333333333 & 444444444444
		{WorkItemKey: "SEC-301", Title: "Patch dup-alias-account servers"},
		// Ambiguous 2: Label matching tag across multiple accounts without disambiguating ID
		{WorkItemKey: "SEC-302", Title: "Update web servers", Labels: []string{"shared-web"}},
		// Ambiguous 3: ECR repository name present in two accounts without account disambiguator
		{WorkItemKey: "SEC-303", Title: "Rebuild shared-base-image"},
		// Disambiguated positive: shared-base-image WITH explicit 12-digit account ID
		{WorkItemKey: "SEC-304", Title: "Rebuild shared-base-image in 222222222222"},
	}

	res := CorrelateWorkItems(CorrelationInput{
		WorkItems:            items,
		Accounts:             accounts,
		Posture:              posture,
		TrustedAdvisorChecks: taChecks,
		Regressions:          regressions,
	})

	if res.Summary.TotalWorkItems != len(items) {
		t.Fatalf("TotalWorkItems = %d, want %d", res.Summary.TotalWorkItems, len(items))
	}
	if res.Summary.MatchedWorkItems != 8 {
		t.Fatalf("MatchedWorkItems = %d, want 8", res.Summary.MatchedWorkItems)
	}
	if res.Summary.AmbiguousWorkItems != 3 {
		t.Fatalf("AmbiguousWorkItems = %d, want 3", res.Summary.AmbiguousWorkItems)
	}
	if res.Summary.UnlinkedWorkItems != 2 {
		t.Fatalf("UnlinkedWorkItems = %d, want 2", res.Summary.UnlinkedWorkItems)
	}

	byKey := map[string]TicketCorrelation{}
	for _, c := range res.Correlations {
		byKey[c.WorkItemKey] = c
	}

	if c := byKey["SEC-101"]; c.MatchStatus != MatchMatched || !slices.Equal(c.AccountIDs, []string{"123456789012"}) || !slices.Equal(c.CVEIDs, []string{"CVE-2026-0001"}) {
		t.Fatalf("unexpected SEC-101: %+v", c)
	}
	if c := byKey["SEC-102"]; c.MatchStatus != MatchMatched || !slices.Equal(c.AccountIDs, []string{"123456789012"}) {
		t.Fatalf("unexpected SEC-102: %+v", c)
	}
	if c := byKey["SEC-103"]; c.MatchStatus != MatchMatched || !slices.Equal(c.InstanceIDs, []string{"i-0123456789abcdef0"}) || !slices.Equal(c.AccountIDs, []string{"123456789012"}) {
		t.Fatalf("unexpected SEC-103: %+v", c)
	}
	if c := byKey["SEC-104"]; c.MatchStatus != MatchMatched || !slices.Equal(c.ECRRepositories, []string{"checkout-api"}) || !slices.Equal(c.AccountIDs, []string{"123456789012"}) {
		t.Fatalf("unexpected SEC-104: %+v", c)
	}
	if c := byKey["SEC-105"]; c.MatchStatus != MatchMatched || !slices.Equal(c.TrustedAdvisorCheckIDs, []string{"ta-chk-s3-public"}) {
		t.Fatalf("unexpected SEC-105: %+v", c)
	}
	if c := byKey["SEC-106"]; c.MatchStatus != MatchMatched || !slices.Equal(c.Fleets, []string{"checkout-web-asg"}) || !slices.Equal(c.LaunchTemplateIDs, []string{"lt-0a1b2c3d4e5f67890"}) {
		t.Fatalf("unexpected SEC-106: %+v", c)
	}
	if c := byKey["SEC-107"]; c.MatchStatus != MatchMatched || !slices.Equal(c.AccountIDs, []string{"123456789012"}) {
		t.Fatalf("unexpected SEC-107: %+v", c)
	}
	if c := byKey["UI-201"]; c.MatchStatus != MatchUnlinked {
		t.Fatalf("UI-201 must be unlinked, got %+v", c)
	}
	if c := byKey["UI-202"]; c.MatchStatus != MatchUnlinked {
		t.Fatalf("UI-202 timestamp must be unlinked, got %+v", c)
	}
	if c := byKey["SEC-301"]; c.MatchStatus != MatchAmbiguous || !slices.Equal(c.CandidateAccountIDs, []string{"333333333333", "444444444444"}) || len(c.AccountIDs) != 0 {
		t.Fatalf("SEC-301 must be ambiguous with candidates, got %+v", c)
	}
	if c := byKey["SEC-302"]; c.MatchStatus != MatchAmbiguous || !slices.Equal(c.CandidateAccountIDs, []string{"123456789012", "222222222222"}) || len(c.AccountIDs) != 0 {
		t.Fatalf("SEC-302 must be ambiguous with candidates, got %+v", c)
	}
	if c := byKey["SEC-303"]; c.MatchStatus != MatchAmbiguous || !slices.Equal(c.CandidateAccountIDs, []string{"123456789012", "222222222222"}) || len(c.AccountIDs) != 0 {
		t.Fatalf("SEC-303 must be ambiguous with candidates, got %+v", c)
	}
	if c := byKey["SEC-304"]; c.MatchStatus != MatchMatched || !slices.Equal(c.AccountIDs, []string{"222222222222"}) || !slices.Equal(c.ECRRepositories, []string{"shared-base-image"}) {
		t.Fatalf("SEC-304 should be disambiguated by explicit account ID, got %+v", c)
	}
}

func TestCorrelateNumericInstanceIDDoesNotMatchAccountID(t *testing.T) {
	t.Parallel()

	res := CorrelateWorkItems(CorrelationInput{
		WorkItems: []WorkItem{
			{WorkItemKey: "SEC-110", Title: "Patch instance i-123456789012"},
		},
	})
	if len(res.Correlations) != 1 {
		t.Fatalf("len(Correlations) = %d, want 1", len(res.Correlations))
	}
	c := res.Correlations[0]
	if c.MatchStatus != MatchMatched || !slices.Equal(c.InstanceIDs, []string{"i-123456789012"}) {
		t.Fatalf("unexpected correlation: %+v", c)
	}
	if len(c.AccountIDs) != 0 {
		t.Fatalf("numeric instance ID must not be misparsed as 12-digit account ID: %+v", c.AccountIDs)
	}
}

func TestWorkItemFromFactRecordPreservesRedactedFields(t *testing.T) {
	t.Parallel()

	rec := workitemv1.WorkItemRecord{
		Provider:           "jira_cloud",
		ProviderWorkItemID: "10042",
		WorkItemKey:        "SEC-501",
		ProjectKey:         strPtr("SEC"),
		IssueTypeName:      strPtr("Bug"),
		StatusName:         strPtr("In Progress"),
		Summary:            strPtr(""),
		AssigneePresent:    boolPtr(true),
		CreatedAt:          strPtr("2026-06-01T10:00:00Z"),
		UpdatedAt:          strPtr("2026-06-10T10:00:00Z"),
	}
	item := WorkItemFromFactRecord(rec)
	if item.WorkItemKey != "SEC-501" || item.ProjectKey != "SEC" || item.Status != "In Progress" {
		t.Fatalf("unexpected mapped WorkItem: %+v", item)
	}
	if item.AssigneePresent == nil || !*item.AssigneePresent {
		t.Fatalf("AssigneePresent must be preserved for redacted records")
	}
	if item.UpdatedAt == nil || item.UpdatedAt.UTC().Format(time.RFC3339) != "2026-06-10T10:00:00Z" {
		t.Fatalf("unexpected UpdatedAt: %v", item.UpdatedAt)
	}
}
