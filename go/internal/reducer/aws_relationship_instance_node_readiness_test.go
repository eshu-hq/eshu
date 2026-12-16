// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/collector/awscloud/catalog"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/gpphase"
)

// DomainAWSRelationshipMaterialization gates on the canonical-nodes phase
// published under its own entity key, aws_resource_materialization:<scope>.
// That covers the TARGET of ec2_instance_uses_ami (the AMI, an ordinary
// aws_resource) and misses the SOURCE.
//
// The EC2 instance is deliberately excluded from generic resource
// materialization (aws_resource_materialization.go:272, #5448) and is created by
// the independent DomainEC2InstanceNodeMaterialization under
// ec2_instance_node_materialization:<scope>. Nothing makes the relationship wait
// for it. When relationship work runs first the edge writer's source MATCH finds
// nothing, writes nothing, returns no error, and the work item SUCCEEDS. The
// later instance-node commit never reopens it, so the edge is lost for the
// generation.
//
// That is #5717's CI failure exactly: both endpoint nodes present at assert
// time, no edge of that type anywhere, stable on retry, every work item
// succeeded, and the outcome flipping with reducer scheduling between CI and a
// developer machine.
//
// The gate cannot live in the SQL claim requirements. Those are keyed by domain,
// and this domain serves every AWS relationship type; a blanket requirement on
// ec2_instance_node_materialization: would make the readiness gate
// (NOT EXISTS(requirement AND NOT EXISTS(phase))) hold every AWS relationship
// forever in any scope with no EC2 instances, because that phase never
// publishes there. The check therefore has to be conditional on the batch, which
// only the Go handler can see -- the same defense-in-depth position
// ec2instance.EC2InstanceIdentityNodesNotReadyFailureClass documents.

// ec2AMIRelationshipEnvelope builds the relationship fact whose source endpoint
// is an EC2 instance node.
func ec2AMIRelationshipEnvelope() facts.Envelope {
	return awsRelationshipEnvelope(map[string]any{
		"account_id":         "111122223333",
		"region":             "us-east-1",
		"relationship_type":  "ec2_instance_uses_ami",
		"source_resource_id": "i-0000000000000001",
		"target_resource_id": "ami-000000000000000a",
		"target_type":        "aws_ec2_ami",
	})
}

// perUnitReadyLookup answers readiness per acceptance unit, so a test can commit
// one node phase and withhold the other. readyLookup cannot express that: it
// returns the same answer for every key.
func perUnitReadyLookup(readyUnits map[string]bool) gpphase.ReadinessLookup {
	return func(key gpphase.PhaseKey, _ gpphase.Phase) (bool, bool) {
		ready, found := readyUnits[key.AcceptanceUnitID]
		return ready, found
	}
}

// The gate itself. With an ec2_instance_uses_ami fact in the batch and the
// instance-node phase uncommitted, the handler must defer instead of writing a
// sourceless edge and reporting success.
func TestAWSRelationshipDefersWhenTheEC2InstanceNodePhaseHasNotCommitted(t *testing.T) {
	t.Parallel()

	handler := AWSRelationshipMaterializationHandler{
		FactLoader: &stubFactLoader{envelopes: []facts.Envelope{ec2AMIRelationshipEnvelope()}},
		EdgeWriter: &recordingCloudResourceEdgeWriter{},
		ReadinessLookup: perUnitReadyLookup(map[string]bool{
			"aws_resource_materialization:scope-1": true,
			// ec2_instance_node_materialization:scope-1 deliberately absent.
		}),
	}

	_, err := handler.Handle(context.Background(), awsRelationshipIntent())
	if err == nil {
		t.Fatal("handler succeeded while the EC2 instance node phase was uncommitted; the edge would be silently lost")
	}

	var notReady interface{ Retryable() bool }
	if !errors.As(err, &notReady) || !notReady.Retryable() {
		t.Fatalf("error is not retryable, so the queue will not re-run it: %v", err)
	}

	var classed interface{ FailureClass() string }
	if !errors.As(err, &classed) {
		t.Fatalf("error carries no failure class, so the queue cannot exempt it from the retry budget: %v", err)
	}
	if classed.FailureClass() != AWSRelationshipEC2InstanceNodesNotReadyFailureClass {
		t.Errorf("FailureClass() = %q, want %q", classed.FailureClass(), AWSRelationshipEC2InstanceNodesNotReadyFailureClass)
	}
}

// Once the instance-node phase commits, the same batch must proceed. A gate that
// never opens is just a different way to lose the edge.
func TestAWSRelationshipProceedsOnceTheEC2InstanceNodePhaseCommits(t *testing.T) {
	t.Parallel()

	handler := AWSRelationshipMaterializationHandler{
		FactLoader: &stubFactLoader{envelopes: []facts.Envelope{ec2AMIRelationshipEnvelope()}},
		EdgeWriter: &recordingCloudResourceEdgeWriter{},
		ReadinessLookup: perUnitReadyLookup(map[string]bool{
			"aws_resource_materialization:scope-1":      true,
			"ec2_instance_node_materialization:scope-1": true,
		}),
	}

	if _, err := handler.Handle(context.Background(), awsRelationshipIntent()); err != nil {
		t.Fatalf("handler deferred with both phases committed: %v", err)
	}
}

