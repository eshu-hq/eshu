// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
)

func TestExtractAWSRelationshipEdgeRowsECSTaskRunsOnEC2Instance(t *testing.T) {
	t.Parallel()

	const (
		ecsScope = "aws:123456789012:us-east-1:ecs"
		ec2Scope = "aws:123456789012:us-east-1:ec2"
		taskARN  = "arn:aws:ecs:us-east-1:123456789012:task/prod/task-1"
		ec2ARN   = "arn:aws:ec2:us-east-1:123456789012:instance/i-0123456789abcdef0"
		ec2ID    = "i-0123456789abcdef0"
	)

	taskEnv := facts.Envelope{
		FactID: "f-task", ScopeID: ecsScope, GenerationID: "gen-ecs",
		FactKind: cloud.AWSResourceFactKind, SchemaVersion: "1.0.0",
		Payload: map[string]any{
			"account_id": "123456789012", "region": "us-east-1",
			"resource_type": "aws_ecs_task", "resource_id": taskARN, "arn": taskARN,
		},
	}
	ec2Env := facts.Envelope{
		FactID: "f-ec2", ScopeID: ec2Scope, GenerationID: "gen-ec2",
		FactKind: cloud.AWSResourceFactKind, SchemaVersion: "1.0.0",
		Payload: map[string]any{
			"account_id": "123456789012", "region": "us-east-1",
			"resource_type": "aws_ec2_instance", "resource_id": ec2ID, "arn": ec2ARN,
		},
	}
	relEnv := facts.Envelope{
		FactID: "f-rel", ScopeID: ecsScope, GenerationID: "gen-ecs",
		FactKind: cloud.AWSRelationshipFactKind, SchemaVersion: "1.0.0",
		Payload: map[string]any{
			"account_id": "123456789012", "region": "us-east-1",
			"source_arn": taskARN, "source_resource_id": taskARN,
			"relationship_type":  "ecs_task_runs_on_ec2_instance",
			"target_type":        "aws_ec2_instance",
			"target_resource_id": ec2ID,
		},
	}

	t.Run("positive sibling scope resolution", func(t *testing.T) {
		t.Parallel()
		rows, tally, quarantined, err := extractAWSRelationshipEdgeRowsWithSiblings(
			[]facts.Envelope{taskEnv},
			[]facts.Envelope{ec2Env},
			[]facts.Envelope{relEnv},
			ecsScope,
		)
		if err != nil {
			t.Fatalf("extractAWSRelationshipEdgeRowsWithSiblings() error = %v", err)
		}
		if len(quarantined) != 0 {
			t.Fatalf("quarantined = %+v, want 0", quarantined)
		}
		if len(rows) != 1 {
			t.Fatalf("len(rows) = %d, want 1 (tally=%+v)", len(rows), tally)
		}
		wantSrc := cloudjoin.CloudResourceUID("123456789012", "us-east-1", "aws_ecs_task", taskARN)
		wantDst := cloudjoin.CloudResourceUID("123456789012", "us-east-1", "aws_ec2_instance", ec2ID)
		if rows[0]["source_uid"] != wantSrc || rows[0]["target_uid"] != wantDst ||
			rows[0]["relationship_type"] != "ecs_task_runs_on_ec2_instance" ||
			rows[0]["target_type"] != "aws_ec2_instance" {
			t.Fatalf("unexpected row: %#v", rows[0])
		}
	})

	t.Run("negative unresolved EC2 target produces no edge", func(t *testing.T) {
		t.Parallel()
		rows, tally, _, err := extractAWSRelationshipEdgeRowsWithSiblings(
			[]facts.Envelope{taskEnv},
			nil,
			[]facts.Envelope{relEnv},
			ecsScope,
		)
		if err != nil {
			t.Fatalf("extractAWSRelationshipEdgeRowsWithSiblings() error = %v", err)
		}
		if len(rows) != 0 || tally.unresolved["aws_ec2_instance"] != 1 {
			t.Fatalf("rows=%v tally.unresolved=%v, want 0 rows and 1 unresolved", rows, tally.unresolved)
		}
	})

	t.Run("ambiguous duplicate bare EC2 ID fails closed", func(t *testing.T) {
		t.Parallel()
		ec2Dup := facts.Envelope{
			FactID: "f-ec2-dup", ScopeID: ec2Scope, GenerationID: "gen-ec2",
			FactKind: cloud.AWSResourceFactKind, SchemaVersion: "1.0.0",
			Payload: map[string]any{
				"account_id": "123456789012", "region": "us-east-1",
				"resource_type": "aws_ec2_host", "resource_id": ec2ID,
			},
		}
		rows, tally, _, err := extractAWSRelationshipEdgeRowsWithSiblings(
			[]facts.Envelope{taskEnv},
			[]facts.Envelope{ec2Env, ec2Dup},
			[]facts.Envelope{relEnv},
			ecsScope,
		)
		if err != nil {
			t.Fatalf("extractAWSRelationshipEdgeRowsWithSiblings() error = %v", err)
		}
		if len(rows) != 0 || tally.ambiguous["aws_ec2_instance"] != 1 {
			t.Fatalf("rows=%v tally.ambiguous=%v, want 0 rows and 1 ambiguous", rows, tally.ambiguous)
		}
	})
}
