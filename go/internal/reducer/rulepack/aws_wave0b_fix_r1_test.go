// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rulepack_test

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/aws/security/group"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/rulepack"
)

func TestWave0BR1S3OverlappingAdmitRulesDoNotCollide(t *testing.T) {
	t.Parallel()
	envs := []facts.Envelope{
		envFact("b-1", "aws_resource", map[string]any{"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_s3_bucket", "resource_id": "arn:aws:s3:::orders", "arn": "arn:aws:s3:::orders", "name": "orders"}),
		envFact("p-1", "s3_bucket_posture", map[string]any{
			"bucket_name": "orders", "policy_grants_public": false, "policy_present": false, "block_public_access_all": true,
		}),
	}
	rows := packPropRows(t, reducercontract.DomainS3InternetExposureMaterialization, envs, "aws_resource_materialization:scope-aws-1")
	if len(rows) != 1 {
		t.Fatalf("rows=%d want 1: %v", len(rows), rows)
	}
	if rows[0]["s3_internet_exposure_state"] != "not_exposed" || rows[0]["s3_internet_exposure_reason"] != "no_policy_acl_public_access_blocked" {
		t.Fatalf("row=%v want not_exposed/no_policy_acl_public_access_blocked", rows[0])
	}
}

func TestWave0BR1S3DuplicateBucketNameAndARNKeepsFirst(t *testing.T) {
	t.Parallel()
	envs := []facts.Envelope{
		envFact("b-1", "aws_resource", map[string]any{"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_s3_bucket", "resource_id": "arn:aws:s3:::orders", "arn": "arn:aws:s3:::orders", "name": "orders"}),
		envFact("p-1", "s3_bucket_posture", map[string]any{"bucket_name": "orders", "policy_grants_public": true, "restrict_public_buckets": false, "block_public_access_all": false}),
		envFact("p-2", "s3_bucket_posture", map[string]any{"bucket_arn": "arn:aws:s3:::orders", "policy_grants_public": false, "policy_present": false, "block_public_access_all": true}),
	}
	rows := packPropRows(t, reducercontract.DomainS3InternetExposureMaterialization, envs, "aws_resource_materialization:scope-aws-1")
	if len(rows) != 1 {
		t.Fatalf("rows=%d want 1: %v", len(rows), rows)
	}
	if rows[0]["s3_internet_exposure_reason"] != "public_policy_allows_public" {
		t.Fatalf("first posture should win, got %v", rows[0])
	}
}

func TestWave0BR1EC2DuplicateUIDKeepsMaxSourceOrderKey(t *testing.T) {
	t.Parallel()
	older := envFact("i-old", "aws_resource", map[string]any{
		"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_ec2_instance",
		"resource_id": "i-1", "attributes": map[string]any{"ami_id": "ami-old", "display_name": "old"},
	})
	older.ObservedAt = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	newer := envFact("i-new", "aws_resource", map[string]any{
		"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_ec2_instance",
		"resource_id": "i-1", "attributes": map[string]any{"ami_id": "ami-new", "display_name": "new"},
	})
	newer.ObservedAt = time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	rows := packPropRows(t, reducercontract.DomainEC2InstanceIdentityMaterialization, []facts.Envelope{older, newer}, "ec2_instance_node_materialization:scope-aws-1")
	if len(rows) != 1 {
		t.Fatalf("rows=%d want 1: %v", len(rows), rows)
	}
	if rows[0]["ami_id"] != "ami-new" || rows[0]["display_name"] != "new" {
		t.Fatalf("max source_order_key should win, got %v", rows[0])
	}
}

func TestWave0BR1RDSDuplicatePostureKeepsLast(t *testing.T) {
	t.Parallel()
	arn := "arn:aws:rds:us-east-1:123456789012:db:orders"
	envs := []facts.Envelope{
		envFact("r-1", "aws_resource", map[string]any{"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_rds_db_instance", "resource_id": arn, "arn": arn}),
		envFact("p-a", "rds_instance_posture", map[string]any{
			"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_rds_db_instance",
			"resource_id": arn, "arn": arn, "publicly_accessible": false, "storage_encrypted": false,
			"iam_database_authentication_enabled": false, "multi_az": false, "deletion_protection": false,
			"backup_retention_period": 1, "performance_insights_enabled": false, "performance_insights_retention_days": 0,
		}),
		envFact("p-z", "rds_instance_posture", map[string]any{
			"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_rds_db_instance",
			"resource_id": arn, "arn": arn, "publicly_accessible": true, "storage_encrypted": true,
			"iam_database_authentication_enabled": true, "multi_az": true, "deletion_protection": true,
			"backup_retention_period": 7, "performance_insights_enabled": true, "performance_insights_retention_days": 7,
		}),
	}
	rows := packPropRows(t, reducercontract.DomainRDSPostureMaterialization, envs, "aws_resource_materialization:scope-aws-1")
	if len(rows) != 1 {
		t.Fatalf("rows=%d want 1: %v", len(rows), rows)
	}
	if rows[0]["rds_publicly_accessible"] != true || rows[0]["rds_backup_retention_period"] != int64(7) {
		t.Fatalf("last posture should win, got %v", rows[0])
	}
}

