// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"fmt"
	"testing"
)

func BenchmarkMergeContributionsScaled(b *testing.B) {
	first := "2026-01-01T00:00:00Z"
	last := "2026-01-02T00:00:00Z"
	score := 8.5
	count := int64(4)
	title := "UnauthorizedAccess:EC2/SSHBruteForce"

	for _, n := range []int{100, 1000, 5000} {
		b.Run(fmt.Sprintf("findings_%d", n), func(b *testing.B) {
			uids := make([]string, n)
			existing := make([]map[string]Contribution, n)
			incoming := make([]map[string]Contribution, n)
			for i := range n {
				uids[i] = fmt.Sprintf("cloud_security_finding:aws:123456789012:us-east-1:dk-%05d", i)
				existing[i] = map[string]Contribution{
					ContributionKey("aws:123456789012:us-east-1:guardduty", "guardduty"): {
						ScopeID: "aws:123456789012:us-east-1:guardduty", SourceService: "guardduty",
						GenerationID: "gen-1", Provider: "aws", AccountID: "123456789012", Region: "us-east-1",
						FindingID: fmt.Sprintf("gd-%05d", i), DedupKey: fmt.Sprintf("dk-%05d", i),
						FindingType: "UnauthorizedAccess:EC2/SSHBruteForce", SeverityLabel: "HIGH", RecordState: "ACTIVE",
						Title: &title, SeverityScore: &score, FirstSeenAt: &first, LastSeenAt: &last, EventCount: &count,
						AffectedResourceEdges: []ResourceEdge{{ResourceUID: "uid-ec2-1", ResourceID: "i-12345"}},
					},
				}
				incoming[i] = map[string]Contribution{
					ContributionKey("aws:123456789012:us-east-1:securityhub", "securityhub"): {
						ScopeID: "aws:123456789012:us-east-1:securityhub", SourceService: "securityhub",
						GenerationID: "gen-2", Provider: "aws", AccountID: "123456789012", Region: "us-east-1",
						FindingID: fmt.Sprintf("sh-%05d", i), DedupKey: fmt.Sprintf("dk-%05d", i),
						FindingType: "UnauthorizedAccess:EC2/SSHBruteForce", SeverityLabel: "HIGH", RecordState: "ACTIVE",
						Title: &title, SeverityScore: &score, FirstSeenAt: &first, LastSeenAt: &last, EventCount: &count,
						AffectedResourceEdges: []ResourceEdge{{ResourceUID: "uid-ec2-1", ResourceID: "i-12345"}},
					},
				}
			}
			b.ResetTimer()
			for b.Loop() {
				for i := range n {
					if _, err := MergeContributions(uids[i], existing[i], incoming[i]); err != nil {
						b.Fatalf("MergeContributions: %v", err)
					}
				}
			}
		})
	}
}
