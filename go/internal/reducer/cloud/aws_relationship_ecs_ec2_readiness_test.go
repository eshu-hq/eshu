// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/crossscope"
)

func TestAWSRelationshipECSTaskRunsOnEC2SiblingReadiness(t *testing.T) {
	t.Parallel()

	const (
		ecsScope = "aws:123456789012:us-east-1:ecs"
		ec2Scope = "aws:123456789012:us-east-1:ec2"
	)

	now := time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)
	ecsTask := awsResourceEnvelope(map[string]any{
		"account_id":    "123456789012",
		"region":        "us-east-1",
		"resource_type": "aws_ecs_task",
		"resource_id":   "arn:aws:ecs:us-east-1:123456789012:task/prod/task-1",
		"arn":           "arn:aws:ecs:us-east-1:123456789012:task/prod/task-1",
	})
	ecsTask.ScopeID = ecsScope
	ecsRunsOnEC2 := awsRelationshipEnvelope(map[string]any{
		"account_id":         "123456789012",
		"region":             "us-east-1",
		"relationship_type":  "ecs_task_runs_on_ec2_instance",
		"source_resource_id": "arn:aws:ecs:us-east-1:123456789012:task/prod/task-1",
		"source_arn":         "arn:aws:ecs:us-east-1:123456789012:task/prod/task-1",
		"target_resource_id": "i-0abc123def4567890",
		"target_type":        "aws_ec2_instance",
	})
	ecsRunsOnEC2.ScopeID = ecsScope

	ec2Inst := liveEC2InstanceResourceEnvelope()
	ec2Inst.ScopeID = ec2Scope

	ecsIntent := reducercontract.Intent{
		IntentID:       "intent-ecs-runs-on-ec2",
		Domain:         reducercontract.DomainAWSRelationshipMaterialization,
		ScopeID:        ecsScope,
		GenerationID:   "gen-ecs-1",
		EntityKeys:     []string{"aws_resource_materialization:" + ecsScope},
		CycleStartedAt: now,
	}

	assertDefersTargetNotReady := func(t *testing.T, err error) {
		t.Helper()
		var classified interface {
			Retryable() bool
			FailureClass() string
		}
		if err == nil || !errors.As(err, &classified) || !classified.Retryable() ||
			classified.FailureClass() != AWSRelationshipTargetNotReadyFailureClass {
			t.Fatalf("Handle() error = %v, want retryable %s", err, AWSRelationshipTargetNotReadyFailureClass)
		}
	}

	t.Run("defers when sibling ec2 scope is inactive with uncommitted nodes (with ReadinessWaits)", func(t *testing.T) {
		t.Parallel()

		writer := &recordingCloudResourceEdgeWriter{}
		ledger := &usesWaitLedger{rows: map[string]crossscope.ReadinessWait{}}
		handler := AWSRelationshipMaterializationHandler{
			FactLoader: &stubFactLoader{envelopes: []facts.Envelope{ecsTask, ecsRunsOnEC2}},
			EdgeWriter: writer,
			CrossScopeTargets: &stubAWSSiblingTargetLoader{
				snapshot: cloudjoin.SiblingTargetSnapshot{
					Scopes: []cloudjoin.SiblingTargetScope{
						{
							ScopeID:            ec2Scope,
							ActiveGenerationID: "gen-ec2-1",
							GenerationActive:   false,
							NodesCommitted:     false,
							GenerationPending:  false,
						},
					},
				},
			},
			ReadinessLookup: perUnitReadyLookup(map[string]bool{
				"aws_resource_materialization:" + ecsScope: true,
			}),
			ReadinessWaits:   ledger,
			ReadinessMaxWait: 10 * time.Minute,
			Now:              func() time.Time { return now },
		}

		_, err := handler.Handle(context.Background(), ecsIntent)
		assertDefersTargetNotReady(t, err)
		if len(writer.writtenRows) != 0 {
			t.Fatalf("writtenRows = %d, want 0 when sibling ec2 is uncommitted", len(writer.writtenRows))
		}
	})

	t.Run("defers when sibling ec2 scope is inactive with uncommitted nodes (without ReadinessWaits)", func(t *testing.T) {
		t.Parallel()

		writer := &recordingCloudResourceEdgeWriter{}
		handler := AWSRelationshipMaterializationHandler{
			FactLoader: &stubFactLoader{envelopes: []facts.Envelope{ecsTask, ecsRunsOnEC2}},
			EdgeWriter: writer,
			CrossScopeTargets: &stubAWSSiblingTargetLoader{
				snapshot: cloudjoin.SiblingTargetSnapshot{
					Scopes: []cloudjoin.SiblingTargetScope{
						{
							ScopeID:            ec2Scope,
							ActiveGenerationID: "gen-ec2-1",
							GenerationActive:   false,
							NodesCommitted:     false,
							GenerationPending:  false,
						},
					},
				},
			},
			ReadinessLookup: perUnitReadyLookup(map[string]bool{
				"aws_resource_materialization:" + ecsScope: true,
			}),
		}

		_, err := handler.Handle(context.Background(), ecsIntent)
		assertDefersTargetNotReady(t, err)
		if len(writer.writtenRows) != 0 {
			t.Fatalf("writtenRows = %d, want 0 when sibling ec2 is uncommitted", len(writer.writtenRows))
		}
	})

	t.Run("defers when sibling ec2 scope is active but ec2_instance_node_materialization is uncommitted", func(t *testing.T) {
		t.Parallel()

		clock := now
		writer := &recordingCloudResourceEdgeWriter{}
		ledger := &usesWaitLedger{rows: map[string]crossscope.ReadinessWait{}}
		loader := &stubAWSSiblingTargetLoader{
			snapshot: cloudjoin.SiblingTargetSnapshot{
				Scopes: []cloudjoin.SiblingTargetScope{
					{
						ScopeID:            ec2Scope,
						ActiveGenerationID: "gen-ec2-1",
						GenerationActive:   true,
						NodesCommitted:     true,
					},
				},
				Resources: map[string][]facts.Envelope{
					ec2Scope: {ec2Inst},
				},
			},
		}
		handler := AWSRelationshipMaterializationHandler{
			FactLoader:        &stubFactLoader{envelopes: []facts.Envelope{ecsTask, ecsRunsOnEC2}},
			EdgeWriter:        writer,
			CrossScopeTargets: loader,
			ReadinessLookup: perUnitReadyLookup(map[string]bool{
				"aws_resource_materialization:" + ecsScope: true,
				// ec2_instance_node_materialization:<ec2Scope> is NOT ready yet!
			}),
			ReadinessWaits:   ledger,
			ReadinessMaxWait: 10 * time.Minute,
			Now:              func() time.Time { return clock },
		}

		_, err := handler.Handle(context.Background(), ecsIntent)
		assertDefersTargetNotReady(t, err)
		if len(writer.writtenRows) != 0 {
			t.Fatalf("writtenRows = %d, want 0 before ec2_instance_node_materialization commits", len(writer.writtenRows))
		}

		// Subsequent retry poll while still uncommitted must continue deferring without dropping the edge.
		clock = clock.Add(1 * time.Minute)
		_, err = handler.Handle(context.Background(), ecsIntent)
		assertDefersTargetNotReady(t, err)
	})

	t.Run("defers when sibling ec2 scope does not exist yet and settles after max wait", func(t *testing.T) {
		t.Parallel()

		clock := now
		writer := &recordingCloudResourceEdgeWriter{}
		ledger := &usesWaitLedger{rows: map[string]crossscope.ReadinessWait{}}
		handler := AWSRelationshipMaterializationHandler{
			FactLoader:        &stubFactLoader{envelopes: []facts.Envelope{ecsTask, ecsRunsOnEC2}},
			EdgeWriter:        writer,
			CrossScopeTargets: &stubAWSSiblingTargetLoader{snapshot: cloudjoin.SiblingTargetSnapshot{}},
			ReadinessLookup: perUnitReadyLookup(map[string]bool{
				"aws_resource_materialization:" + ecsScope: true,
			}),
			ReadinessWaits:   ledger,
			ReadinessMaxWait: 10 * time.Minute,
			Now:              func() time.Time { return clock },
		}

		_, err := handler.Handle(context.Background(), ecsIntent)
		assertDefersTargetNotReady(t, err)

		// Once ReadinessMaxWait elapses (e.g. EC2 collector disabled), wait settles cleanly without deadlocking.
		clock = clock.Add(11 * time.Minute)
		res, err := handler.Handle(context.Background(), ecsIntent)
		if err != nil {
			t.Fatalf("Handle() after max wait error = %v, want clean settle", err)
		}
		if res.Status != reducercontract.ResultStatusSucceeded {
			t.Fatalf("status = %q, want %q", res.Status, reducercontract.ResultStatusSucceeded)
		}
	})

	t.Run("materializes RUNS_ON edge once sibling ec2 canonical nodes are committed", func(t *testing.T) {
		t.Parallel()

		writer := &recordingCloudResourceEdgeWriter{}
		ledger := &usesWaitLedger{rows: map[string]crossscope.ReadinessWait{}}
		handler := AWSRelationshipMaterializationHandler{
			FactLoader: &stubFactLoader{envelopes: []facts.Envelope{ecsTask, ecsRunsOnEC2}},
			EdgeWriter: writer,
			CrossScopeTargets: &stubAWSSiblingTargetLoader{
				snapshot: cloudjoin.SiblingTargetSnapshot{
					Scopes: []cloudjoin.SiblingTargetScope{
						{
							ScopeID:            ec2Scope,
							ActiveGenerationID: "gen-ec2-1",
							GenerationActive:   true,
							NodesCommitted:     true,
						},
					},
					Resources: map[string][]facts.Envelope{
						ec2Scope: {ec2Inst},
					},
				},
			},
			ReadinessLookup: perUnitReadyLookup(map[string]bool{
				"aws_resource_materialization:" + ecsScope:      true,
				"ec2_instance_node_materialization:" + ec2Scope: true,
			}),
			ReadinessWaits:   ledger,
			ReadinessMaxWait: 10 * time.Minute,
			Now:              func() time.Time { return now },
		}

		res, err := handler.Handle(context.Background(), ecsIntent)
		if err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if res.Status != reducercontract.ResultStatusSucceeded || res.CanonicalWrites != 1 {
			t.Fatalf("result = %+v, want Succeeded with 1 canonical write", res)
		}
		if len(writer.writtenRows) != 1 || writer.writtenRows[0]["relationship_type"] != relationshipTypeECSTaskRunsOnEC2Instance {
			t.Fatalf("writtenRows = %+v, want 1 %s edge", writer.writtenRows, relationshipTypeECSTaskRunsOnEC2Instance)
		}
	})

	t.Run("does not block non-EC2 ECS relationships when sibling ec2 is inactive", func(t *testing.T) {
		t.Parallel()

		ecsCluster := awsResourceEnvelope(map[string]any{
			"account_id":    "123456789012",
			"region":        "us-east-1",
			"resource_type": "aws_ecs_cluster",
			"resource_id":   "arn:aws:ecs:us-east-1:123456789012:cluster/prod",
			"arn":           "arn:aws:ecs:us-east-1:123456789012:cluster/prod",
		})
		ecsCluster.ScopeID = ecsScope
		taskInCluster := awsRelationshipEnvelope(map[string]any{
			"account_id":         "123456789012",
			"region":             "us-east-1",
			"relationship_type":  "ecs_task_in_cluster",
			"source_resource_id": "arn:aws:ecs:us-east-1:123456789012:task/prod/task-1",
			"source_arn":         "arn:aws:ecs:us-east-1:123456789012:task/prod/task-1",
			"target_resource_id": "arn:aws:ecs:us-east-1:123456789012:cluster/prod",
			"target_arn":         "arn:aws:ecs:us-east-1:123456789012:cluster/prod",
			"target_type":        "aws_ecs_cluster",
		})
		taskInCluster.ScopeID = ecsScope

		writer := &recordingCloudResourceEdgeWriter{}
		handler := AWSRelationshipMaterializationHandler{
			FactLoader: &stubFactLoader{envelopes: []facts.Envelope{ecsTask, ecsCluster, taskInCluster}},
			EdgeWriter: writer,
			CrossScopeTargets: &stubAWSSiblingTargetLoader{
				snapshot: cloudjoin.SiblingTargetSnapshot{
					Scopes: []cloudjoin.SiblingTargetScope{
						{ScopeID: ec2Scope, ActiveGenerationID: "gen-ec2-1", GenerationActive: false, NodesCommitted: false},
					},
				},
			},
			ReadinessLookup: perUnitReadyLookup(map[string]bool{
				"aws_resource_materialization:" + ecsScope: true,
			}),
		}

		res, err := handler.Handle(context.Background(), ecsIntent)
		if err != nil {
			t.Fatalf("Handle() error = %v, want nil for non-EC2 relationship", err)
		}
		if res.Status != reducercontract.ResultStatusSucceeded {
			t.Fatalf("status = %q, want %q", res.Status, reducercontract.ResultStatusSucceeded)
		}
	})

	t.Run("enforces local ec2_instance_node_materialization when non-ec2 slice carries local EC2 resource", func(t *testing.T) {
		t.Parallel()

		localEC2 := liveEC2InstanceResourceEnvelope()
		localEC2.ScopeID = ecsScope
		writer := &recordingCloudResourceEdgeWriter{}
		handler := AWSRelationshipMaterializationHandler{
			FactLoader:        &stubFactLoader{envelopes: []facts.Envelope{ecsTask, localEC2, ecsRunsOnEC2}},
			EdgeWriter:        writer,
			CrossScopeTargets: &stubAWSSiblingTargetLoader{snapshot: cloudjoin.SiblingTargetSnapshot{}},
			ReadinessLookup: perUnitReadyLookup(map[string]bool{
				"aws_resource_materialization:" + ecsScope: true,
			}),
		}

		_, err := handler.Handle(context.Background(), ecsIntent)
		var classified interface {
			Retryable() bool
			FailureClass() string
		}
		if err == nil || !errors.As(err, &classified) || !classified.Retryable() ||
			classified.FailureClass() != AWSRelationshipEC2InstanceNodesNotReadyFailureClass {
			t.Fatalf("Handle() error = %v, want retryable %s", err, AWSRelationshipEC2InstanceNodesNotReadyFailureClass)
		}
	})

	t.Run("materializes RUNS_ON edge without ReadinessWaits once sibling ec2 is ready", func(t *testing.T) {
		t.Parallel()
		writer := &recordingCloudResourceEdgeWriter{}
		handler := AWSRelationshipMaterializationHandler{
			FactLoader: &stubFactLoader{envelopes: []facts.Envelope{ecsTask, ecsRunsOnEC2}},
			EdgeWriter: writer,
			CrossScopeTargets: &stubAWSSiblingTargetLoader{
				snapshot: cloudjoin.SiblingTargetSnapshot{
					Scopes:    []cloudjoin.SiblingTargetScope{{ScopeID: ec2Scope, ActiveGenerationID: "gen-ec2-1", GenerationActive: true, NodesCommitted: true}},
					Resources: map[string][]facts.Envelope{ec2Scope: {ec2Inst}},
				},
			},
			ReadinessLookup: perUnitReadyLookup(map[string]bool{
				"aws_resource_materialization:" + ecsScope:      true,
				"ec2_instance_node_materialization:" + ec2Scope: true,
			}),
		}
		res, err := handler.Handle(context.Background(), ecsIntent)
		if err != nil || res.Status != reducercontract.ResultStatusSucceeded || len(writer.writtenRows) != 1 {
			t.Fatalf("Handle() = (%+v, %v) rows=%d, want Succeeded with 1 row", res, err, len(writer.writtenRows))
		}
	})
}

