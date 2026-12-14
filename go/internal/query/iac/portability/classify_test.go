// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package portability

import (
	"slices"
	"testing"
)

func TestParseTarget(t *testing.T) {
	t.Parallel()

	cases := []struct {
		raw     string
		want    Target
		wantErr bool
	}{
		{raw: "", want: TargetGCP},
		{raw: "gcp", want: TargetGCP},
		{raw: " Azure ", want: TargetAzure},
		{raw: "KUBERNETES", want: TargetKubernetes},
		{raw: "aws", wantErr: true},
		{raw: "k8s", wantErr: true},
	}
	for _, tc := range cases {
		got, err := ParseTarget(tc.raw)
		if tc.wantErr {
			if err == nil {
				t.Fatalf("ParseTarget(%q) error = nil, want error", tc.raw)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Fatalf("ParseTarget(%q) = %q, %v; want %q, nil", tc.raw, got, err, tc.want)
		}
	}
}

func TestIsEphemeral(t *testing.T) {
	t.Parallel()

	for _, rt := range []string{
		"aws_ec2_network_interface", "aws_ecs_task", "aws_ec2_security_group_rule",
		"aws_elbv2_rule", "aws_ecr_lifecycle_policy", "aws_cloudwatch_logs_log_group",
		"aws_ec2_volume", "AWS_ECS_TASK", " aws_ecr_image ",
	} {
		if !IsEphemeral(rt) {
			t.Fatalf("IsEphemeral(%q) = false, want true", rt)
		}
	}
	for _, rt := range []string{
		"aws_s3_bucket", "aws_ecs_task_definition", "aws_ecs_service", "aws_ec2_instance",
		"aws_ec2_security_group", "aws_elbv2_load_balancer", "aws_ecr_repository", "", "unknown",
	} {
		if IsEphemeral(rt) {
			t.Fatalf("IsEphemeral(%q) = true, want false", rt)
		}
	}
}

func TestEphemeralTypesSortedAndConsistent(t *testing.T) {
	t.Parallel()

	types := EphemeralTypes()
	if len(types) == 0 || !slices.IsSorted(types) {
		t.Fatalf("EphemeralTypes() = %v, want a non-empty sorted list", types)
	}
	for _, rt := range types {
		if !IsEphemeral(rt) {
			t.Fatalf("EphemeralTypes() lists %q but IsEphemeral is false", rt)
		}
	}
	types[0] = "mutated"
	if EphemeralTypes()[0] == "mutated" {
		t.Fatal("EphemeralTypes() must return a copy")
	}
}

func TestClassifyKnownTypes(t *testing.T) {
	t.Parallel()

	cases := []struct {
		rt     string
		target Target
		tier   Tier
		equiv  string
		effort Effort
	}{
		{"aws_s3_bucket", TargetGCP, TierManagedEquivalent, "Cloud Storage bucket", EffortLow},
		{"aws_s3_bucket", TargetAzure, TierManagedEquivalent, "Blob Storage container", EffortLow},
		{"aws_ec2_instance", TargetKubernetes, TierManagedEquivalent, "Deployment (containerize the workload)", EffortHigh},
		{"aws_dynamodb_table", TargetGCP, TierDeepCoupling, "Firestore or Bigtable", EffortHigh},
		{"aws_eks_cluster", TargetGCP, TierPortable, "GKE cluster", EffortMedium},
		{"aws_ecr_repository", TargetAzure, TierPortable, "Azure Container Registry", EffortLow},
		{"aws_iam_role", TargetKubernetes, TierDeepCoupling, "ServiceAccount + RBAC Role (plus workload identity)", EffortHigh},
		{"cloudflare_dns_record", TargetGCP, TierPortable, "Cloudflare DNS record (provider-neutral; keep as is)", EffortLow},
		{"aws_route53_hosted_zone", TargetGCP, TierPortable, "Cloud DNS managed zone", EffortLow},
		{"aws_vpc_nat_gateway", TargetGCP, TierManagedEquivalent, "VPC network / subnetwork / Cloud NAT", EffortMedium},
		{"google_compute_instance", TargetGCP, TierPortable, "already on GCP (google_compute_instance)", EffortLow},
	}
	for _, tc := range cases {
		got := Classify(tc.rt, tc.target)
		if got.PortabilityTier != tc.tier || got.TargetEquivalent != tc.equiv || got.MigrationEffort != tc.effort {
			t.Fatalf("Classify(%q, %q) = %+v, want tier=%q equiv=%q effort=%q", tc.rt, tc.target, got, tc.tier, tc.equiv, tc.effort)
		}
		if got.MigrationNotes == "" {
			t.Fatalf("Classify(%q, %q) has empty notes", tc.rt, tc.target)
		}
	}
}

func TestClassifyUnknownFallsBack(t *testing.T) {
	t.Parallel()

	for _, target := range []Target{TargetGCP, TargetAzure, TargetKubernetes, Target("bogus")} {
		got := Classify("acme_widget", target)
		if got.PortabilityTier != TierManagedEquivalent || got.MigrationEffort != EffortMedium {
			t.Fatalf("Classify(unknown, %q) = %+v, want managed_equivalent/medium", target, got)
		}
		if got.TargetEquivalent == "" || got.MigrationNotes == "" {
			t.Fatalf("Classify(unknown, %q) = %+v, want non-empty equivalent and notes", target, got)
		}
	}
	if got := Classify("", TargetGCP); got.PortabilityTier != TierManagedEquivalent {
		t.Fatalf("Classify(\"\") = %+v, want fallback", got)
	}
}

// TestClassifyEveryRuleIsComplete walks every exact and prefix rule and every
// target so a rule added without a target mapping fails here.
func TestClassifyEveryRuleIsComplete(t *testing.T) {
	t.Parallel()

	validTier := map[Tier]bool{TierPortable: true, TierManagedEquivalent: true, TierDeepCoupling: true}
	validEffort := map[Effort]bool{EffortLow: true, EffortMedium: true, EffortHigh: true}
	check := func(name string, r rule) {
		for _, target := range Targets() {
			m := r.forTarget(target)
			if !validTier[m.tier] || !validEffort[m.effort] || m.equivalent == "" {
				t.Fatalf("rule %q target %q incomplete: %+v", name, target, m)
			}
		}
		if r.notes == "" {
			t.Fatalf("rule %q has empty notes", name)
		}
	}
	for name, r := range exactRules {
		check(name, r)
	}
	for _, p := range prefixRules {
		check(p.prefix, p.rule)
	}
	for i := 1; i < len(prefixRules); i++ {
		if len(prefixRules[i-1].prefix) < len(prefixRules[i].prefix) {
			t.Fatalf("prefixRules not longest-first at %q", prefixRules[i].prefix)
		}
	}
}

func TestClassifyPrefixFamilies(t *testing.T) {
	t.Parallel()

	if got := Classify("aws_cloudwatch_composite_alarm", TargetGCP); got.TargetEquivalent != "Cloud Monitoring / Cloud Logging" {
		t.Fatalf("cloudwatch family = %+v", got)
	}
	if got := Classify("aws_rds_db_cluster", TargetAzure); got.TargetEquivalent != "Azure Database for PostgreSQL/MySQL" {
		t.Fatalf("rds family = %+v", got)
	}
	if got := Classify("aws_wafv2_web_acl", TargetKubernetes); got.PortabilityTier != TierDeepCoupling {
		t.Fatalf("waf family = %+v", got)
	}
}