// The stall guard, and the reason this check is in Go rather than in the SQL
// claim requirements. A scope with no EC2 instances never publishes
// ec2_instance_node_materialization:<scope>. A batch carrying no
// ec2_instance_uses_ami fact must not wait for it, or every AWS relationship in
// every non-EC2 scope deadlocks.
func TestAWSRelationshipDoesNotWaitForInstanceNodesWhenNoAMIEdgeIsPresent(t *testing.T) {
	t.Parallel()

	unrelated := awsRelationshipEnvelope(map[string]any{
		"account_id":         "111122223333",
		"region":             "us-east-1",
		"relationship_type":  "USES_KMS_KEY",
		"source_resource_id": "arn:aws:lambda:us-east-1:111122223333:function:fn",
		"source_arn":         "arn:aws:lambda:us-east-1:111122223333:function:fn",
		"target_resource_id": "arn:aws:kms:us-east-1:111122223333:key/abc",
		"target_arn":         "arn:aws:kms:us-east-1:111122223333:key/abc",
		"target_type":        "aws_kms_key",
	})

	handler := AWSRelationshipMaterializationHandler{
		FactLoader: &stubFactLoader{envelopes: []facts.Envelope{unrelated}},
		EdgeWriter: &recordingCloudResourceEdgeWriter{},
		ReadinessLookup: perUnitReadyLookup(map[string]bool{
			"aws_resource_materialization:scope-1": true,
			// No instance-node phase, as in any scope without EC2 instances.
		}),
	}

	if _, err := handler.Handle(context.Background(), awsRelationshipIntent()); err != nil {
		t.Fatalf("a non-EC2 relationship batch waited on the EC2 instance node phase: %v", err)
	}
}

// The doc comment on relationshipTypeEC2InstanceUsesAMI cites this test by name
// as the thing keeping the duplicated constant honest, so it has to exist and it
// has to actually compare the two values. A drift here does not fail loudly: the
// gate simply stops recognising the AMI edge and #5717's silent edge loss
// returns with every other test still green.
func TestAWSRelationshipInstanceNodeGateMatchesTheCollectorConstant(t *testing.T) {
	t.Parallel()

	if relationshipTypeEC2InstanceUsesAMI != catalog.RelationshipEC2InstanceUsesAMI {
		t.Fatalf(
			"reducer copy %q has drifted from catalog.RelationshipEC2InstanceUsesAMI %q; the readiness gate would stop firing silently",
			relationshipTypeEC2InstanceUsesAMI,
			catalog.RelationshipEC2InstanceUsesAMI,
		)
	}
	if relationshipTypeEC2InstanceUsesLaunchTemplate != catalog.RelationshipEC2InstanceUsesLaunchTemplate {
		t.Fatalf(
			"reducer copy %q has drifted from catalog.RelationshipEC2InstanceUsesLaunchTemplate %q; the readiness gate would stop firing silently",
			relationshipTypeEC2InstanceUsesLaunchTemplate,
			catalog.RelationshipEC2InstanceUsesLaunchTemplate,
		)
	}
}

func TestAWSRelationshipLaunchTemplateEdgeRequiresEC2InstanceNodePhase(t *testing.T) {
	t.Parallel()

	ltRel := awsRelationshipEnvelope(map[string]any{
		"account_id":         "111122223333",
		"region":             "us-east-1",
		"relationship_type":  catalog.RelationshipEC2InstanceUsesLaunchTemplate,
		"source_resource_id": "i-0000000000000001",
		"target_resource_id": "lt-0123456789abcdef0",
		"target_type":        "aws_ec2_launch_template",
	})
	if !batchNeedsEC2InstanceNodes(nil, []facts.Envelope{ltRel}) {
		t.Fatal("ec2_instance_uses_launch_template must require EC2 instance node readiness")
	}
}

