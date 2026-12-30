// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package compound

import (
	"slices"
	"testing"
	"time"
)

func boolPtr(v bool) *bool    { return &v }
func int64Ptr(v int64) *int64 { return &v }

func TestEvaluateHostSignals_CriticalCompoundHost(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)
	in := HostRiskInput{
		UID:                "aws:111122223333:us-east-1:aws_ec2_instance:i-crit",
		ARN:                "arn:aws:ec2:us-east-1:111122223333:instance/i-crit",
		ResourceID:         "i-crit",
		Name:               "payments-api",
		AccountID:          "111122223333",
		Region:             "us-east-1",
		Environment:        "prod",
		IMDSv2Required:     boolPtr(false),
		IMDSHTTPEndpoint:   "enabled",
		PublicIPAssociated: boolPtr(true),
		IndirectlyExposed:  boolPtr(true),
		ExposureEdges: []ExposureEdge{
			{
				EntryPointUID:    "aws:111122223333:us-east-1:aws_elbv2_load_balancer:alb-1",
				EntryPointName:   "pub-alb",
				ExposureMode:     "alb_target",
				WAFPosture:       "no_waf",
				OriginBypassRisk: true,
				SourceFactIDs:    []string{"fact-exp-1"},
			},
		},
		BroadIAMGrants: []BroadIAMGrant{
			{
				RoleUID:       "aws:111122223333:global:aws_iam_role:role-admin",
				RoleARN:       "arn:aws:iam::111122223333:role/role-admin",
				RoleName:      "role-admin",
				ScopeUID:      "scope-admin",
				ScopeKind:     "account",
				Service:       "*",
				WildcardTier:  "full_admin",
				Actions:       []string{"*"},
				SourceFactIDs: []string{"fact-iam-1"},
			},
		},
		UnrestrictedEgress: []EgressRule{
			{
				SGUID:        "sg-1",
				RuleUID:      "rule-all",
				IPProtocol:   "-1",
				CIDR:         "0.0.0.0/0",
				SourceFactID: "fact-egress-1",
			},
		},
		LateralReachCount: 2,
		RepoLinks:         []RepoLink{{RepoID: "repo-1", RepoName: "payments", LinkSource: "workload_uses"}},
		AdvisoryGroups: []AdvisoryGroup{
			{RepoID: "repo-1", AdvisoryGroupID: "ag-1", CVEIDs: []string{"CVE-2024-1234"}},
		},
		RuntimeDeclarations: []RuntimeDecl{
			{RepoID: "repo-1", Runtime: "nodejs", RawSpec: "14.x", VersionMajor: int64Ptr(14), VersionMinor: int64Ptr(0)},
		},
	}

	findings := EvaluateHostSignals(in, now)
	if len(findings) == 0 {
		t.Fatal("EvaluateHostSignals() returned 0 findings, want critical toxic findings")
	}

	var top Finding
	for _, f := range findings {
		if f.RuleID == RuleInternetExposedIMDSv1BroadIAM {
			top = f
		}
	}
	if top.UID == "" {
		t.Fatalf("missing rule %s in %+v", RuleInternetExposedIMDSv1BroadIAM, findings)
	}
	if top.Severity != SeverityCritical {
		t.Fatalf("severity = %q, want %q (score=%d)", top.Severity, SeverityCritical, top.RiskScore)
	}
	if top.RiskScore != 100 {
		t.Fatalf("risk_score = %d, want capped 100", top.RiskScore)
	}
	if !slices.Contains(top.OmittedCollectors, "ssm") {
		t.Fatalf("expected omitted_collectors to include ssm when SSM inventory absent: %v", top.OmittedCollectors)
	}
	if slices.Contains(top.OmittedCollectors, "code_or_iac") {
		t.Fatalf("code_or_iac must not be omitted when RepoLinks present: %v", top.OmittedCollectors)
	}
	for _, role := range []string{"target_host", "entry_point", "iam_role"} {
		found := false
		for _, ir := range top.InvolvedResources {
			if ir.Role == role {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("InvolvedResources missing role %q: %+v", role, top.InvolvedResources)
		}
	}
}