func TestWave0BR1DuplicateAWSResourceFactsDoNotDropJoins(t *testing.T) {
	t.Parallel()
	roleARN := "arn:aws:iam::123456789012:role/target"
	assuming := "arn:aws:iam::123456789012:role/ci"
	iam := []facts.Envelope{
		envFact("r-target-a", "aws_resource", map[string]any{"account_id": "123456789012", "region": "aws-global", "resource_type": "aws_iam_role", "resource_id": roleARN, "arn": roleARN}),
		envFact("r-target-b", "aws_resource", map[string]any{"account_id": "123456789012", "region": "aws-global", "resource_type": "aws_iam_role", "resource_id": roleARN, "arn": roleARN}),
		envFact("r-ci", "aws_resource", map[string]any{"account_id": "123456789012", "region": "aws-global", "resource_type": "aws_iam_role", "resource_id": assuming, "arn": assuming}),
		envFact("p-1", "aws_iam_permission", map[string]any{
			"principal_arn": roleARN, "policy_source": "trust", "effect": "Allow", "assume_principals": []any{assuming},
		}),
	}
	edges := packEdgeRows(t, reducercontract.DomainIAMCanAssumeMaterialization, iam)
	if len(edges) != 1 {
		t.Fatalf("IAM duplicate aws_resource dropped the join: %v", edges)
	}

	arn := "arn:aws:rds:us-east-1:123456789012:db:orders"
	rds := []facts.Envelope{
		envFact("r-a", "aws_resource", map[string]any{"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_rds_db_instance", "resource_id": arn, "arn": arn}),
		envFact("r-b", "aws_resource", map[string]any{"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_rds_db_instance", "resource_id": arn, "arn": arn}),
		envFact("p-1", "rds_instance_posture", map[string]any{
			"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_rds_db_instance",
			"resource_id": arn, "arn": arn, "publicly_accessible": true, "storage_encrypted": true,
			"iam_database_authentication_enabled": true, "multi_az": true, "deletion_protection": true,
			"backup_retention_period": 7, "performance_insights_enabled": true, "performance_insights_retention_days": 7,
		}),
	}
	rows := packPropRows(t, reducercontract.DomainRDSPostureMaterialization, rds, "aws_resource_materialization:scope-aws-1")
	if len(rows) != 1 {
		t.Fatalf("RDS duplicate aws_resource dropped the join: %v", rows)
	}
}

func TestWave0BR1S3NilPolicyFlags(t *testing.T) {
	t.Parallel()
	bucket := envFact("b-1", "aws_resource", map[string]any{"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_s3_bucket", "resource_id": "arn:aws:s3:::orders", "arn": "arn:aws:s3:::orders", "name": "orders"})
	cases := []struct {
		name    string
		posture map[string]any
		state   string
		reason  string
	}{
		{"nil flags bpa all", map[string]any{"bucket_name": "orders", "block_public_access_all": true}, "not_exposed", "no_public_policy_grant"},
		{"nil flags ignore public acls", map[string]any{"bucket_name": "orders", "ignore_public_acls": true}, "not_exposed", "no_public_policy_grant"},
		{"nil flags nothing else", map[string]any{"bucket_name": "orders"}, "unknown", "partial_public_access_block"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rows := packPropRows(t, reducercontract.DomainS3InternetExposureMaterialization, []facts.Envelope{
				bucket, envFact("p-1", "s3_bucket_posture", tc.posture),
			}, "aws_resource_materialization:scope-aws-1")
			if len(rows) != 1 {
				t.Fatalf("rows=%d want 1: %v", len(rows), rows)
			}
			if rows[0]["s3_internet_exposure_state"] != tc.state || rows[0]["s3_internet_exposure_reason"] != tc.reason {
				t.Fatalf("row=%v want %s/%s", rows[0], tc.state, tc.reason)
			}
		})
	}
}