// TestAWSRelationshipLaunchTemplateReadinessGateContention proves concurrent
// workers contending on duplicate ec2_instance_uses_launch_template deliveries
// defer cleanly before DomainEC2InstanceNodeMaterialization commits and
// converge idempotently with zero stalls or data races once the phase commits.
func TestAWSRelationshipLaunchTemplateReadinessGateContention(t *testing.T) {
	t.Parallel()

	const (
		accountID = "123456789012"
		region    = "us-east-1"
		scopeID   = "aws:123456789012:us-east-1:ec2"
		genID     = "gen-lt-contention"
		workers   = 16
	)
	ec2ARN := "arn:aws:ec2:us-east-1:123456789012:instance/i-0abc1234def567890"
	ltARN := "arn:aws:ec2:us-east-1:123456789012:launch-template/lt-0123456789abcdef0"
	envelopes := []facts.Envelope{
		awsResourceEnvelope(map[string]any{
			"account_id": accountID, "region": region, "resource_type": "aws_ec2_instance",
			"resource_id": "i-0abc1234def567890", "arn": ec2ARN, "name": "i-0abc1234def567890",
			"attributes": map[string]any{
				"ami_id": "ami-0123456789abcdef0", "display_name": "asg-web-01",
				"launch_template_id": "lt-0123456789abcdef0", "autoscaling_group_name": "asg-web",
			},
		}),
		awsResourceEnvelope(map[string]any{
			"account_id": accountID, "region": region, "resource_type": "aws_ec2_launch_template",
			"resource_id": "lt-0123456789abcdef0", "arn": ltARN, "name": "lt-web",
		}),
		// Duplicate collector-emitted ID-keyed launch-template relationships (empty TargetARN, PR #125 shape).
		awsRelationshipEnvelope(map[string]any{
			"account_id": accountID, "region": region,
			"relationship_type":  catalog.RelationshipEC2InstanceUsesLaunchTemplate,
			"source_resource_id": "i-0abc1234def567890", "source_arn": ec2ARN,
			"target_resource_id": "lt-0123456789abcdef0", "target_type": "aws_ec2_launch_template",
		}),
		awsRelationshipEnvelope(map[string]any{
			"account_id": accountID, "region": region,
			"relationship_type":  catalog.RelationshipEC2InstanceUsesLaunchTemplate,
			"source_resource_id": "i-0abc1234def567890", "source_arn": ec2ARN,
			"target_resource_id": "lt-0123456789abcdef0", "target_type": "aws_ec2_launch_template",
		}),
	}

	var ec2Ready atomic.Bool
	writer := &concurrentRecordingCloudResourceEdgeWriter{}
	handler := AWSRelationshipMaterializationHandler{
		FactLoader: concurrentStubFactLoader{envelopes: envelopes},
		EdgeWriter: writer,
		ReadinessLookup: func(key gpphase.PhaseKey, _ gpphase.Phase) (bool, bool) {
			if key.AcceptanceUnitID == "aws_resource_materialization:"+scopeID {
				return true, true
			}
			if key.AcceptanceUnitID == "ec2_instance_node_materialization:"+scopeID {
				return ec2Ready.Load(), ec2Ready.Load()
			}
			return false, false
		},
	}
	intent := reducercontract.Intent{
		IntentID: "intent-lt-contention", ScopeID: scopeID, GenerationID: genID,
		Domain: DomainAWSRelationshipMaterialization, EntityKeys: []string{"aws_resource_materialization:" + scopeID},
	}

	// Phase 1: all contending workers must defer with non-counting EC2 readiness error and write 0 edges.
	var wg sync.WaitGroup
	var deferredCount atomic.Int32
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := handler.Handle(context.Background(), intent)
			var classErr interface{ FailureClass() string }
			if !errors.As(err, &classErr) || classErr.FailureClass() != AWSRelationshipEC2InstanceNodesNotReadyFailureClass {
				t.Errorf("uncommitted phase error = %v, want %s", err, AWSRelationshipEC2InstanceNodesNotReadyFailureClass)
				return
			}
			deferredCount.Add(1)
		}()
	}
	wg.Wait()
	if got := deferredCount.Load(); got != workers {
		t.Fatalf("deferred workers = %d, want %d", got, workers)
	}
	if writer.writeCount() != 0 {
		t.Fatalf("edges written before EC2 phase commit = %d, want 0", writer.writeCount())
	}

	// Phase 2: commit EC2 node phase while concurrent retries contend; every worker converges on 1 deduplicated edge.
	ec2Ready.Store(true)
	wantSrc := cloudjoin.CloudResourceUID(accountID, region, "aws_ec2_instance", "i-0abc1234def567890")
	wantDst := cloudjoin.CloudResourceUID(accountID, region, "aws_ec2_launch_template", "lt-0123456789abcdef0")
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := handler.Handle(context.Background(), intent)
			if err != nil {
				t.Errorf("committed phase error = %v", err)
				return
			}
			if res.CanonicalWrites != 1 {
				t.Errorf("CanonicalWrites = %d, want 1 deduplicated edge", res.CanonicalWrites)
			}
		}()
	}
	wg.Wait()

	rows := writer.lastRows()
	if len(rows) != 1 || rows[0]["source_uid"] != wantSrc || rows[0]["target_uid"] != wantDst ||
		rows[0]["relationship_type"] != catalog.RelationshipEC2InstanceUsesLaunchTemplate {
		t.Fatalf("converged edge rows = %#v, want single %s (%s -> %s)", rows, catalog.RelationshipEC2InstanceUsesLaunchTemplate, wantSrc, wantDst)
	}
}

type concurrentStubFactLoader struct {
	envelopes []facts.Envelope
}

func (f concurrentStubFactLoader) ListFacts(_ context.Context, _, _ string) ([]facts.Envelope, error) {
	out := make([]facts.Envelope, len(f.envelopes))
	copy(out, f.envelopes)
	return out, nil
}

type concurrentRecordingCloudResourceEdgeWriter struct {
	mu     sync.Mutex
	writes int
	last   []map[string]any
}

func (w *concurrentRecordingCloudResourceEdgeWriter) WriteCloudResourceEdges(_ context.Context, rows []map[string]any, _, _, _ string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.writes++
	w.last = rows
	return nil
}

