// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rulepack_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/rulepack"
)

func goldenFact(id, kind string, payload map[string]any) facts.Envelope {
	env := envFact(id, kind, payload)
	env.SchemaVersion = "1.0.0"
	return env
}

func TestWave0BGoldenParityFrozenExtractors(t *testing.T) {
	t.Parallel()

	t.Run("iam_can_assume", func(t *testing.T) {
		t.Parallel()
		roleARN := "arn:aws:iam::123456789012:role/target"
		assuming := "arn:aws:iam::123456789012:role/ci"
		user := "arn:aws:iam::123456789012:user/breakglass"
		envs := []facts.Envelope{
			goldenFact("r-target", "aws_resource", map[string]any{"account_id": "123456789012", "region": "aws-global", "resource_type": "aws_iam_role", "resource_id": roleARN, "arn": roleARN}),
			goldenFact("r-ci", "aws_resource", map[string]any{"account_id": "123456789012", "region": "aws-global", "resource_type": "aws_iam_role", "resource_id": assuming, "arn": assuming}),
			goldenFact("r-user", "aws_resource", map[string]any{"account_id": "123456789012", "region": "aws-global", "resource_type": "aws_iam_user", "resource_id": user, "arn": user}),
			goldenFact("p-1", "aws_iam_permission", map[string]any{
				"account_id": "123456789012", "region": "aws-global", "principal_arn": roleARN,
				"policy_source": "trust", "effect": "Allow",
				"assume_principals": []any{assuming, user, "*", "ec2.amazonaws.com"},
			}),
		}
		rows := packEdgeRows(t, reducercontract.DomainIAMCanAssumeMaterialization, envs)
		if len(rows) != 2 {
			t.Fatalf("pack edges=%d want 2: %v", len(rows), rows)
		}
		want := map[string]string{
			cloudUID("123456789012", "aws-global", "aws_iam_role", assuming) + "->" + cloudUID("123456789012", "aws-global", "aws_iam_role", roleARN): "role",
			cloudUID("123456789012", "aws-global", "aws_iam_user", user) + "->" + cloudUID("123456789012", "aws-global", "aws_iam_role", roleARN):     "user",
		}
		for _, row := range rows {
			key := fmt.Sprintf("%s->%s", row["source_uid"], row["target_uid"])
			kind, ok := want[key]
			if !ok {
				t.Fatalf("unexpected pack edge %s in %v", key, rows)
			}
			if row["principal_kind"] != kind || row["resolution_mode"] != "arn" {
				t.Fatalf("pack edge %s = %v, want principal_kind=%s resolution_mode=arn", key, row, kind)
			}
		}
	})

	t.Run("ec2_instance_identity", func(t *testing.T) {
		t.Parallel()
		envs := []facts.Envelope{
			goldenFact("i-1", "aws_resource", map[string]any{
				"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_ec2_instance",
				"resource_id": "i-1", "arn": "arn:aws:ec2:us-east-1:123456789012:instance/i-1",
				"attributes": map[string]any{"ami_id": "ami-1", "display_name": "web"},
			}),
			goldenFact("i-bare", "aws_resource", map[string]any{
				"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_ec2_instance", "resource_id": "i-bare",
			}),
		}
		rows := packPropRows(t, reducercontract.DomainEC2InstanceIdentityMaterialization, envs, "ec2_instance_node_materialization:scope-aws-1")
		if len(rows) != 1 {
			t.Fatalf("pack rows=%d want 1: %v", len(rows), rows)
		}
		wantUID := cloudUID("123456789012", "us-east-1", "aws_ec2_instance", "i-1")
		if rows[0]["uid"] != wantUID || rows[0]["ami_id"] != "ami-1" || rows[0]["display_name"] != "web" {
			t.Fatalf("pack row=%v want uid=%s ami_id=ami-1 display_name=web", rows[0], wantUID)
		}
	})

	t.Run("rds_posture", func(t *testing.T) {
		t.Parallel()
		arn := "arn:aws:rds:us-east-1:123456789012:db:orders"
		envs := []facts.Envelope{
			goldenFact("r-1", "aws_resource", map[string]any{"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_rds_db_instance", "resource_id": arn, "arn": arn}),
			goldenFact("p-1", "rds_instance_posture", map[string]any{
				"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_rds_db_instance",
				"resource_id": arn, "arn": arn, "identifier": "orders", "engine": "postgres",
				"publicly_accessible": true, "storage_encrypted": true, "iam_database_authentication_enabled": true,
				"multi_az": true, "deletion_protection": true, "backup_retention_period": 7,
				"performance_insights_enabled": true, "performance_insights_retention_days": 7,
				"parameter_groups": []any{"b", "a", "a"}, "option_groups": []any{"opt"},
				"security_parameters": map[string]any{"ssl": "1"},
			}),
		}
		rows := packPropRows(t, reducercontract.DomainRDSPostureMaterialization, envs, "aws_resource_materialization:scope-aws-1")
		if len(rows) != 1 {
			t.Fatalf("pack=%v", rows)
		}
		wantUID := cloudUID("123456789012", "us-east-1", "aws_rds_db_instance", arn)
		if rows[0]["uid"] != wantUID {
			t.Fatalf("uid pack=%v want %s", rows[0]["uid"], wantUID)
		}
		if rows[0]["rds_publicly_accessible"] != true || rows[0]["rds_public_exposure_state"] != "candidate_public_endpoint" {
			t.Fatalf("public posture = %v", rows[0])
		}
		if rows[0]["rds_storage_encrypted"] != true || rows[0]["rds_backup_retention_period"] != int64(7) {
			t.Fatalf("typed posture = %v", rows[0])
		}
		if fmt.Sprint(rows[0]["rds_parameter_groups"]) != "[a b]" {
			t.Fatalf("rds_parameter_groups=%#v", rows[0]["rds_parameter_groups"])
		}
		if fmt.Sprint(rows[0]["rds_security_parameters"]) != "[ssl=1]" {
			t.Fatalf("rds_security_parameters=%#v", rows[0]["rds_security_parameters"])
		}
	})

	t.Run("s3_internet_exposure", func(t *testing.T) {
		t.Parallel()
		envs := []facts.Envelope{
			goldenFact("b-1", "aws_resource", map[string]any{"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_s3_bucket", "resource_id": "arn:aws:s3:::orders", "arn": "arn:aws:s3:::orders", "name": "orders"}),
			goldenFact("p-1", "s3_bucket_posture", map[string]any{"account_id": "123456789012", "region": "us-east-1", "bucket_name": "orders", "policy_grants_public": true, "restrict_public_buckets": false, "block_public_access_all": false}),
		}
		rows := packPropRows(t, reducercontract.DomainS3InternetExposureMaterialization, envs, "aws_resource_materialization:scope-aws-1")
		if len(rows) != 1 {
			t.Fatalf("pack=%v", rows)
		}
		wantUID := cloudUID("123456789012", "us-east-1", "aws_s3_bucket", "arn:aws:s3:::orders")
		if rows[0]["uid"] != wantUID {
			t.Fatalf("uid pack=%v want %s", rows[0]["uid"], wantUID)
		}
		if rows[0]["s3_internet_exposure_state"] != "exposed" || rows[0]["s3_internet_exposed"] != true || rows[0]["s3_internet_exposure_reason"] != "public_policy_allows_public" {
			t.Fatalf("pack=%v", rows[0])
		}
	})

	t.Run("security_group_cidr", func(t *testing.T) {
		t.Parallel()
		envs := []facts.Envelope{
			goldenFact("sg-1", "aws_security_group_rule", map[string]any{"account_id": "123456789012", "region": "us-east-1", "group_id": "sg-1", "direction": "ingress", "ip_protocol": "tcp", "source_kind": "cidr_ipv4", "source_value": "10.1.2.3/8"}),
			goldenFact("sg-2", "aws_security_group_rule", map[string]any{"account_id": "123456789012", "region": "us-east-1", "group_id": "sg-1", "direction": "ingress", "ip_protocol": "tcp", "source_kind": "cidr_ipv4", "source_value": "0.0.0.0/0"}),
			goldenFact("sg-3", "aws_security_group_rule", map[string]any{"account_id": "123456789012", "region": "us-east-1", "group_id": "sg-1", "direction": "ingress", "ip_protocol": "tcp", "source_kind": "prefix_list", "source_value": "pl-1234"}),
		}
		rows := packNodeRows(t, reducercontract.DomainSecurityGroupCidrMaterialization, envs)
		if len(rows) != 3 {
			t.Fatalf("pack nodes=%d want 3: %v", len(rows), rows)
		}
		want := map[string]map[string]any{
			facts.StableID("CidrBlock", map[string]any{"address_family": "ipv4", "cidr": "10.0.0.0/8"}): {
				"cidr": "10.0.0.0/8", "address_family": "ipv4", "is_internet": false,
			},
			facts.StableID("CidrBlock", map[string]any{"address_family": "ipv4", "cidr": "0.0.0.0/0"}): {
				"cidr": "0.0.0.0/0", "address_family": "ipv4", "is_internet": true,
			},
			facts.StableID("PrefixList", map[string]any{"account_id": "123456789012", "prefix_list_id": "pl-1234", "region": "us-east-1"}): {
				"prefix_list_id": "pl-1234", "account_id": "123456789012", "region": "us-east-1",
			},
		}
		for _, row := range rows {
			legacyRow, ok := want[fmt.Sprint(row["uid"])]
			if !ok {
				t.Fatalf("pack uid %v missing from frozen goldens %v", row["uid"], want)
			}
			for key, wantVal := range legacyRow {
				if fmt.Sprint(row[key]) != fmt.Sprint(wantVal) {
					t.Fatalf("%s pack=%#v want=%#v row=%v", key, row[key], wantVal, row)
				}
			}
		}
	})

	t.Run("security_group_rule", func(t *testing.T) {
		t.Parallel()
		sgUID := cloudUID("123456789012", "us-east-1", "aws_ec2_security_group", "sg-1")
		envs := []facts.Envelope{
			goldenFact("sg-res", "aws_resource", map[string]any{"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_ec2_security_group", "resource_id": "sg-1"}),
			goldenFact("rule-1", "aws_security_group_rule", map[string]any{
				"account_id": "123456789012", "region": "us-east-1", "group_id": "sg-1",
				"direction": "ingress", "ip_protocol": "tcp", "from_port": 443, "to_port": 443,
				"source_kind": "cidr_ipv4", "source_value": "10.0.0.0/8",
			}),
		}
		rows := packNodeRows(t, reducercontract.DomainSecurityGroupRuleMaterialization, envs)
		if len(rows) != 1 {
			t.Fatalf("pack nodes=%d want 1: %v", len(rows), rows)
		}
		wantUID := facts.StableID("SecurityGroupRule", map[string]any{
			"direction": "ingress", "from_port": "443", "ip_protocol": "tcp", "sg_uid": sgUID,
			"source_kind": "cidr_ipv4", "source_value": "10.0.0.0/8", "to_port": "443",
		})
		if fmt.Sprint(rows[0]["uid"]) != wantUID {
			t.Fatalf("uid pack=%v want %s", rows[0]["uid"], wantUID)
		}
		if rows[0]["name"] != "ingress/tcp/443-443" || rows[0]["from_port"] != "443" || rows[0]["is_internet"] != false {
			t.Fatalf("rule node properties = %v", rows[0])
		}
	})

	t.Run("security_group_rule_duplicate_first_writer_wins", func(t *testing.T) {
		t.Parallel()
		// Three same-identity rule facts where the earliest LeftFactID and the
		// latest LeftFactID carry is_internet=false while the middle LeftFactID
		// carries is_internet=true. Looping across 64 ID prefixes (including
		// right-fact "g1" with f2531/f3860/f7282) guarantees decision-hash
		// orders where the two false facts land before and after true; under
		// duplicate_policy first_writer_wins, is_internet=false must win in
		// every trial.
		ruleAttrs := func(isInternet bool) map[string]any {
			return map[string]any{
				"account_id": "123456789012", "region": "us-east-1", "group_id": "sg-1",
				"direction": "ingress", "ip_protocol": "tcp", "from_port": 443, "to_port": 443,
				"source_kind": "cidr_ipv4", "source_value": "10.0.0.0/8",
				"is_internet": isInternet,
			}
		}
		check := func(sgID, lowID, midID, highID string) {
			t.Helper()
			envs := []facts.Envelope{
				goldenFact(sgID, "aws_resource", map[string]any{"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_ec2_security_group", "resource_id": "sg-1"}),
				goldenFact(midID, "aws_security_group_rule", ruleAttrs(true)),
				goldenFact(lowID, "aws_security_group_rule", ruleAttrs(false)),
				goldenFact(highID, "aws_security_group_rule", ruleAttrs(false)),
			}
			rows := packNodeRows(t, reducercontract.DomainSecurityGroupRuleMaterialization, envs)
			if len(rows) != 1 {
				t.Fatalf("sg=%s pack nodes=%d want 1: %v", sgID, len(rows), rows)
			}
			if rows[0]["is_internet"] != false {
				t.Fatalf("sg=%s low=%s mid=%s high=%s: is_internet = %v, want false (first_writer_wins)", sgID, lowID, midID, highID, rows[0]["is_internet"])
			}
		}
		check("g1", "f2531", "f3860", "f7282")
		for i := range 64 {
			pfx := fmt.Sprintf("t%02d", i)
			check("sg-"+pfx, pfx+"-a", pfx+"-m", pfx+"-z")
		}
	})
}