func TestWave0BR1RDSSecurityParametersKeepCommaValues(t *testing.T) {
	t.Parallel()
	arn := "arn:aws:rds:us-east-1:123456789012:db:orders"
	envs := []facts.Envelope{
		envFact("r-1", "aws_resource", map[string]any{"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_rds_db_instance", "resource_id": arn, "arn": arn}),
		envFact("p-1", "rds_instance_posture", map[string]any{
			"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_rds_db_instance",
			"resource_id": arn, "arn": arn, "publicly_accessible": false, "storage_encrypted": true,
			"iam_database_authentication_enabled": false, "multi_az": false, "deletion_protection": false,
			"backup_retention_period": 1, "performance_insights_enabled": false, "performance_insights_retention_days": 0,
			"security_parameters": map[string]any{"tls_version": "TLSv1.2,TLSv1.3"},
		}),
	}
	rows := packPropRows(t, reducercontract.DomainRDSPostureMaterialization, envs, "aws_resource_materialization:scope-aws-1")
	if len(rows) != 1 {
		t.Fatalf("rows=%d want 1: %v", len(rows), rows)
	}
	got, ok := rows[0]["rds_security_parameters"].([]string)
	if !ok {
		t.Fatalf("rds_security_parameters type %T value %#v", rows[0]["rds_security_parameters"], rows[0]["rds_security_parameters"])
	}
	if len(got) != 1 || got[0] != "tls_version=TLSv1.2,TLSv1.3" {
		t.Fatalf("rds_security_parameters=%#v want [tls_version=TLSv1.2,TLSv1.3]", got)
	}
}

func TestWave0BR1SharedCIDRNodesAreNotRetracted(t *testing.T) {
	t.Parallel()
	cp := loadBundledPack(t, reducercontract.DomainSecurityGroupCidrMaterialization)
	w := &recordingGraphWriters{}
	published := 0
	h := rulepack.Handler{Pack: cp, Reader: &recordingReader{envs: []facts.Envelope{
		envFact("sg-1", "aws_security_group_rule", map[string]any{"account_id": "123456789012", "region": "us-east-1", "source_kind": "cidr_ipv4", "source_value": "10.0.0.0/8"}),
		envFact("sg-pl", "aws_security_group_rule", map[string]any{"account_id": "123456789012", "region": "us-east-1", "source_kind": "prefix_list", "source_value": "pl-1234"}),
	}}, Nodes: w, AdmissionWriter: w, PhasePublisher: wave0bPhasePublisher{n: &published}}
	if _, err := h.Handle(context.Background(), packIntent(cp.Domain, "security_group_cidr_materialization:scope-aws-1")); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if len(w.nodeRetracts) != 0 {
		t.Fatalf("shared CidrBlock/PrefixList retracts = %v, want none", w.nodeRetracts)
	}
	scopeBCidr := envFact("sg-b", "aws_security_group_rule", map[string]any{"account_id": "123456789012", "region": "us-east-1", "source_kind": "cidr_ipv4", "source_value": "10.0.0.0/8"})
	scopeBCidr.ScopeID = "scope-aws-2"
	scopeBPrefix := envFact("sg-b-pl", "aws_security_group_rule", map[string]any{"account_id": "123456789012", "region": "us-east-1", "source_kind": "prefix_list", "source_value": "pl-1234"})
	scopeBPrefix.ScopeID = "scope-aws-2"
	hB := rulepack.Handler{Pack: cp, Reader: &recordingReader{envs: []facts.Envelope{scopeBCidr, scopeBPrefix}}, Nodes: w, AdmissionWriter: w, PhasePublisher: wave0bPhasePublisher{n: &published}}
	if _, err := hB.Handle(context.Background(), reducercontract.Intent{
		IntentID: "i-cidr-b", ScopeID: "scope-aws-2", GenerationID: "gen-2", Domain: cp.Domain,
		EntityKeys: []string{"security_group_cidr_materialization:scope-aws-2"}, AttemptCount: 1,
	}); err != nil {
		t.Fatalf("scope B Handle: %v", err)
	}
	if len(w.nodeRetracts) != 0 {
		t.Fatalf("scope B retracted shared nodes: %v", w.nodeRetracts)
	}

	rulePack := loadBundledPack(t, reducercontract.DomainSecurityGroupRuleMaterialization)
	ruleWriter := &recordingGraphWriters{}
	rulePublished := 0
	ruleA := []facts.Envelope{
		envFact("sg-res", "aws_resource", map[string]any{"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_ec2_security_group", "resource_id": "sg-1"}),
		envFact("rule-a", "aws_security_group_rule", map[string]any{
			"account_id": "123456789012", "region": "us-east-1", "group_id": "sg-1",
			"direction": "ingress", "ip_protocol": "tcp", "from_port": 443, "to_port": 443,
			"source_kind": "cidr_ipv4", "source_value": "10.0.0.0/8",
		}),
	}
	hRuleA := rulepack.Handler{Pack: rulePack, Reader: &recordingReader{envs: ruleA}, Nodes: ruleWriter, AdmissionWriter: ruleWriter, PhasePublisher: wave0bPhasePublisher{n: &rulePublished}}
	if _, err := hRuleA.Handle(context.Background(), packIntent(rulePack.Domain, "security_group_rule_materialization:scope-aws-1")); err != nil {
		t.Fatalf("rule scope A Handle: %v", err)
	}
	ruleBRes := envFact("sg-res-b", "aws_resource", map[string]any{"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_ec2_security_group", "resource_id": "sg-1"})
	ruleBRes.ScopeID = "scope-aws-2"
	ruleB := envFact("rule-b", "aws_security_group_rule", map[string]any{
		"account_id": "123456789012", "region": "us-east-1", "group_id": "sg-1",
		"direction": "ingress", "ip_protocol": "tcp", "from_port": 443, "to_port": 443,
		"source_kind": "cidr_ipv4", "source_value": "10.0.0.0/8",
	})
	ruleB.ScopeID = "scope-aws-2"
	hRuleB := rulepack.Handler{Pack: rulePack, Reader: &recordingReader{envs: []facts.Envelope{ruleBRes, ruleB}}, Nodes: ruleWriter, AdmissionWriter: ruleWriter, PhasePublisher: wave0bPhasePublisher{n: &rulePublished}}
	if _, err := hRuleB.Handle(context.Background(), reducercontract.Intent{
		IntentID: "i-rule-b", ScopeID: "scope-aws-2", GenerationID: "gen-2", Domain: rulePack.Domain,
		EntityKeys: []string{"security_group_rule_materialization:scope-aws-2"}, AttemptCount: 1,
	}); err != nil {
		t.Fatalf("rule scope B Handle: %v", err)
	}
	if len(ruleWriter.nodeRetracts) != 0 {
		t.Fatalf("scope B retracted shared SecurityGroupRule nodes: %v", ruleWriter.nodeRetracts)
	}
}