func (w *concurrentRecordingCloudResourceEdgeWriter) RetractCloudResourceEdges(_ context.Context, _ []string, _, _ string) error {
	return nil
}

func (w *concurrentRecordingCloudResourceEdgeWriter) RetractCloudResourceEdgesByUIDs(_ context.Context, _, _ []string, _ string) error {
	return nil
}

func (w *concurrentRecordingCloudResourceEdgeWriter) writeCount() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.writes
}

func (w *concurrentRecordingCloudResourceEdgeWriter) lastRows() []map[string]any {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.last
}

// alarmObservesEC2RelationshipEnvelope builds the relationship fact the
// observability_coverage leaf drives (#6228): a CloudWatch alarm observing an
// EC2 instance by ARN dimension. The generic AWS relationship projection turns
// this into an AWS_cloudwatch_alarm_observes_metric edge whose TARGET is an
// EC2 instance node -- the same lost-edge shape batchNeedsEC2InstanceNodes
// already covers for the ec2_instance_uses_ami SOURCE, but keyed on verb
// rather than endpoint identity, so this batch slips the EC2 gate and races
// the instance-node commit (determinism N=2 and kill-vs-baseline digests
// diverge on exactly this edge while every exact-set assert stays green).
func alarmObservesEC2RelationshipEnvelope() facts.Envelope {
	return awsRelationshipEnvelope(map[string]any{
		"account_id":         "123456789012",
		"region":             "us-east-1",
		"relationship_type":  "cloudwatch_alarm_observes_metric",
		"source_resource_id": "arn:aws:cloudwatch:us-east-1:123456789012:alarm:orders-cpu-high",
		"source_arn":         "arn:aws:cloudwatch:us-east-1:123456789012:alarm:orders-cpu-high",
		"target_resource_id": "arn:aws:ec2:us-east-1:123456789012:instance/i-0abc123def4567890",
		"target_arn":         "arn:aws:ec2:us-east-1:123456789012:instance/i-0abc123def4567890",
		"target_type":        "unknown",
	})
}

// liveEC2InstanceResourceEnvelope is the in-scope EC2 inventory evidence the
// extended gate requires before waiting: a non-tombstoned aws_ec2_instance
// aws_resource fact. The real EC2 scanner co-emits this identity fact with
// the ec2_instance_posture fact from the same DescribeInstances pass, so its
// presence means the EC2 phase will publish; a bare EC2 ARN reference with no
// such fact (an alarm naming a terminated or never-scanned instance) means no
// EC2 work exists and waiting would stall the batch forever.
func liveEC2InstanceResourceEnvelope() facts.Envelope {
	return awsResourceEnvelope(map[string]any{
		"account_id":    "123456789012",
		"region":        "us-east-1",
		"resource_type": "aws_ec2_instance",
		"resource_id":   "i-0abc123def4567890",
		"arn":           "arn:aws:ec2:us-east-1:123456789012:instance/i-0abc123def4567890",
	})
}

// alarmResourceEnvelope is the observability object node the alarm endpoint
// resolves against, so the convergence test below writes a real row instead
// of counting the alarm source as unresolved.
func alarmResourceEnvelope() facts.Envelope {
	return awsResourceEnvelope(map[string]any{
		"account_id":    "123456789012",
		"region":        "us-east-1",
		"resource_type": "aws_cloudwatch_alarm",
		"resource_id":   "arn:aws:cloudwatch:us-east-1:123456789012:alarm:orders-cpu-high",
		"arn":           "arn:aws:cloudwatch:us-east-1:123456789012:alarm:orders-cpu-high",
		"name":          "orders-cpu-high",
	})
}

// ghostEC2RelationshipEnvelope names an EC2 instance that was never scanned:
// the ARN matches the instance shape but no EC2 inventory fact exists in the
// scope, so no EC2 phase will ever publish. The gate must not wait for it.
func ghostEC2RelationshipEnvelope() facts.Envelope {
	return awsRelationshipEnvelope(map[string]any{
		"account_id":         "123456789012",
		"region":             "us-east-1",
		"relationship_type":  "cloudwatch_alarm_observes_metric",
		"source_resource_id": "arn:aws:cloudwatch:us-east-1:123456789012:alarm:orders-ghost-target",
		"source_arn":         "arn:aws:cloudwatch:us-east-1:123456789012:alarm:orders-ghost-target",
		"target_resource_id": "arn:aws:ec2:us-east-1:123456789012:instance/i-ghost00000000000000",
		"target_arn":         "arn:aws:ec2:us-east-1:123456789012:instance/i-ghost00000000000000",
		"target_type":        "unknown",
	})
}