func TestEvaluateHostSignals_ZeroFalsePositivesOnSafeHost(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)
	in := HostRiskInput{
		UID:                      "aws:111122223333:us-east-1:aws_ec2_instance:i-safe",
		ResourceID:               "i-safe",
		AccountID:                "111122223333",
		Region:                   "us-east-1",
		IMDSv2Required:           boolPtr(true),
		PublicIPAssociated:       boolPtr(true),
		IndirectlyExposed:        boolPtr(true),
		IndirectWAFPosture:       "protected_l7",
		IndirectOriginBypassRisk: boolPtr(false),
		ExposureEdges: []ExposureEdge{
			{
				EntryPointUID:    "alb-safe",
				ExposureMode:     "alb_target",
				WAFPosture:       "protected_l7",
				OriginBypassRisk: false,
			},
		},
		SSMApplications: []SSMPackage{{Name: "openssl", Version: "3.0.15"}},
		SSMPlatform:     &SSMPlatform{PlatformType: "Linux", PlatformName: "Amazon Linux", PlatformVersion: "2023"},
		RepoLinks:       []RepoLink{{RepoID: "repo-safe", LinkSource: "workload_uses"}},
		RuntimeDeclarations: []RuntimeDecl{
			{RepoID: "repo-safe", Runtime: "nodejs", RawSpec: "22", VersionMajor: int64Ptr(22)},
		},
	}

	if findings := EvaluateHostSignals(in, now); len(findings) != 0 {
		t.Fatalf("safe host emitted unexpected findings: %+v", findings)
	}
}

func TestEvaluateHostSignals_NilIMDSAndProtectedL7NeverHallucinate(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)
	in := HostRiskInput{
		UID:                "aws:111122223333:us-east-1:aws_ec2_instance:i-nil-imds",
		ResourceID:         "i-nil-imds",
		AccountID:          "111122223333",
		Region:             "us-east-1",
		IMDSv2Required:     nil, // unknown IMDSv2 must NEVER fire imdsv1_enabled
		PublicIPAssociated: boolPtr(true),
		ExposureEdges: []ExposureEdge{
			{EntryPointUID: "alb-1", WAFPosture: "protected_l7", OriginBypassRisk: false},
		},
		BroadIAMGrants: []BroadIAMGrant{
			{RoleUID: "role-1", WildcardTier: "service_wildcard", Service: "s3"},
		},
	}

	if findings := EvaluateHostSignals(in, now); len(findings) != 0 {
		t.Fatalf("unknown IMDS + protected_l7 must emit 0 findings, got %+v", findings)
	}

	// Now prove positive case when IMDSv2Required becomes explicit false and protected_l7 suppresses waf_gap_or_bypass:
	in.IMDSv2Required = boolPtr(false)
	findings := EvaluateHostSignals(in, now)
	if len(findings) != 1 || findings[0].RuleID != RuleInternetExposedIMDSv1BroadIAM {
		t.Fatalf("explicit IMDSv1 + broad IAM + public exposure = %+v, want single finding %s", findings, RuleInternetExposedIMDSv1BroadIAM)
	}
	for _, fac := range findings[0].Factors {
		if fac.ID == FactorWAFGapOrBypass {
			t.Fatalf("protected_l7 with !origin_bypass_risk must NOT emit %s", FactorWAFGapOrBypass)
		}
	}
	if findings[0].RiskScore != 70 || findings[0].Severity != SeverityHigh {
		t.Fatalf("score=%d severity=%q, want 70/high (25+20+25)", findings[0].RiskScore, findings[0].Severity)
	}
}

func TestEvaluateHostSignals_PrivateHostDoesNotFirePublicRules(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)
	in := HostRiskInput{
		UID:                "aws:111122223333:us-east-1:aws_ec2_instance:i-priv",
		ResourceID:         "i-priv",
		AccountID:          "111122223333",
		Region:             "us-east-1",
		IMDSv2Required:     boolPtr(false),
		PublicIPAssociated: boolPtr(false),
		IndirectlyExposed:  boolPtr(false),
		BroadIAMGrants:     []BroadIAMGrant{{RoleUID: "role-1", WildcardTier: "full_admin"}},
		UnrestrictedEgress: []EgressRule{{RuleUID: "rule-1", CIDR: "0.0.0.0/0"}},
		AdvisoryGroups:     []AdvisoryGroup{{AdvisoryGroupID: "ag-1", CVEIDs: []string{"CVE-2024-0001"}}},
	}

	if findings := EvaluateHostSignals(in, now); len(findings) != 0 {
		t.Fatalf("unexposed private host emitted public toxic findings: %+v", findings)
	}
}