func TestWave0BR1CIDRIPv4MappedIPv6InternetIsInternet(t *testing.T) {
	t.Parallel()
	rows := packNodeRows(t, reducercontract.DomainSecurityGroupCidrMaterialization, []facts.Envelope{
		envFact("sg-1", "aws_security_group_rule", map[string]any{"account_id": "123456789012", "region": "us-east-1", "source_kind": "cidr_ipv4", "source_value": "::/0"}),
	})
	if len(rows) != 1 {
		t.Fatalf("rows=%d want 1: %v", len(rows), rows)
	}
	if rows[0]["is_internet"] != true {
		t.Fatalf("cidr_ipv4 ::/0 is_internet=%#v want true", rows[0]["is_internet"])
	}
}

func TestWave0BR1SecurityGroupRuleUIDByteParity(t *testing.T) {
	t.Parallel()
	sg := envFact("sg-res", "aws_resource", map[string]any{
		"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_ec2_security_group", "resource_id": "sg-1",
	})
	ref := envFact("sg-ref", "aws_resource", map[string]any{
		"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_ec2_security_group", "resource_id": "sg-2",
	})
	from, to := int32(443), int32(443)
	jsonPorts := jsonRoundTripMap(t, map[string]any{
		"account_id": "123456789012", "region": "us-east-1", "group_id": "sg-1", "direction": "ingress", "ip_protocol": "tcp",
		"from_port": 443, "to_port": 443, "source_kind": "cidr_ipv4", "source_value": "10.1.0.0/16",
	})
	if _, ok := jsonPorts["from_port"].(float64); !ok {
		t.Fatalf("JSON round-trip from_port type %T, want float64", jsonPorts["from_port"])
	}
	cases := []map[string]any{
		{"account_id": "123456789012", "region": "us-east-1", "group_id": "sg-1", "direction": "ingress", "ip_protocol": "tcp", "from_port": from, "to_port": to, "source_kind": "cidr_ipv4", "source_value": "10.0.0.0/8"},
		{"account_id": "123456789012", "region": "us-east-1", "group_id": "sg-1", "direction": "egress", "ip_protocol": "tcp", "from_port": from, "to_port": to, "source_kind": "cidr_ipv6", "source_value": "::/0", "is_internet": true},
		{"account_id": "123456789012", "region": "us-east-1", "group_id": "sg-1", "direction": "ingress", "ip_protocol": "-1", "source_kind": "prefix_list", "source_value": "pl-1234"},
		{"account_id": "123456789012", "region": "us-east-1", "group_id": "sg-1", "direction": "ingress", "ip_protocol": "tcp", "from_port": from, "to_port": to, "source_kind": "referenced_security_group", "source_value": "sg-2"},
		{"account_id": "123456789012", "region": "us-east-1", "group_id": "sg-1", "direction": "ingress", "ip_protocol": "udp", "from_port": int32(53), "to_port": int32(53), "source_kind": "cidr_ipv4", "source_value": "0.0.0.0/0", "is_internet": true},
		{"account_id": "123456789012", "region": "us-east-1", "group_id": "sg-1", "direction": "egress", "ip_protocol": "-1", "source_kind": "cidr_ipv4", "source_value": "10.0.0.0/8"},
		jsonPorts,
		{"account_id": "123456789012", "region": "us-east-1", "group_id": "sg-1", "direction": "ingress", "ip_protocol": "tcp", "from_port": int32(1024), "to_port": int32(65535), "source_kind": "cidr_ipv4", "source_value": "10.2.0.0/16"},
		{"account_id": "123456789012", "region": "us-east-1", "group_id": "sg-1", "direction": "ingress", "ip_protocol": "tcp", "from_port": int32(0), "to_port": int32(0), "source_kind": "cidr_ipv4", "source_value": "10.3.0.0/16"},
		{"account_id": "123456789012", "region": "us-east-1", "group_id": "sg-1", "direction": "ingress", "ip_protocol": "tcp", "from_port": int32(-1), "to_port": int32(-1), "source_kind": "cidr_ipv4", "source_value": "10.4.0.0/16"},
		{"account_id": "123456789012", "region": "us-east-1", "group_id": "sg-1", "direction": "ingress", "ip_protocol": "tcp", "from_port": int32(443), "source_kind": "cidr_ipv4", "source_value": "10.5.0.0/16"},
		{"account_id": "123456789012", "region": "us-east-1", "group_id": "sg-1", "direction": "egress", "ip_protocol": "udp", "source_kind": "cidr_ipv4", "source_value": "10.6.0.0/16"},
	}
	envs := []facts.Envelope{sg, ref}
	ruleEnvs := make([]facts.Envelope, 0, len(cases))
	for i, payload := range cases {
		env := envFact(fmt.Sprintf("rule-%d", i), "aws_security_group_rule", payload)
		envs = append(envs, env)
		ruleEnvs = append(ruleEnvs, env)
	}
	reach, err := group.ExtractSecurityGroupReachability([]facts.Envelope{sg, ref}, ruleEnvs)
	if err != nil {
		t.Fatalf("ExtractSecurityGroupReachability: %v", err)
	}
	if len(reach.RuleNodes) != len(cases) {
		t.Fatalf("extractor rule nodes=%d want %d", len(reach.RuleNodes), len(cases))
	}
	want := map[string]map[string]any{}
	for _, row := range reach.RuleNodes {
		want[fmt.Sprint(row["uid"])] = row
	}
	gotRows := packNodeRows(t, reducercontract.DomainSecurityGroupRuleMaterialization, envs)
	if len(gotRows) != len(want) {
		t.Fatalf("pack rule nodes=%d want %d: %v", len(gotRows), len(want), gotRows)
	}
	props := []string{"uid", "sg_uid", "name", "direction", "ip_protocol", "from_port", "to_port", "source_kind", "is_internet"}
	for _, row := range gotRows {
		uid := fmt.Sprint(row["uid"])
		extractor, ok := want[uid]
		if !ok {
			t.Fatalf("pack uid %s missing from extractor UIDs %v", uid, want)
		}
		for _, prop := range props {
			if fmt.Sprint(row[prop]) != fmt.Sprint(extractor[prop]) {
				t.Fatalf("pack %s=%#v extractor %s=%#v uid=%s", prop, row[prop], prop, extractor[prop], uid)
			}
		}
	}
}