func TestAWSRelationshipEC2ReadinessHelpers(t *testing.T) {
	t.Parallel()

	const (
		ecsScope      = "aws:123456789012:us-east-1:ecs"
		ec2Scope      = "aws:123456789012:us-east-1:ec2"
		kmsScope      = "aws:123456789012:us-east-1:kms"
		unslicedScope = "aws:123456789012:us-east-1"
	)

	if !isSplitSliceNonEC2AWSScope(ecsScope) || isSplitSliceNonEC2AWSScope(ec2Scope) ||
		isSplitSliceNonEC2AWSScope(unslicedScope) || isSplitSliceNonEC2AWSScope("non-aws-scope") {
		t.Fatal("isSplitSliceNonEC2AWSScope mismatch")
	}
	if !isEC2CapableAWSSlice("") || !isEC2CapableAWSSlice("ec2") || isEC2CapableAWSSlice("kms") {
		t.Fatal("isEC2CapableAWSSlice mismatch")
	}

	ecsTask := awsResourceEnvelope(map[string]any{
		"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_ecs_task",
		"resource_id": "arn:aws:ecs:us-east-1:123456789012:task/prod/task-1",
		"arn":         "arn:aws:ecs:us-east-1:123456789012:task/prod/task-1",
	})
	ecsRunsOnEC2 := awsRelationshipEnvelope(map[string]any{
		"account_id": "123456789012", "region": "us-east-1",
		"relationship_type":  "ecs_task_runs_on_ec2_instance",
		"source_resource_id": "arn:aws:ecs:us-east-1:123456789012:task/prod/task-1",
		"target_resource_id": "i-0abc123def4567890", "target_type": "aws_ec2_instance",
	})
	usesKMS := awsRelationshipEnvelope(map[string]any{
		"account_id": "123456789012", "region": "us-east-1",
		"relationship_type":  "USES_KMS_KEY",
		"source_resource_id": "arn:aws:ecs:us-east-1:123456789012:task/prod/task-1",
		"target_resource_id": "arn:aws:kms:us-east-1:123456789012:key/k-1", "target_type": "aws_kms_key",
	})
	localEC2 := liveEC2InstanceResourceEnvelope()
	unreadyLookup := perUnitReadyLookup(map[string]bool{"ec2_instance_node_materialization:" + ec2Scope: false})
	readyEC2 := AWSRelationshipMaterializationHandler{
		ReadinessLookup: perUnitReadyLookup(map[string]bool{"ec2_instance_node_materialization:" + ec2Scope: true}),
	}
	h := AWSRelationshipMaterializationHandler{CrossScopeTargets: &stubAWSSiblingTargetLoader{}, ReadinessLookup: unreadyLookup}

	if h.siblingEC2InstanceNodesReady(cloudjoin.SiblingTargetScope{ScopeID: ec2Scope, ActiveGenerationID: "g1"}) {
		t.Fatal("siblingEC2InstanceNodesReady(found=true, ready=false) must be false")
	}

	ecsIntent := reducercontract.Intent{ScopeID: ecsScope, GenerationID: "g1"}
	if split, err := h.checkEC2InstanceReadiness(ecsIntent, []facts.Envelope{ecsTask}, []facts.Envelope{usesKMS}); split || err != nil {
		t.Fatalf("non-EC2 batch = (%v, %v), want (false, nil)", split, err)
	}
	if split, err := h.checkEC2InstanceReadiness(ecsIntent, []facts.Envelope{ecsTask}, []facts.Envelope{ecsRunsOnEC2}); !split || err != nil {
		t.Fatalf("split-slice cross-EC2 = (%v, %v), want (true, nil)", split, err)
	}
	if split, err := h.checkEC2InstanceReadiness(ecsIntent, []facts.Envelope{ecsTask, localEC2}, []facts.Envelope{ecsRunsOnEC2}); split || err == nil {
		t.Fatalf("split-slice with local EC2 = (%v, %v), want (false, err)", split, err)
	}
	if split, err := h.checkEC2InstanceReadiness(reducercontract.Intent{ScopeID: ec2Scope, GenerationID: "g1"}, nil, []facts.Envelope{ecsRunsOnEC2}); split || err == nil {
		t.Fatalf("ec2 slice unready = (%v, %v), want (false, err)", split, err)
	}
	noCross := AWSRelationshipMaterializationHandler{ReadinessLookup: unreadyLookup}
	if split, err := noCross.checkEC2InstanceReadiness(ecsIntent, []facts.Envelope{ecsTask}, []facts.Envelope{ecsRunsOnEC2}); split || err == nil {
		t.Fatalf("nil CrossScopeTargets = (%v, %v), want (false, err)", split, err)
	}
	if split, err := readyEC2.checkEC2InstanceReadiness(reducercontract.Intent{ScopeID: ec2Scope, GenerationID: "g1"}, nil, []facts.Envelope{ecsRunsOnEC2}); split || err != nil {
		t.Fatalf("ec2 slice ready = (%v, %v), want (false, nil)", split, err)
	}

	hInactive := AWSRelationshipMaterializationHandler{
		CrossScopeTargets: &stubAWSSiblingTargetLoader{snapshot: cloudjoin.SiblingTargetSnapshot{
			Scopes: []cloudjoin.SiblingTargetScope{{ScopeID: ec2Scope}, {ScopeID: kmsScope}},
		}},
		ReadinessLookup: unreadyLookup,
	}
	if _, pending, err := hInactive.loadSiblingTargetResources(context.Background(), ecsScope, []facts.Envelope{ecsTask}, []facts.Envelope{usesKMS}); err != nil || len(pending) != 0 {
		t.Fatalf("non-EC2 ecs batch pending = (%v, %v), want empty", pending, err)
	}
	if _, pending, err := hInactive.loadSiblingTargetResources(context.Background(), unslicedScope, []facts.Envelope{ecsTask}, []facts.Envelope{ecsRunsOnEC2}); err != nil || len(pending) != 0 {
		t.Fatalf("unsliced intent pending = (%v, %v), want empty", pending, err)
	}
	if _, pending, err := hInactive.loadSiblingTargetResources(context.Background(), ecsScope, []facts.Envelope{ecsTask, localEC2}, []facts.Envelope{ecsRunsOnEC2}); err != nil || len(pending) != 0 {
		t.Fatalf("local EC2 intent pending = (%v, %v), want empty", pending, err)
	}
	hUnslicedActive := AWSRelationshipMaterializationHandler{
		CrossScopeTargets: &stubAWSSiblingTargetLoader{snapshot: cloudjoin.SiblingTargetSnapshot{
			Scopes:    []cloudjoin.SiblingTargetScope{{ScopeID: unslicedScope, ActiveGenerationID: "g1", GenerationActive: true, NodesCommitted: true}},
			Resources: map[string][]facts.Envelope{unslicedScope: {localEC2}},
		}},
		ReadinessLookup: unreadyLookup,
	}
	if _, pending, err := hUnslicedActive.loadSiblingTargetResources(context.Background(), ecsScope, []facts.Envelope{ecsTask}, []facts.Envelope{ecsRunsOnEC2}); err != nil || !slices.Equal(pending, []string{unslicedScope}) {
		t.Fatalf("active unready unsliced EC2 pending = (%v, %v), want [%s]", pending, err, unslicedScope)
	}
	hUnslicedInactive := AWSRelationshipMaterializationHandler{
		CrossScopeTargets: &stubAWSSiblingTargetLoader{snapshot: cloudjoin.SiblingTargetSnapshot{
			Scopes: []cloudjoin.SiblingTargetScope{{ScopeID: unslicedScope}, {ScopeID: kmsScope}},
		}},
		ReadinessLookup: unreadyLookup,
	}
	if _, pending, err := hUnslicedInactive.loadSiblingTargetResources(context.Background(), ecsScope, []facts.Envelope{ecsTask}, []facts.Envelope{ecsRunsOnEC2}); err != nil || !slices.Equal(pending, []string{unslicedScope}) {
		t.Fatalf("inactive unsliced+kms pending = (%v, %v), want [%s]", pending, err, unslicedScope)
	}

	if got := readyEC2.pendingSiblingScopesForPoll(
		[]cloudjoin.SiblingTargetScope{{ScopeID: ec2Scope, ActiveGenerationID: "g1", GenerationActive: false, NodesCommitted: true}},
		[]string{ec2Scope},
	); !slices.Equal(got, []string{ec2Scope}) {
		t.Fatalf("inactive+NodesCommitted ec2 poll = %v, want [%s]", got, ec2Scope)
	}
	if got := h.pendingSiblingScopesForPoll(
		[]cloudjoin.SiblingTargetScope{
			{ScopeID: ec2Scope, ActiveGenerationID: "g1", GenerationActive: true, NodesCommitted: true},
			{ScopeID: kmsScope, ActiveGenerationID: "g1", GenerationActive: true, NodesCommitted: true},
		}, nil,
	); !slices.Equal(got, []string{ec2Scope}) {
		t.Fatalf("unready active ec2 + ready kms poll = %v, want [%s]", got, ec2Scope)
	}
	if got := readyEC2.pendingSiblingScopesForPoll(
		[]cloudjoin.SiblingTargetScope{{ScopeID: ec2Scope, ActiveGenerationID: "g1", GenerationActive: true, NodesCommitted: true}},
		[]string{ec2Scope},
	); len(got) != 0 {
		t.Fatalf("ready ec2 poll = %v, want empty", got)
	}
	if got := h.pendingSiblingScopesForPoll(nil, []string{"non-aws-scope", kmsScope, unslicedScope, ec2Scope}); !slices.Equal(got, []string{unslicedScope, ec2Scope}) {
		t.Fatalf("missing waited scopes poll = %v, want [%s %s]", got, unslicedScope, ec2Scope)
	}
}