func TestEvaluateHostSignals_JavaAndFrameworkEOLWAFGapAndEgressRules(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)

	t.Run("waf_no_l7_rules + egress + broad_iam fires Rule 3 without imdsv1", func(t *testing.T) {
		t.Parallel()
		in := HostRiskInput{
			UID:                "aws:111122223333:us-east-1:aws_ec2_instance:i-wafgap",
			ResourceID:         "i-wafgap",
			AccountID:          "111122223333",
			Region:             "us-east-1",
			IMDSv2Required:     boolPtr(true),
			PublicIPAssociated: boolPtr(false),
			IndirectlyExposed:  boolPtr(true),
			IndirectWAFPosture: "waf_no_l7_rules",
			BroadIAMGrants:     []BroadIAMGrant{{RoleUID: "role-1", WildcardTier: "service_wildcard"}},
			UnrestrictedEgress: []EgressRule{{RuleUID: "eg-1", CIDR: "::/0"}},
		}
		findings := EvaluateHostSignals(in, now)
		if len(findings) != 1 || findings[0].RuleID != RuleInternetExposedWAFGapEgressIAM {
			t.Fatalf("findings = %+v, want [%s]", findings, RuleInternetExposedWAFGapEgressIAM)
		}
		if findings[0].RiskScore != 75 || findings[0].Severity != SeverityHigh {
			t.Fatalf("score=%d severity=%q, want 75/high", findings[0].RiskScore, findings[0].Severity)
		}
	})

	t.Run("imdsv1 + egress + lateral pivot fires Rule 4", func(t *testing.T) {
		t.Parallel()
		in := HostRiskInput{
			UID:                "aws:111122223333:us-east-1:aws_ec2_instance:i-pivot",
			ResourceID:         "i-pivot",
			AccountID:          "111122223333",
			Region:             "us-east-1",
			IMDSv2Required:     boolPtr(false),
			PublicIPAssociated: boolPtr(true),
			UnrestrictedEgress: []EgressRule{{RuleUID: "eg-1", CIDR: "0.0.0.0/0"}},
			LateralReachCount:  3,
		}
		findings := EvaluateHostSignals(in, now)
		if len(findings) != 1 || findings[0].RuleID != RuleInternetExposedIMDSv1EgressPivot {
			t.Fatalf("findings = %+v, want [%s]", findings, RuleInternetExposedIMDSv1EgressPivot)
		}
	})

	t.Run("Oracle Java 8 / Tomcat 8 EOL + no_waf + lateral fires Rule 5 and ToRow is snake_case", func(t *testing.T) {
		t.Parallel()
		in := HostRiskInput{
			UID:                "aws:111122223333:us-east-1:aws_ec2_instance:i-eol",
			ResourceID:         "i-eol",
			AccountID:          "111122223333",
			Region:             "us-east-1",
			Environment:        "prod",
			IMDSv2Required:     boolPtr(true),
			PublicIPAssociated: boolPtr(true),
			ExposureEdges:      []ExposureEdge{{EntryPointUID: "alb-1", WAFPosture: "no_waf"}},
			LateralReachCount:  1,
			SSMApplications:    []SSMPackage{{Name: "java-8-oracle"}},
			RepoLinks:          []RepoLink{{RepoID: "repo-legacy", LinkSource: "terraform_state"}},
			RuntimeDeclarations: []RuntimeDecl{
				{RepoID: "repo-legacy", Runtime: "java", Distribution: "oracle", RawSpec: "1.8"},
				{RepoID: "repo-legacy", Runtime: "tomcat", RawSpec: "8.0"},
			},
		}
		findings := EvaluateHostSignals(in, now)
		if len(findings) != 1 || findings[0].RuleID != RuleInternetExposedCVEOrEOLNoWAF {
			t.Fatalf("findings = %+v, want [%s]", findings, RuleInternetExposedCVEOrEOLNoWAF)
		}
		if slices.Contains(findings[0].OmittedCollectors, "ssm") || slices.Contains(findings[0].OmittedCollectors, "code_or_iac") {
			t.Fatalf("expected empty omitted_collectors when SSM and RepoLinks present, got %v", findings[0].OmittedCollectors)
		}
		row, err := findings[0].ToRow()
		if err != nil {
			t.Fatalf("ToRow() error = %v", err)
		}
		for _, key := range []string{"uid", "rule_id", "finding_title", "finding_severity", "risk_score", "factor_count", "factors_json", "factor_ids", "evidence_ids", "omitted_collectors", "host_uid", "account_id", "region", "environment", "involved_resources"} {
			if _, ok := row[key]; !ok {
				t.Fatalf("ToRow() missing key %q", key)
			}
		}
	})
}

