// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package secgroup

import (
	"fmt"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

func buildLateralBenchmarkEnvelopes(vpcCount, hostsPerVPC int) []facts.Envelope {
	const acct, region = "111122223333", "us-east-1"
	envelopes := make([]facts.Envelope, 0, vpcCount*(3+hostsPerVPC*5)+2)

	for v := range vpcCount {
		vpcID := fmt.Sprintf("vpc-%03d", v)
		cidr := fmt.Sprintf("10.%d.0.0/16", (v%200)+1)
		sgHost := fmt.Sprintf("sg-host-%03d", v)
		sgRDS := fmt.Sprintf("sg-rds-%03d", v)
		envelopes = append(envelopes,
			lateralResourceEnv(fmt.Sprintf("f-vpc-%d", v), acct, region, "aws_ec2_vpc", vpcID, "", map[string]any{"cidr_block": cidr}, "available"),
			lateralResourceEnv(fmt.Sprintf("f-sgh-%d", v), acct, region, "aws_ec2_security_group", sgHost, "", map[string]any{"vpc_id": vpcID}, "active"),
			lateralResourceEnv(fmt.Sprintf("f-sgr-%d", v), acct, region, "aws_ec2_security_group", sgRDS, "", map[string]any{"vpc_id": vpcID}, "active"),
			lateralRuleEnv(fmt.Sprintf("f-reg-%d", v), sgHost, "egress", "tcp", 5432, 5432, "cidr_ipv4", "10.0.0.0/8"),
			lateralRuleEnv(fmt.Sprintf("f-rin-%d", v), sgRDS, "ingress", "tcp", 5432, 5432, "referenced_security_group", sgHost),
			lateralResourceEnv(fmt.Sprintf("f-vpce-%d", v), acct, region, "aws_vpc_endpoint", fmt.Sprintf("vpce-gw-%03d", v), "", map[string]any{
				"vpc_id": vpcID, "vpc_endpoint_type": "Gateway",
			}, "available"),
		)
		if v > 0 {
			prevVPC := fmt.Sprintf("vpc-%03d", v-1)
			prevSGRDS := fmt.Sprintf("sg-rds-%03d", v-1)
			prevCIDR := fmt.Sprintf("10.%d.0.0/16", ((v-1)%200)+1)
			pcxID := fmt.Sprintf("pcx-%03d", v)
			envelopes = append(envelopes,
				lateralResourceEnv(fmt.Sprintf("f-pcx-%d", v), acct, region, "aws_vpc_peering_connection", pcxID, "", map[string]any{
					"requester_vpc_id": vpcID, "accepter_vpc_id": prevVPC,
				}, "active"),
				lateralRuleEnv(fmt.Sprintf("f-rpin-%d", v), prevSGRDS, "ingress", "tcp", 5432, 5432, "cidr_ipv4", cidr),
				lateralRuleEnv(fmt.Sprintf("f-rpout-%d", v), sgHost, "egress", "tcp", 5432, 5432, "cidr_ipv4", prevCIDR),
			)
		}
		for h := range hostsPerVPC {
			instID := fmt.Sprintf("i-%03d-%03d", v, h)
			eniID := fmt.Sprintf("eni-%03d-%03d", v, h)
			rdsARN := fmt.Sprintf("arn:aws:rds:%s:%s:db:db-%03d-%03d", region, acct, v, h)
			envelopes = append(envelopes,
				lateralEC2PostureEnv(fmt.Sprintf("f-ec2-%d-%d", v, h), acct, region, instID),
				lateralRelationshipEnv(fmt.Sprintf("f-enih-%d-%d", v, h), acct, region, "ec2_network_interface_attached_to_resource", eniID, instID, "aws_ec2_instance", nil),
				lateralRelationshipEnv(fmt.Sprintf("f-enisg-%d-%d", v, h), acct, region, "ec2_network_interface_uses_security_group", eniID, sgHost, "aws_ec2_security_group", nil),
				lateralRelationshipEnv(fmt.Sprintf("f-eniv-%d-%d", v, h), acct, region, "ec2_network_interface_in_vpc", eniID, vpcID, "aws_ec2_vpc", nil),
				lateralResourceEnv(fmt.Sprintf("f-rds-%d-%d", v, h), acct, region, "aws_rds_db_instance", rdsARN, rdsARN, map[string]any{
					"vpc_id": vpcID, "vpc_security_group_ids": []any{sgRDS},
				}, "available"),
			)
		}
	}
	return envelopes
}

var lateralBenchRowSink int

func BenchmarkEvaluateVPCLateralReachability(b *testing.B) {
	// 4 VPCs * (5 EC2 + 5 RDS + 1 Gateway VPCE) = 44 lateral nodes.
	// Top-level benchmark enrolled in testdata/benchmarks/reducer-handler-budgets.txt
	// for scripts/verify-reducer-perf-gate.sh.
	envelopes := buildLateralBenchmarkEnvelopes(4, 5)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := ExtractVPCLateralReachabilityRows(envelopes)
		if err != nil {
			b.Fatalf("ExtractVPCLateralReachabilityRows() error = %v", err)
		}
		if len(res.Rows) == 0 {
			b.Fatal("ExtractVPCLateralReachabilityRows() emitted 0 rows")
		}
		lateralBenchRowSink = len(res.Rows)
	}
}

func BenchmarkEvaluateVPCLateralReachabilityScale(b *testing.B) {
	for _, tc := range []struct {
		name        string
		vpcCount    int
		hostsPerVPC int
	}{
		{name: "4vpcs_5hosts_44nodes", vpcCount: 4, hostsPerVPC: 5},
		{name: "8vpcs_15hosts_248nodes", vpcCount: 8, hostsPerVPC: 15},
	} {
		envelopes := buildLateralBenchmarkEnvelopes(tc.vpcCount, tc.hostsPerVPC)
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				res, err := ExtractVPCLateralReachabilityRows(envelopes)
				if err != nil {
					b.Fatalf("ExtractVPCLateralReachabilityRows() error = %v", err)
				}
				if len(res.Rows) == 0 {
					b.Fatal("ExtractVPCLateralReachabilityRows() emitted 0 rows")
				}
				lateralBenchRowSink = len(res.Rows)
			}
		})
	}
}
