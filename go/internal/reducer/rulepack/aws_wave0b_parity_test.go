// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rulepack_test

import (
	"context"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/contract/phase"
	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/rulepack"
)

type wave0bPhasePublisher struct{ n *int }

func (p wave0bPhasePublisher) PublishGraphProjectionPhases(context.Context, []phase.PhaseState) error {
	*p.n++
	return nil
}

func TestBundledIAMCanAssumeParity(t *testing.T) {
	t.Parallel()
	cp := loadBundledPack(t, reducercontract.DomainIAMCanAssumeMaterialization)
	roleARN := "arn:aws:iam::123456789012:role/target"
	assuming := "arn:aws:iam::123456789012:role/ci"
	envs := []facts.Envelope{
		envFact("r-target", "aws_resource", map[string]any{"account_id": "123456789012", "region": "aws-global", "resource_type": "aws_iam_role", "resource_id": roleARN, "arn": roleARN}),
		envFact("r-ci", "aws_resource", map[string]any{"account_id": "123456789012", "region": "aws-global", "resource_type": "aws_iam_role", "resource_id": assuming, "arn": assuming}),
		envFact("p-1", "aws_iam_permission", map[string]any{
			"principal_arn": roleARN, "policy_source": "trust", "effect": "Allow",
			"assume_principals": []any{assuming, "*", "ec2.amazonaws.com"},
		}),
	}
	w := &recordingGraphWriters{}
	h := rulepack.Handler{Pack: cp, Reader: &recordingReader{envs: envs}, Edges: w, AdmissionWriter: w, ReadinessLookup: allReadyLookup}
	intent := reducercontract.Intent{IntentID: "i-assume", ScopeID: "scope-aws-1", GenerationID: "gen-2", Domain: cp.Domain, EntityKeys: []string{"aws_resource_materialization:scope-aws-1"}, AttemptCount: 1}
	res, err := h.Handle(context.Background(), intent)
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if res.CanonicalWrites != 1 || len(w.edgeRows) != 1 || len(w.edgeRows[0]) != 1 {
		t.Fatalf("writes=%d rows=%v", res.CanonicalWrites, w.edgeRows)
	}
	row := w.edgeRows[0][0]
	if row["principal_kind"] != "role" || row["resolution_mode"] != "arn" {
		t.Fatalf("row = %v", row)
	}
	// CAN_ASSUME is shared with the Tier-3 role-chain plugin, whose host keys
	// its edges on writer_key. The pack must key on its own writer_key so
	// neither writer's MERGE lands on, or suppresses, the other's edge.
	if got := w.edgeSpecs[0].RelationshipIdentityKeys; !slices.Equal(got, []string{"writer_key"}) {
		t.Fatalf("relationship identity keys = %v, want [writer_key]", got)
	}
	if row["writer_key"] != "iam_can_assume" {
		t.Fatalf("writer_key = %v, want iam_can_assume", row["writer_key"])
	}
}

func TestBundledEC2InstanceIdentityParity(t *testing.T) {
	t.Parallel()
	cp := loadBundledPack(t, reducercontract.DomainEC2InstanceIdentityMaterialization)
	envs := []facts.Envelope{
		envFact("i-1", "aws_resource", map[string]any{
			"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_ec2_instance",
			"resource_id": "i-1", "attributes": map[string]any{"ami_id": "ami-1", "display_name": "web"},
		}),
		envFact("i-bare", "aws_resource", map[string]any{
			"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_ec2_instance", "resource_id": "i-bare",
		}),
	}
	w := &recordingGraphWriters{}
	h := rulepack.Handler{Pack: cp, Reader: &recordingReader{envs: envs}, Properties: w, AdmissionWriter: w, ReadinessLookup: allReadyLookup}
	intent := reducercontract.Intent{IntentID: "i-ident", ScopeID: "scope-aws-1", GenerationID: "gen-2", Domain: cp.Domain, EntityKeys: []string{"ec2_instance_node_materialization:scope-aws-1"}, AttemptCount: 1}
	res, err := h.Handle(context.Background(), intent)
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if res.CanonicalWrites != 1 || len(w.propRows) != 1 || len(w.propRows[0]) != 1 {
		t.Fatalf("writes=%d rows=%v", res.CanonicalWrites, w.propRows)
	}
	if w.propRows[0][0]["ami_id"] != "ami-1" || w.propRows[0][0]["display_name"] != "web" {
		t.Fatalf("row = %v", w.propRows[0][0])
	}
}