func TestEvaluateHostSignals_SSMEOLInventoryTriggersFinding(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)

	t.Run("public host with EOL SSM nodejs 20.11.0 triggers finding without RuntimeDeclarations", func(t *testing.T) {
		t.Parallel()
		in := HostRiskInput{
			ScopeID:            "scope-1",
			UID:                "aws:111122223333:us-east-1:aws_ec2_instance:i-ssm-node",
			ResourceID:         "i-ssm-node",
			AccountID:          "111122223333",
			Region:             "us-east-1",
			IMDSv2Required:     boolPtr(true),
			PublicIPAssociated: boolPtr(true),
			ExposureEdges:      []ExposureEdge{{EntryPointUID: "alb-1", WAFPosture: "no_waf"}},
			LateralReachCount:  1,
			SSMApplications:    []SSMPackage{{Name: "nodejs", Version: "20.11.0", SourceFactID: "f-ssm-node20"}},
		}
		findings := EvaluateHostSignals(in, now)
		if len(findings) != 1 || findings[0].RuleID != RuleInternetExposedCVEOrEOLNoWAF {
			t.Fatalf("findings = %+v, want [%s]", findings, RuleInternetExposedCVEOrEOLNoWAF)
		}
		if !slices.Contains(findings[0].EvidenceIDs, "f-ssm-node20") {
			t.Fatalf("expected SSM evidence ID in finding, got %v", findings[0].EvidenceIDs)
		}
	})

	t.Run("public host with EOL SSM python3 3.7.17 triggers finding", func(t *testing.T) {
		t.Parallel()
		in := HostRiskInput{
			ScopeID:            "scope-1",
			UID:                "aws:111122223333:us-east-1:aws_ec2_instance:i-ssm-py3",
			ResourceID:         "i-ssm-py3",
			AccountID:          "111122223333",
			Region:             "us-east-1",
			IMDSv2Required:     boolPtr(true),
			PublicIPAssociated: boolPtr(true),
			BroadIAMGrants:     []BroadIAMGrant{{RoleUID: "role-1", WildcardTier: "full_admin"}},
			SSMApplications:    []SSMPackage{{Name: "python3", Version: "3.7.17", SourceFactID: "f-ssm-py37"}},
		}
		findings := EvaluateHostSignals(in, now)
		if len(findings) != 1 || findings[0].RuleID != RuleInternetExposedCVEOrEOLBroadIAM {
			t.Fatalf("findings = %+v, want [%s]", findings, RuleInternetExposedCVEOrEOLBroadIAM)
		}
	})

	t.Run("supported SSM python3 3.13.0 does not trigger false positive EOL", func(t *testing.T) {
		t.Parallel()
		in := HostRiskInput{
			ScopeID:            "scope-1",
			UID:                "aws:111122223333:us-east-1:aws_ec2_instance:i-ssm-safe",
			ResourceID:         "i-ssm-safe",
			AccountID:          "111122223333",
			Region:             "us-east-1",
			IMDSv2Required:     boolPtr(true),
			PublicIPAssociated: boolPtr(true),
			BroadIAMGrants:     []BroadIAMGrant{{RoleUID: "role-1", WildcardTier: "full_admin"}},
			SSMApplications:    []SSMPackage{{Name: "python3", Version: "3.13.0", SourceFactID: "f-ssm-py313"}},
		}
		findings := EvaluateHostSignals(in, now)
		if len(findings) != 0 {
			t.Fatalf("supported python3 3.13.0 should emit 0 findings, got %+v", findings)
		}
	})
}
