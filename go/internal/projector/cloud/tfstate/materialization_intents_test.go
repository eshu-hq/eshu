// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"reflect"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	projectorintent "github.com/eshu-hq/eshu/go/internal/projector/intent"
	"github.com/eshu-hq/eshu/go/internal/reducer"
)

func TestBuildTerraformStateCloudMaterializationReducerIntent(t *testing.T) {
	t.Parallel()

	const (
		scopeID      = "aws:123456789012:us-east-1:all"
		generationID = "gen-1"
	)

	t.Run("triggers on aws_resource using aws_resource_materialization entity key", func(t *testing.T) {
		t.Parallel()
		lookup := projectorintent.NewFactLookup([]facts.Envelope{
			{
				FactID:     "aws-1",
				FactKind:   cloud.AWSResourceFactKind,
				ObservedAt: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC),
				SourceRef:  facts.Ref{SourceSystem: "aws"},
			},
		})
		got, ok := BuildTerraformStateCloudMaterializationReducerIntent(scopeID, generationID, lookup)
		if !ok {
			t.Fatal("ok = false, want true")
		}
		want := projectorintent.ReducerIntent{
			ScopeID:      scopeID,
			GenerationID: generationID,
			Domain:       reducer.DomainTerraformStateCloudMaterialization,
			EntityKey:    "aws_resource_materialization:" + scopeID,
			Reason:       "aws runtime resource facts observed for terraform state cloud join",
			FactID:       "aws-1",
			SourceSystem: "aws",
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %#v, want %#v", got, want)
		}
	})

	t.Run("falls back to ec2_instance_posture when aws_resource is absent", func(t *testing.T) {
		t.Parallel()
		lookup := projectorintent.NewFactLookup([]facts.Envelope{
			{
				FactID:        "ec2-1",
				FactKind:      cloud.EC2InstancePostureFactKind,
				CollectorKind: "aws_cloud",
				ObservedAt:    time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC),
			},
		})
		got, ok := BuildTerraformStateCloudMaterializationReducerIntent(scopeID, generationID, lookup)
		if !ok {
			t.Fatal("ok = false, want true")
		}
		if got.EntityKey != "ec2_instance_node_materialization:"+scopeID || got.FactID != "ec2-1" || got.SourceSystem != "aws_cloud" {
			t.Fatalf("unexpected fallback intent %#v", got)
		}
	})

	t.Run("skips unrelated scopes", func(t *testing.T) {
		t.Parallel()
		lookup := projectorintent.NewFactLookup([]facts.Envelope{
			{FactID: "gcp-1", FactKind: cloud.GCPCloudResourceFactKind},
		})
		if _, ok := BuildTerraformStateCloudMaterializationReducerIntent(scopeID, generationID, lookup); ok {
			t.Fatal("expected ok = false for unrelated fact kinds")
		}
	})
}