func TestBundledRDSPostureParity(t *testing.T) {
	t.Parallel()
	cp := loadBundledPack(t, reducercontract.DomainRDSPostureMaterialization)
	arn := "arn:aws:rds:us-east-1:123456789012:db:orders"
	envs := []facts.Envelope{
		envFact("r-1", "aws_resource", map[string]any{"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_rds_db_instance", "resource_id": arn, "arn": arn}),
		envFact("p-1", "rds_instance_posture", map[string]any{
			"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_rds_db_instance",
			"resource_id": arn, "arn": arn, "identifier": "orders", "engine": "postgres",
			"publicly_accessible": true, "storage_encrypted": true, "iam_database_authentication_enabled": true,
			"multi_az": true, "deletion_protection": true, "backup_retention_period": 7,
			"performance_insights_enabled": true, "performance_insights_retention_days": 7,
			"parameter_groups":    []any{"b", "a", "a"},
			"security_parameters": map[string]any{"ssl": "1"},
		}),
		envFact("p-ghost", "rds_instance_posture", map[string]any{
			"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_rds_db_instance",
			"resource_id":         "arn:aws:rds:us-east-1:123456789012:db:ghost",
			"publicly_accessible": false, "storage_encrypted": false, "iam_database_authentication_enabled": false,
			"multi_az": false, "deletion_protection": false, "backup_retention_period": 0,
			"performance_insights_enabled": false, "performance_insights_retention_days": 0,
		}),
	}
	w := &recordingGraphWriters{}
	h := rulepack.Handler{Pack: cp, Reader: &recordingReader{envs: envs}, Properties: w, AdmissionWriter: w, ReadinessLookup: allReadyLookup}
	intent := reducercontract.Intent{IntentID: "i-rds", ScopeID: "scope-aws-1", GenerationID: "gen-2", Domain: cp.Domain, EntityKeys: []string{"aws_resource_materialization:scope-aws-1"}, AttemptCount: 1}
	res, err := h.Handle(context.Background(), intent)
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if res.CanonicalWrites != 1 || len(w.propRows) != 1 || len(w.propRows[0]) != 1 {
		t.Fatalf("writes=%d rows=%v", res.CanonicalWrites, w.propRows)
	}
	row := w.propRows[0][0]
	if row["rds_public_exposure_state"] != "candidate_public_endpoint" {
		t.Fatalf("row = %v", row)
	}
	if row["rds_publicly_accessible"] != true {
		t.Fatalf("rds_publicly_accessible = %#v", row["rds_publicly_accessible"])
	}
}

func TestBundledS3InternetExposureParity(t *testing.T) {
	t.Parallel()
	cp := loadBundledPack(t, reducercontract.DomainS3InternetExposureMaterialization)
	envs := []facts.Envelope{
		envFact("b-1", "aws_resource", map[string]any{"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_s3_bucket", "resource_id": "arn:aws:s3:::orders", "arn": "arn:aws:s3:::orders", "name": "orders"}),
		envFact("p-1", "s3_bucket_posture", map[string]any{"bucket_name": "orders", "policy_grants_public": true, "restrict_public_buckets": false}),
		envFact("p-ghost", "s3_bucket_posture", map[string]any{"bucket_name": "ghost", "policy_grants_public": true, "restrict_public_buckets": false}),
	}
	w := &recordingGraphWriters{}
	h := rulepack.Handler{Pack: cp, Reader: &recordingReader{envs: envs}, Properties: w, AdmissionWriter: w, ReadinessLookup: allReadyLookup}
	intent := reducercontract.Intent{IntentID: "i-s3", ScopeID: "scope-aws-1", GenerationID: "gen-2", Domain: cp.Domain, EntityKeys: []string{"aws_resource_materialization:scope-aws-1"}, AttemptCount: 1}
	res, err := h.Handle(context.Background(), intent)
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if res.CanonicalWrites != 1 || len(w.propRows) == 0 || w.propRows[0][0]["s3_internet_exposure_state"] != "exposed" || w.propRows[0][0]["s3_internet_exposed"] != true {
		t.Fatalf("writes=%d rows=%v", res.CanonicalWrites, w.propRows)
	}
}