// The #6228 regression: an alarm-observes-EC2 batch with live EC2 inventory
// in scope must defer while the instance-node phase is uncommitted, exactly
// like the uses_ami batch. Before the gate extension the handler succeeded
// immediately and the edge writer's target MATCH raced the EC2 node commit.
func TestAWSRelationshipDefersAlarmObservingEC2UntilInstanceNodesCommit(t *testing.T) {
	t.Parallel()

	handler := AWSRelationshipMaterializationHandler{
		FactLoader: &stubFactLoader{envelopes: []facts.Envelope{
			liveEC2InstanceResourceEnvelope(),
			alarmObservesEC2RelationshipEnvelope(),
		}},
		EdgeWriter: &recordingCloudResourceEdgeWriter{},
		ReadinessLookup: perUnitReadyLookup(map[string]bool{
			"aws_resource_materialization:scope-1": true,
			// ec2_instance_node_materialization:scope-1 deliberately absent.
		}),
	}

	_, err := handler.Handle(context.Background(), awsRelationshipIntent())
	if err == nil {
		t.Fatal("handler succeeded while the EC2 instance node phase was uncommitted; the alarm-observes-EC2 edge races the node commit")
	}

	var notReady interface{ Retryable() bool }
	if !errors.As(err, &notReady) || !notReady.Retryable() {
		t.Fatalf("error is not retryable, so the queue will not re-run it: %v", err)
	}

	var classed interface{ FailureClass() string }
	if !errors.As(err, &classed) {
		t.Fatalf("error carries no failure class, so the queue cannot exempt it from the retry budget: %v", err)
	}
	if classed.FailureClass() != AWSRelationshipEC2InstanceNodesNotReadyFailureClass {
		t.Errorf("FailureClass() = %q, want %q", classed.FailureClass(), AWSRelationshipEC2InstanceNodesNotReadyFailureClass)
	}
}

// The stall guard for the extended gate: an EC2-ARN reference with no EC2
// inventory in scope must NOT wait, because no EC2 phase will ever publish.
// This batch shape (ghost target) ships in the observability_coverage leaf
// itself, so the guard is load-bearing, not hypothetical.
func TestAWSRelationshipDoesNotWaitForInstanceNodesForGhostEC2Reference(t *testing.T) {
	t.Parallel()

	handler := AWSRelationshipMaterializationHandler{
		FactLoader: &stubFactLoader{envelopes: []facts.Envelope{
			ghostEC2RelationshipEnvelope(),
		}},
		EdgeWriter: &recordingCloudResourceEdgeWriter{},
		ReadinessLookup: perUnitReadyLookup(map[string]bool{
			"aws_resource_materialization:scope-1": true,
			// No instance-node phase, as in any scope without EC2 instances.
		}),
	}

	if _, err := handler.Handle(context.Background(), awsRelationshipIntent()); err != nil {
		t.Fatalf("a ghost EC2 reference with no EC2 inventory waited on the EC2 instance node phase: %v", err)
	}
}

// Convergence: with both phases committed the alarm-observes-EC2 batch must
// proceed and materialize its edge. A gate that never opens is just a
// different way to lose the edge.
func TestAWSRelationshipWritesAlarmObservingEC2OnceBothPhasesCommit(t *testing.T) {
	t.Parallel()

	writer := &recordingCloudResourceEdgeWriter{}
	handler := AWSRelationshipMaterializationHandler{
		FactLoader: &stubFactLoader{envelopes: []facts.Envelope{
			liveEC2InstanceResourceEnvelope(),
			alarmResourceEnvelope(),
			alarmObservesEC2RelationshipEnvelope(),
		}},
		EdgeWriter: writer,
		ReadinessLookup: perUnitReadyLookup(map[string]bool{
			"aws_resource_materialization:scope-1":      true,
			"ec2_instance_node_materialization:scope-1": true,
		}),
	}

	if _, err := handler.Handle(context.Background(), awsRelationshipIntent()); err != nil {
		t.Fatalf("handler deferred with both phases committed: %v", err)
	}
	if writer.writeCalls != 1 {
		t.Fatalf("writeCalls = %d, want 1: the alarm-observes-EC2 edge never materialized", writer.writeCalls)
	}
	if len(writer.writtenRows) != 1 {
		t.Fatalf("writtenRows = %d, want 1", len(writer.writtenRows))
	}
	if writer.writtenRows[0]["relationship_type"] != "cloudwatch_alarm_observes_metric" {
		t.Errorf("relationship_type = %v, want cloudwatch_alarm_observes_metric", writer.writtenRows[0]["relationship_type"])
	}
}

// alarmObservesLambdaRelationshipEnvelope is the precision control: the same
// verb as the #6228 batch, but neither endpoint names an instance node. Live
// EC2 inventory elsewhere in the scope must not hold this batch: the gate is
// endpoint-specific, not scope-wide.
func alarmObservesLambdaRelationshipEnvelope() facts.Envelope {
	return awsRelationshipEnvelope(map[string]any{
		"account_id":         "123456789012",
		"region":             "us-east-1",
		"relationship_type":  "cloudwatch_alarm_observes_metric",
		"source_resource_id": "arn:aws:cloudwatch:us-east-1:123456789012:alarm:checkout-rollup",
		"source_arn":         "arn:aws:cloudwatch:us-east-1:123456789012:alarm:checkout-rollup",
		"target_resource_id": "arn:aws:lambda:us-east-1:123456789012:function:orders-api",
		"target_arn":         "arn:aws:lambda:us-east-1:123456789012:function:orders-api",
		"target_type":        "unknown",
	})
}

