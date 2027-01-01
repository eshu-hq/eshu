// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rulepack_test

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/correlation/pack/bundled"
	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/engine/admission/decision"
	"github.com/eshu-hq/eshu/go/internal/reducer/rulepack"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/generic"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/testkit"
)

type noopBenchAdmission struct{}

func (noopBenchAdmission) WriteAdmissionDecisions(context.Context, []decision.AdmissionDecisionWrite) error {
	return nil
}

func loadBenchPack(b *testing.B, domain reducercontract.Domain) rulepack.CompiledPack {
	b.Helper()
	packs, err := rulepack.LoadEmbedded(bundled.FS)
	if err != nil {
		b.Fatalf("LoadEmbedded: %v", err)
	}
	for _, p := range packs {
		if p.Domain == domain {
			return p
		}
	}
	b.Fatalf("domain %s not found", domain)
	return rulepack.CompiledPack{}
}

func BenchmarkRulePackAWS_EC2UsesProfile(b *testing.B) {
	cp := loadBenchPack(b, reducercontract.DomainEC2UsesProfileMaterialization)
	envs := make([]facts.Envelope, 0, 200)
	for i := 0; i < 100; i++ {
		arn := fmt.Sprintf("arn:aws:iam::123456789012:instance-profile/p-%03d", i)
		envs = append(envs,
			envFact(fmt.Sprintf("r-%03d", i), "aws_resource", map[string]any{
				"account_id": "123456789012", "region": "aws-global",
				"resource_type": "aws_iam_instance_profile", "resource_id": arn, "arn": arn,
			}),
			envFact(fmt.Sprintf("p-%03d", i), "ec2_instance_posture", map[string]any{
				"account_id": "123456789012", "region": "us-east-1",
				"instance_id": fmt.Sprintf("i-%08d", i), "instance_profile_arn": arn,
			}),
		)
	}
	runRulePackBench(b, cp, envs)
}

func BenchmarkRulePackAWS_IAMInstanceProfileRole(b *testing.B) {
	cp := loadBenchPack(b, reducercontract.DomainIAMInstanceProfileRoleMaterialization)
	envs := make([]facts.Envelope, 0, 200)
	for i := 0; i < 100; i++ {
		roleARN := fmt.Sprintf("arn:aws:iam::123456789012:role/r-%03d", i)
		envs = append(envs,
			envFact(fmt.Sprintf("role-%03d", i), "aws_resource", map[string]any{
				"account_id": "123456789012", "region": "us-east-1",
				"resource_type": "aws_iam_role", "resource_id": fmt.Sprintf("r-%03d", i), "arn": roleARN,
			}),
			envFact(fmt.Sprintf("prof-%03d", i), "aws_resource", map[string]any{
				"account_id": "123456789012", "region": "us-east-1",
				"resource_type": "aws_iam_instance_profile", "resource_id": fmt.Sprintf("p-%03d", i),
				"attributes": map[string]any{"role_arns": []any{roleARN}},
			}),
		)
	}
	runRulePackBench(b, cp, envs)
}

func BenchmarkRulePackAWS_S3ExternalPrincipalGrant(b *testing.B) {
	cp := loadBenchPack(b, reducercontract.DomainS3ExternalPrincipalGrantMaterialization)
	envs := make([]facts.Envelope, 0, 200)
	for i := 0; i < 100; i++ {
		bname := fmt.Sprintf("bucket-%03d", i)
		envs = append(envs,
			envFact(fmt.Sprintf("b-%03d", i), "aws_resource", map[string]any{
				"account_id": "123456789012", "region": "us-east-1",
				"resource_type": "aws_s3_bucket", "resource_id": "arn:aws:s3:::" + bname,
				"arn": "arn:aws:s3:::" + bname, "name": bname,
			}),
			envFact(fmt.Sprintf("g-%03d", i), "s3_external_principal_grant", map[string]any{
				"bucket_name": bname, "principal_kind": "aws_account",
				"principal_value": fmt.Sprintf("%012d", 200000000000+i), "grant_outcome": "cross_account",
				"is_public": false, "is_cross_account": true, "is_service_principal": false,
			}),
		)
	}
	runRulePackBench(b, cp, envs)
}