func packIntent(domain reducercontract.Domain, entity string) reducercontract.Intent {
	return reducercontract.Intent{
		IntentID: "i-golden", ScopeID: "scope-aws-1", GenerationID: "gen-2",
		Domain: domain, EntityKeys: []string{entity}, AttemptCount: 1,
	}
}

func packEdgeRows(t *testing.T, domain reducercontract.Domain, envs []facts.Envelope) []map[string]any {
	t.Helper()
	cp := loadBundledPack(t, domain)
	w := &recordingGraphWriters{}
	h := rulepack.Handler{Pack: cp, Reader: &recordingReader{envs: envs}, Edges: w, AdmissionWriter: w, ReadinessLookup: allReadyLookup}
	if _, err := h.Handle(context.Background(), packIntent(domain, "aws_resource_materialization:scope-aws-1")); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if len(w.edgeRows) == 0 {
		return nil
	}
	return w.edgeRows[0]
}

func packPropRows(t *testing.T, domain reducercontract.Domain, envs []facts.Envelope, entity string) []map[string]any {
	t.Helper()
	cp := loadBundledPack(t, domain)
	w := &recordingGraphWriters{}
	h := rulepack.Handler{Pack: cp, Reader: &recordingReader{envs: envs}, Properties: w, AdmissionWriter: w, ReadinessLookup: allReadyLookup}
	if _, err := h.Handle(context.Background(), packIntent(domain, entity)); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if len(w.propRows) == 0 {
		return nil
	}
	return w.propRows[0]
}

func packNodeRows(t *testing.T, domain reducercontract.Domain, envs []facts.Envelope) []map[string]any {
	t.Helper()
	cp := loadBundledPack(t, domain)
	w := &recordingGraphWriters{}
	published := 0
	h := rulepack.Handler{Pack: cp, Reader: &recordingReader{envs: envs}, Nodes: w, AdmissionWriter: w, PhasePublisher: wave0bPhasePublisher{n: &published}}
	entity := string(domain) + ":scope-aws-1"
	if _, err := h.Handle(context.Background(), packIntent(domain, entity)); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	var rows []map[string]any
	for _, batch := range w.nodeRows {
		rows = append(rows, batch...)
	}
	return rows
}