// alarmObservesEC2ByBareIDRelationshipEnvelope carries the instance identity
// as a bare id rather than an ARN, the shape real dimension values take when
// the collector reports InstanceId without the ARN.
func alarmObservesEC2ByBareIDRelationshipEnvelope() facts.Envelope {
	return awsRelationshipEnvelope(map[string]any{
		"account_id":         "123456789012",
		"region":             "us-east-1",
		"relationship_type":  "cloudwatch_alarm_observes_metric",
		"source_resource_id": "arn:aws:cloudwatch:us-east-1:123456789012:alarm:orders-cpu-high",
		"source_arn":         "arn:aws:cloudwatch:us-east-1:123456789012:alarm:orders-cpu-high",
		"target_resource_id": "i-0abc123def4567890",
		"target_type":        "unknown",
	})
}

func TestBatchNeedsEC2InstanceNodesForAlarmObservingEC2WithInventory(t *testing.T) {
	t.Parallel()
	if !batchNeedsEC2InstanceNodes(
		[]facts.Envelope{liveEC2InstanceResourceEnvelope()},
		[]facts.Envelope{alarmObservesEC2RelationshipEnvelope()},
	) {
		t.Fatal("alarm-observes-EC2 batch with live EC2 inventory does not wait on the instance-node phase; the edge races the node commit")
	}
}

func TestBatchKeepsVerbTriggerWithoutInventory(t *testing.T) {
	t.Parallel()
	if !batchNeedsEC2InstanceNodes(nil, []facts.Envelope{ec2AMIRelationshipEnvelope()}) {
		t.Fatal("ec2_instance_uses_ami batch stopped waiting on the instance-node phase")
	}
}

func TestBatchIgnoresEC2EndpointWithoutInventory(t *testing.T) {
	t.Parallel()
	if batchNeedsEC2InstanceNodes(nil, []facts.Envelope{alarmObservesEC2RelationshipEnvelope()}) {
		t.Fatal("EC2 endpoint with no EC2 inventory waits on a phase that never publishes; ghost-only scopes would deadlock")
	}
}

func TestBatchIgnoresNonEC2EndpointsDespiteInventory(t *testing.T) {
	t.Parallel()
	if batchNeedsEC2InstanceNodes(
		[]facts.Envelope{liveEC2InstanceResourceEnvelope()},
		[]facts.Envelope{alarmObservesLambdaRelationshipEnvelope()},
	) {
		t.Fatal("non-EC2 batch waits on the instance-node phase; the gate must be endpoint-specific, not scope-wide")
	}
}

func TestBatchIgnoresTombstonedEC2Inventory(t *testing.T) {
	t.Parallel()
	reaped := liveEC2InstanceResourceEnvelope()
	reaped.IsTombstone = true
	if batchNeedsEC2InstanceNodes(
		[]facts.Envelope{reaped},
		[]facts.Envelope{alarmObservesEC2RelationshipEnvelope()},
	) {
		t.Fatal("tombstoned-only EC2 inventory waits on a phase no posture fact will publish; reaped scopes would deadlock")
	}
}

func TestBatchDetectsBareInstanceIDEndpoint(t *testing.T) {
	t.Parallel()
	if !batchNeedsEC2InstanceNodes(
		[]facts.Envelope{liveEC2InstanceResourceEnvelope()},
		[]facts.Envelope{alarmObservesEC2ByBareIDRelationshipEnvelope()},
	) {
		t.Fatal("bare instance-id endpoint with live EC2 inventory does not wait on the instance-node phase; the edge races the node commit")
	}
}

func TestBatchIgnoresELBv2AndASGEC2TargetsWithoutLiveInventory(t *testing.T) {
	t.Parallel()

	elbv2Targets := awsRelationshipEnvelope(map[string]any{
		"account_id":         "123456789012",
		"region":             "us-east-1",
		"relationship_type":  "elbv2_target_group_targets_instance",
		"source_resource_id": "arn:aws:elasticloadbalancing:us-east-1:123456789012:targetgroup/tg/1",
		"source_arn":         "arn:aws:elasticloadbalancing:us-east-1:123456789012:targetgroup/tg/1",
		"target_resource_id": "i-0abc123def4567890",
		"target_arn":         "arn:aws:ec2:us-east-1:123456789012:instance/i-0abc123def4567890",
		"target_type":        "aws_ec2_instance",
	})
	asgContains := awsRelationshipEnvelope(map[string]any{
		"account_id":         "123456789012",
		"region":             "us-east-1",
		"relationship_type":  "autoscaling_group_contains_instance",
		"source_resource_id": "arn:aws:autoscaling:us-east-1:123456789012:autoScalingGroup:1:autoScalingGroupName/web",
		"source_arn":         "arn:aws:autoscaling:us-east-1:123456789012:autoScalingGroup:1:autoScalingGroupName/web",
		"target_resource_id": "i-0abc123def4567890",
		"target_arn":         "arn:aws:ec2:us-east-1:123456789012:instance/i-0abc123def4567890",
		"target_type":        "aws_ec2_instance",
	})

	for _, rel := range []facts.Envelope{elbv2Targets, asgContains} {
		if batchNeedsEC2InstanceNodes(nil, []facts.Envelope{rel}) {
			t.Fatalf("split-slice or ghost EC2 target %v must not require local ec2_instance_node_materialization without live EC2 inventory", rel.Payload["relationship_type"])
		}
		reaped := liveEC2InstanceResourceEnvelope()
		reaped.IsTombstone = true
		if batchNeedsEC2InstanceNodes([]facts.Envelope{reaped}, []facts.Envelope{rel}) {
			t.Fatalf("tombstoned EC2 inventory with %v must not require ec2_instance_node_materialization", rel.Payload["relationship_type"])
		}
		if !batchNeedsEC2InstanceNodes([]facts.Envelope{liveEC2InstanceResourceEnvelope()}, []facts.Envelope{rel}) {
			t.Fatalf("live local EC2 inventory with %v must still wait on ec2_instance_node_materialization", rel.Payload["relationship_type"])
		}
	}
}