func TestBundledSecurityGroupCIDRParityAndPhasePublish(t *testing.T) {
	t.Parallel()
	cp := loadBundledPack(t, reducercontract.DomainSecurityGroupCidrMaterialization)
	envs := []facts.Envelope{
		envFact("sg-1", "aws_security_group_rule", map[string]any{"account_id": "123456789012", "region": "us-east-1", "source_kind": "cidr_ipv4", "source_value": "10.1.2.3/8"}),
		envFact("sg-2", "aws_security_group_rule", map[string]any{"account_id": "123456789012", "region": "us-east-1", "source_kind": "cidr_ipv4", "source_value": "0.0.0.0/0"}),
		envFact("sg-3", "aws_security_group_rule", map[string]any{"account_id": "123456789012", "region": "us-east-1", "source_kind": "prefix_list", "source_value": "pl-1234"}),
		envFact("sg-bad", "aws_security_group_rule", map[string]any{"source_kind": "cidr_ipv4", "source_value": "nope"}),
	}
	w := &recordingGraphWriters{}
	published := 0
	h := rulepack.Handler{
		Pack: cp, Reader: &recordingReader{envs: envs}, Nodes: w, AdmissionWriter: w,
		PhasePublisher: wave0bPhasePublisher{n: &published},
	}
	intent := reducercontract.Intent{IntentID: "i-cidr", ScopeID: "scope-aws-1", GenerationID: "gen-2", Domain: cp.Domain, EntityKeys: []string{"security_group_cidr_materialization:scope-aws-1"}, AttemptCount: 1}
	res, err := h.Handle(context.Background(), intent)
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if published != 1 {
		t.Fatalf("published = %d, want 1", published)
	}
	if res.CanonicalWrites != 3 {
		t.Fatalf("writes=%d rows=%v", res.CanonicalWrites, w.nodeRows)
	}
}

// TestBundledEC2InstanceIdentityOmitsBlankOptionalFields keeps the retired
// extractor's rule: a blank identity field is absent, never an empty string, so
// an IS NOT NULL reader does not match it. Each field in turn is the only
// populated one and admits the row while its siblings are blank.
func TestBundledEC2InstanceIdentityOmitsBlankOptionalFields(t *testing.T) {
	t.Parallel()
	fields := []string{"ami_id", "display_name", "launch_template_id", "autoscaling_group_name"}
	for name, blank := range map[string]string{"empty": "", "spaces": "   ", "newline": "\n\t"} {
		for _, populated := range fields {
			t.Run(name+"/"+populated, func(t *testing.T) {
				t.Parallel()
				attrs := map[string]any{}
				for _, field := range fields {
					attrs[field] = blank
				}
				attrs[populated] = " value one "
				rows := packPropRows(t, reducercontract.DomainEC2InstanceIdentityMaterialization, []facts.Envelope{
					envFact("i-1", "aws_resource", map[string]any{
						"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_ec2_instance",
						"resource_id": "i-1", "attributes": attrs,
					}),
				}, "ec2_instance_node_materialization:scope-aws-1")
				if len(rows) != 1 {
					t.Fatalf("rows = %v, want 1", rows)
				}
				for _, field := range fields {
					got, present := rows[0][field]
					if field == populated {
						if got != "value one" {
							t.Errorf("%s = %#v, want the trimmed value", field, got)
						}
						continue
					}
					if present && got != nil {
						t.Errorf("%s = %#v, want it omitted", field, got)
					}
				}
			})
		}
	}
}

// TestBundledSecurityGroupCIDRCollapsesMixedConfidenceDuplicates proves two
// rules that canonicalize to one CIDR, or name one prefix list, produce one
// node even when their source confidence differs. Without a duplicate_policy the
// differing truth levels are an intent collision that aborts the whole scope.
func TestBundledSecurityGroupCIDRCollapsesMixedConfidenceDuplicates(t *testing.T) {
	t.Parallel()
	rule := func(id, confidence, kind, value string) facts.Envelope {
		env := envFact(id, "aws_security_group_rule", map[string]any{
			"account_id": "123456789012", "region": "us-east-1", "source_kind": kind, "source_value": value,
		})
		env.SourceConfidence = confidence
		return env
	}
	for name, confidence := range map[string][2]string{
		"strong_first": {facts.SourceConfidenceObserved, facts.SourceConfidenceInferred},
		"weak_first":   {facts.SourceConfidenceInferred, facts.SourceConfidenceObserved},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rows := packNodeRows(t, reducercontract.DomainSecurityGroupCidrMaterialization, []facts.Envelope{
				rule("sg-1", confidence[0], "cidr_ipv4", "10.1.2.3/8"),
				rule("sg-2", confidence[1], "cidr_ipv4", "10.0.0.0/8"),
				rule("sg-3", confidence[0], "prefix_list", "pl-1234"),
				rule("sg-4", confidence[1], "prefix_list", "pl-1234"),
			})
			if len(rows) != 2 {
				t.Fatalf("rows = %v, want one CidrBlock and one PrefixList", rows)
			}
			got := map[any]int{}
			for _, row := range rows {
				got[row["cidr"]]++
				got[row["prefix_list_id"]]++
			}
			if got["10.0.0.0/8"] != 1 || got["pl-1234"] != 1 {
				t.Fatalf("rows = %v, want 10.0.0.0/8 and pl-1234 once each", rows)
			}
		})
	}
}