func jsonRoundTripMap(t *testing.T, payload map[string]any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	return out
}

func TestWave0BR2RDSDuplicatePostureKeepsNewestObservation(t *testing.T) {
	t.Parallel()
	arn := "arn:aws:rds:us-east-1:123456789012:db:orders"
	newer := envFact("p-a", "rds_instance_posture", map[string]any{
		"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_rds_db_instance",
		"resource_id": arn, "arn": arn, "publicly_accessible": false, "storage_encrypted": false,
		"iam_database_authentication_enabled": false, "multi_az": false, "deletion_protection": false,
		"backup_retention_period": 1, "performance_insights_enabled": false, "performance_insights_retention_days": 0,
	})
	newer.ObservedAt = time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	older := envFact("p-z", "rds_instance_posture", map[string]any{
		"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_rds_db_instance",
		"resource_id": arn, "arn": arn, "publicly_accessible": true, "storage_encrypted": true,
		"iam_database_authentication_enabled": true, "multi_az": true, "deletion_protection": true,
		"backup_retention_period": 7, "performance_insights_enabled": true, "performance_insights_retention_days": 7,
	})
	older.ObservedAt = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	envs := []facts.Envelope{
		envFact("r-1", "aws_resource", map[string]any{"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_rds_db_instance", "resource_id": arn, "arn": arn}),
		newer, older,
	}
	rows := packPropRows(t, reducercontract.DomainRDSPostureMaterialization, envs, "aws_resource_materialization:scope-aws-1")
	if len(rows) != 1 {
		t.Fatalf("rows=%d want 1: %v", len(rows), rows)
	}
	if rows[0]["rds_publicly_accessible"] != false || rows[0]["rds_backup_retention_period"] != int64(1) {
		t.Fatalf("newer observation p-a should win, got %v", rows[0])
	}
}