func TestBatchNeedsEC2InstanceNodesForECSTaskRunsOnEC2(t *testing.T) {
	t.Parallel()

	ecsRunsOnEC2 := awsRelationshipEnvelope(map[string]any{
		"account_id":         "123456789012",
		"region":             "us-east-1",
		"relationship_type":  "ecs_task_runs_on_ec2_instance",
		"source_resource_id": "arn:aws:ecs:us-east-1:123456789012:task/prod/t1",
		"source_arn":         "arn:aws:ecs:us-east-1:123456789012:task/prod/t1",
		"target_resource_id": "i-0abc123def4567890",
		"target_type":        "aws_ec2_instance",
	})
	if !batchNeedsEC2InstanceNodes(nil, []facts.Envelope{ecsRunsOnEC2}) {
		t.Fatal("ecs_task_runs_on_ec2_instance targeting aws_ec2_instance must require EC2 instance node readiness")
	}

	ecsNonEC2 := awsRelationshipEnvelope(map[string]any{
		"account_id":         "123456789012",
		"region":             "us-east-1",
		"relationship_type":  "ecs_task_runs_on_ec2_instance",
		"source_resource_id": "arn:aws:ecs:us-east-1:123456789012:task/prod/t1",
		"target_resource_id": "other-target",
		"target_type":        "aws_ecs_cluster",
	})
	if batchNeedsEC2InstanceNodes(nil, []facts.Envelope{ecsNonEC2}) {
		t.Fatal("ecs_task_runs_on_ec2_instance targeting non-aws_ec2_instance must not trigger EC2 readiness gate")
	}

	// Verify split-slice :ecs scope delegates EC2 readiness to sibling :ec2 scope
	// via loadSiblingTargetResources without deadlocking on local :ecs phase.
	const (
		ecsScope = "aws:123456789012:us-east-1:ecs"
		ec2Scope = "aws:123456789012:us-east-1:ec2"
	)
	ecsIntent := reducercontract.Intent{
		IntentID:     "i-ecs-split",
		Domain:       DomainAWSRelationshipMaterialization,
		ScopeID:      ecsScope,
		GenerationID: "gen-ecs-1",
	}
	stubSiblings := stubSiblingTargetLoader{
		snapshot: cloudjoin.SiblingTargetSnapshot{
			Scopes: []cloudjoin.SiblingTargetScope{
				{ScopeID: ec2Scope, ActiveGenerationID: "gen-ec2-1", GenerationActive: true, NodesCommitted: true},
			},
			Resources: map[string][]facts.Envelope{
				ec2Scope: {liveEC2InstanceResourceEnvelope()},
			},
		},
	}
	uncommittedHandler := AWSRelationshipMaterializationHandler{
		CrossScopeTargets: stubSiblings,
		ReadinessLookup: perUnitReadyLookup(map[string]bool{
			"aws_resource_materialization:" + ecsScope: true,
			// ec2_instance_node_materialization:aws:123456789012:us-east-1:ec2 not ready yet!
		}),
	}
	ecsTaskRes := awsResourceEnvelope(map[string]any{
		"account_id":    "123456789012",
		"region":        "us-east-1",
		"resource_type": "aws_ecs_task",
		"resource_id":   "arn:aws:ecs:us-east-1:123456789012:task/prod/t1",
		"arn":           "arn:aws:ecs:us-east-1:123456789012:task/prod/t1",
	})
	ecsTaskRes.ScopeID = ecsScope
	ecsRunsOnEC2.ScopeID = ecsScope
	if uncommittedHandler.ec2InstanceNodesReady(ecsIntent) {
		t.Fatal("ec2InstanceNodesReady must fail closed for local :ecs instead of blindly returning true without verifying sibling EC2 readiness")
	}
	if (&AWSRelationshipMaterializationHandler{
		ReadinessLookup: perUnitReadyLookup(map[string]bool{
			"ec2_instance_node_materialization:" + ecsScope: false, // found=true, ready=false!
		}),
	}).ec2InstanceNodesReady(ecsIntent) {
		t.Fatal("found=true, ready=false without CrossScopeTargets must not report ready")
	}
	if uncommittedHandler.ec2InstanceNodesReady(reducercontract.Intent{ScopeID: "aws:123456789012:us-east-1", GenerationID: "g1"}) {
		t.Fatal("unsliced AWS scope (slice == \"\") must still require local ec2_instance_node_materialization")
	}
	if uncommittedHandler.ec2InstanceNodesReady(reducercontract.Intent{ScopeID: ec2Scope, GenerationID: "g1"}) {
		t.Fatal("ec2 slice itself must still require local ec2_instance_node_materialization")
	}
	if uncommittedHandler.ec2InstanceNodesReady(reducercontract.Intent{ScopeID: "non-aws-scope", GenerationID: "g1"}) {
		t.Fatal("non-AWS scope must still require local ec2_instance_node_materialization")
	}

	// Verify siblingEC2InstanceNodesReady edge cases: nil lookup -> true; empty generation -> false.
	if !(&AWSRelationshipMaterializationHandler{}).siblingEC2InstanceNodesReady(cloudjoin.SiblingTargetScope{ScopeID: ec2Scope, ActiveGenerationID: "gen-ec2-1"}) {
		t.Fatal("nil ReadinessLookup must keep siblingEC2InstanceNodesReady open")
	}
	if uncommittedHandler.siblingEC2InstanceNodesReady(cloudjoin.SiblingTargetScope{ScopeID: ec2Scope, ActiveGenerationID: ""}) {
		t.Fatal("empty ActiveGenerationID must fail closed in siblingEC2InstanceNodesReady")
	}

	sibRes, pending, err := uncommittedHandler.loadSiblingTargetResources(context.Background(), ecsScope, []facts.Envelope{ecsTaskRes}, []facts.Envelope{ecsRunsOnEC2})
	if err != nil {
		t.Fatalf("loadSiblingTargetResources() error = %v", err)
	}
	if len(sibRes) != 0 || len(pending) != 1 || pending[0] != ec2Scope {
		t.Fatalf("expected sibling :ec2 to be marked pending when ec2_instance_node_materialization is uncommitted; got sibRes=%d pending=%v", len(sibRes), pending)
	}

	// Sibling :ec2 slice with empty resource list still defers if uncommitted; sibling :kms slice without EC2 is immediately ready;
	// unsliced sibling with live EC2 resource also defers if uncommitted.
	const (
		kmsScope      = "aws:123456789012:us-east-1:kms"
		unslicedScope = "aws:123456789012:us-east-1"
	)
	mixedHandler := AWSRelationshipMaterializationHandler{
		CrossScopeTargets: stubSiblingTargetLoader{
			snapshot: cloudjoin.SiblingTargetSnapshot{
				Scopes: []cloudjoin.SiblingTargetScope{
					{ScopeID: ec2Scope, ActiveGenerationID: "gen-ec2-1", GenerationActive: true, NodesCommitted: true},
					{ScopeID: kmsScope, ActiveGenerationID: "gen-kms-1", GenerationActive: true, NodesCommitted: true},
					{ScopeID: unslicedScope, ActiveGenerationID: "gen-all-1", GenerationActive: true, NodesCommitted: true},
				},
				Resources: map[string][]facts.Envelope{
					kmsScope:      {ecsTaskRes},
					unslicedScope: {liveEC2InstanceResourceEnvelope()},
				},
			},
		},
		ReadinessLookup: perUnitReadyLookup(map[string]bool{}),
	}
	mixedRes, mixedPending, err := mixedHandler.loadSiblingTargetResources(context.Background(), ecsScope, []facts.Envelope{ecsTaskRes}, []facts.Envelope{ecsRunsOnEC2})
	if err != nil {
		t.Fatalf("loadSiblingTargetResources(mixed) error = %v", err)
	}
	if len(mixedRes) != 1 || len(mixedPending) != 2 || mixedPending[0] != unslicedScope || mixedPending[1] != ec2Scope {
		t.Fatalf("mixed sibling readiness mismatch: res=%d pending=%v, want res=1 (kms) pending=[%s %s]", len(mixedRes), mixedPending, unslicedScope, ec2Scope)
	}

	committedHandler := AWSRelationshipMaterializationHandler{
		CrossScopeTargets: stubSiblings,
		ReadinessLookup: perUnitReadyLookup(map[string]bool{
			"aws_resource_materialization:" + ecsScope:      true,
			"ec2_instance_node_materialization:" + ec2Scope: true,
		}),
	}
	sibResReady, pendingReady, err := committedHandler.loadSiblingTargetResources(context.Background(), ecsScope, []facts.Envelope{ecsTaskRes}, []facts.Envelope{ecsRunsOnEC2})
	if err != nil {
		t.Fatalf("loadSiblingTargetResources(ready) error = %v", err)
	}
	if len(sibResReady) != 1 || len(pendingReady) != 0 {
		t.Fatalf("expected ready sibling :ec2 resource once ec2_instance_node_materialization commits; got sibRes=%d pending=%v", len(sibResReady), pendingReady)
	}
}

type stubSiblingTargetLoader struct {
	snapshot cloudjoin.SiblingTargetSnapshot
}

func (s stubSiblingTargetLoader) LoadSiblingTargets(_ context.Context, _ cloudjoin.SiblingTargetRequest) (cloudjoin.SiblingTargetSnapshot, error) {
	return s.snapshot, nil
}