func BenchmarkRulePackAWS_S3LogsTo(b *testing.B) {
	cp := loadBenchPack(b, reducercontract.DomainS3LogsToMaterialization)
	envs := make([]facts.Envelope, 0, 201)
	envs = append(envs, envFact("b-log", "aws_resource", map[string]any{
		"account_id": "123456789012", "region": "us-east-1",
		"resource_type": "aws_s3_bucket", "resource_id": "arn:aws:s3:::central-logs",
		"arn": "arn:aws:s3:::central-logs", "name": "central-logs",
	}))
	for i := 0; i < 100; i++ {
		bname := fmt.Sprintf("src-bucket-%03d", i)
		envs = append(envs,
			envFact(fmt.Sprintf("b-%03d", i), "aws_resource", map[string]any{
				"account_id": "123456789012", "region": "us-east-1",
				"resource_type": "aws_s3_bucket", "resource_id": "arn:aws:s3:::" + bname,
				"arn": "arn:aws:s3:::" + bname, "name": bname,
			}),
			envFact(fmt.Sprintf("p-%03d", i), "s3_bucket_posture", map[string]any{
				"account_id": "123456789012", "region": "us-east-1",
				"bucket_name": bname, "logging_target_bucket": "central-logs",
			}),
		)
	}
	runRulePackBench(b, cp, envs)
}

func BenchmarkRulePackAWS_EC2BlockDeviceKMSPosture(b *testing.B) {
	cp := loadBenchPack(b, reducercontract.DomainEC2BlockDeviceKMSPostureMaterialization)
	envs := make([]facts.Envelope, 0, 301)
	keyARN := "arn:aws:kms:us-east-1:123456789012:key/cmk-1"
	envs = append(envs, envFact("k-1", "aws_resource", map[string]any{
		"account_id": "123456789012", "region": "us-east-1",
		"resource_type": "aws_kms_key", "resource_id": "cmk-1", "arn": keyARN,
		"attributes": map[string]any{"key_manager": "CUSTOMER"},
	}))
	for i := 0; i < 100; i++ {
		inst := fmt.Sprintf("i-%08d", i)
		vol := fmt.Sprintf("vol-%08d", i)
		envs = append(envs,
			envFact(fmt.Sprintf("p-%03d", i), "ec2_instance_posture", map[string]any{
				"account_id": "123456789012", "region": "us-east-1",
				"instance_id": inst, "block_devices": []any{map[string]any{"volume_id": vol}},
			}),
			envFact(fmt.Sprintf("v-%03d", i), "aws_resource", map[string]any{
				"account_id": "123456789012", "region": "us-east-1",
				"resource_type": "aws_ec2_volume", "resource_id": vol,
				"attributes": map[string]any{
					"encrypted":   true,
					"attachments": []any{map[string]any{"instance_id": inst, "state": "attached"}},
				},
			}),
			envFact(fmt.Sprintf("rel-%03d", i), "aws_relationship", map[string]any{
				"account_id": "123456789012", "region": "us-east-1",
				"relationship_type":  "ec2_volume_uses_kms_key",
				"source_resource_id": vol, "target_arn": keyARN,
			}),
		)
	}
	runRulePackBench(b, cp, envs)
}

func runRulePackBench(b *testing.B, cp rulepack.CompiledPack, envs []facts.Envelope) {
	b.Helper()
	exec := testkit.NoopGroupExecutor{}
	h := rulepack.Handler{
		Pack:            cp,
		Reader:          &recordingReader{envs: envs},
		Nodes:           generic.NewGenericNodeWriter(exec, 500),
		Edges:           generic.NewGenericEdgeWriter(exec, 500),
		Properties:      generic.NewGenericNodePropertyWriter(exec, 500),
		AdmissionWriter: noopBenchAdmission{},
		ReadinessLookup: allReadyLookup,
		Logger:          slog.New(slog.NewTextHandler(io.Discard, nil)),
		PriorGenerationCheck: func(context.Context, string, string) (bool, error) {
			return false, nil
		},
	}
	intent := reducercontract.Intent{
		IntentID:     "bench-intent",
		ScopeID:      "scope-aws-1",
		GenerationID: "gen-2",
		Domain:       cp.Domain,
		EntityKeys:   []string{"aws_resource_materialization:scope-aws-1"},
		AttemptCount: 1,
	}
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := h.Handle(ctx, intent); err != nil {
			b.Fatalf("Handle: %v", err)
		}
	}
}
