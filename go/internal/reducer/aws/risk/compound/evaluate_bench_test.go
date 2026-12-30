// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package compound

import (
	"fmt"
	"testing"
	"time"
)

func BenchmarkEvaluateHostSignals(b *testing.B) {
	now := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)
	hosts := make([]HostRiskInput, 0, 200)
	imdsFalse := false
	imdsTrue := true
	pubTrue := true
	for i := range 200 {
		if i%4 == 0 {
			hosts = append(hosts, HostRiskInput{
				UID:                fmt.Sprintf("aws:111122223333:us-east-1:aws_ec2_instance:i-%04d", i),
				ResourceID:         fmt.Sprintf("i-%04d", i),
				AccountID:          "111122223333",
				Region:             "us-east-1",
				IMDSv2Required:     &imdsFalse,
				PublicIPAssociated: &pubTrue,
				ExposureEdges: []ExposureEdge{
					{EntryPointUID: "alb-1", ExposureMode: "alb_target", WAFPosture: "no_waf", OriginBypassRisk: true, SourceFactIDs: []string{"f-e"}},
				},
				BroadIAMGrants: []BroadIAMGrant{
					{RoleUID: "role-admin", WildcardTier: "full_admin", Service: "*", SourceFactIDs: []string{"f-iam"}},
				},
				UnrestrictedEgress: []EgressRule{
					{RuleUID: "r-all", CIDR: "0.0.0.0/0", SourceFactID: "f-sg"},
				},
				RepoLinks:      []RepoLink{{RepoID: "repo-1", LinkSource: "workload_uses"}},
				AdvisoryGroups: []AdvisoryGroup{{AdvisoryGroupID: "ag-1", CVEIDs: []string{"CVE-2024-9999"}}},
			})
		} else {
			hosts = append(hosts, HostRiskInput{
				UID:                fmt.Sprintf("aws:111122223333:us-east-1:aws_ec2_instance:i-%04d", i),
				ResourceID:         fmt.Sprintf("i-%04d", i),
				AccountID:          "111122223333",
				Region:             "us-east-1",
				IMDSv2Required:     &imdsTrue,
				PublicIPAssociated: &pubTrue,
				ExposureEdges: []ExposureEdge{
					{EntryPointUID: "alb-1", WAFPosture: "protected_l7", OriginBypassRisk: false},
				},
			})
		}
	}

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		total := 0
		for _, h := range hosts {
			total += len(EvaluateHostSignals(h, now))
		}
		if total == 0 {
			b.Fatal("expected findings across risky synthetic batch")
		}
	}
}