func TestWave0BR2S3ExternalPrincipalGrantEmptyIsPublicKeepsSibling(t *testing.T) {
	t.Parallel()
	cp := loadBundledPack(t, reducercontract.DomainS3ExternalPrincipalGrantMaterialization)
	envs := []facts.Envelope{
		envFact("r-b1", "aws_resource", map[string]any{
			"account_id": "123456789012", "region": "us-east-1",
			"resource_type": "aws_s3_bucket", "resource_id": "arn:aws:s3:::orders-artifacts",
			"arn": "arn:aws:s3:::orders-artifacts", "name": "orders-artifacts",
		}),
		envFact("g-bad", "s3_external_principal_grant", map[string]any{
			"bucket_name": "orders-artifacts", "principal_kind": "public", "principal_value": "*",
			"grant_outcome": "public", "is_public": "", "is_cross_account": false, "is_service_principal": false,
		}),
		envFact("g-ok", "s3_external_principal_grant", map[string]any{
			"bucket_name": "orders-artifacts", "principal_kind": "aws_account", "principal_value": "222222222222",
			"principal_account_id": "222222222222", "principal_partition": "aws",
			"grant_outcome": "cross_account", "is_public": false, "is_cross_account": true, "is_service_principal": false,
		}),
	}
	w := &recordingGraphWriters{}
	h := rulepack.Handler{
		Pack: cp, Reader: &recordingReader{envs: envs}, Nodes: w, Edges: w, AdmissionWriter: w,
		ReadinessLookup: allReadyLookup,
	}
	res, err := h.Handle(context.Background(), reducercontract.Intent{
		IntentID: "i-s3-grant-empty", ScopeID: "scope-aws-1", GenerationID: "gen-2",
		Domain: cp.Domain, EntityKeys: []string{"aws_resource_materialization:scope-aws-1"}, AttemptCount: 1,
	})
	if err != nil {
		t.Fatalf("Handle aborted the domain: %v", err)
	}
	if len(w.edgeRows) != 1 || len(w.edgeRows[0]) != 1 {
		t.Fatalf("edgeRows = %v, want 1 valid sibling GRANTS_ACCESS_TO edge", w.edgeRows)
	}
	row := w.edgeRows[0][0]
	if row["grant_outcome"] != "cross_account" || row["is_public"] != false || row["is_cross_account"] != true {
		t.Fatalf("sibling grant row = %v, want cross_account is_public=false", row)
	}
	if res.CanonicalWrites < 1 {
		t.Fatalf("CanonicalWrites = %d, want the valid sibling grant written", res.CanonicalWrites)
	}
}
