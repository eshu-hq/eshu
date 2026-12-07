// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"go.opentelemetry.io/otel/metric"

	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/crossscope"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/gpphase"
	"github.com/eshu-hq/eshu/go/internal/reducer/internetexposure"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// relationshipTypeEC2InstanceUsesAMI is the one AWS relationship whose SOURCE
// endpoint is not an ordinary aws_resource node.
//
// Declared here rather than imported from go/internal/collector/awscloud to keep
// the reducer free of a dependency on collector internals. The value must stay
// equal to catalog.RelationshipEC2InstanceUsesAMI; a drift
// makes this gate silently stop firing, which is why
// TestAWSRelationshipInstanceNodeGateMatchesTheCollectorConstant pins them
// together.
const (
	relationshipTypeEC2InstanceUsesAMI               = "ec2_instance_uses_ami"
	relationshipTypeELBv2TargetGroupTargetsInstance  = "elbv2_target_group_targets_instance"
	relationshipTypeAutoScalingGroupContainsInstance = "autoscaling_group_contains_instance"
)

// ec2InstanceNodeAcceptanceUnitPrefix is the acceptance unit
// DomainEC2InstanceNodeMaterialization publishes its canonical-nodes phase
// under. It is NOT this domain's own entity key, which is why the ordinary
// readiness gate misses it.
const ec2InstanceNodeAcceptanceUnitPrefix = "ec2_instance_node_materialization:"

// AWSRelationshipEC2InstanceNodesNotReadyFailureClass classifies a deferral of
// an ec2_instance_uses_ami edge whose SOURCE instance node has not committed.
//
// Registered as a non-counting reducer retry class
// (nonCountingReducerRetryFailureClasses in
// go/internal/storage/postgres/reducer_queue_readiness_sql.go) for the same
// reason as its siblings: the work is waiting on an upstream phase rather than
// failing on its own merits, so charging it against the retry budget would
// dead-letter a still-pending edge that the succeeded-only reopen path would
// never reopen.
const AWSRelationshipEC2InstanceNodesNotReadyFailureClass = "aws_relationship_ec2_instance_nodes_not_ready"

// awsRelationshipEC2InstanceNodesNotReadyError defers the batch until the EC2
// instance node phase commits.
type awsRelationshipEC2InstanceNodesNotReadyError struct {
	scopeID      string
	generationID string
}

func (e awsRelationshipEC2InstanceNodesNotReadyError) Error() string {
	return fmt.Sprintf(
		"ec2 instance nodes not committed for scope %s generation %s; deferring ec2_instance_uses_ami edges rather than writing them against an absent source",
		e.scopeID,
		e.generationID,
	)
}

func (awsRelationshipEC2InstanceNodesNotReadyError) Retryable() bool { return true }

func (awsRelationshipEC2InstanceNodesNotReadyError) FailureClass() string {
	return AWSRelationshipEC2InstanceNodesNotReadyFailureClass
}

// batchNeedsEC2InstanceNodes reports whether this batch carries an edge whose
// endpoint is an EC2 instance node.
//
// The check is per-batch on purpose. The SQL claim requirements are keyed by
// domain, and DomainAWSRelationshipMaterialization serves every AWS
// relationship type, so enrolling the domain against the instance-node phase
// would hold every AWS relationship forever in any scope that has no EC2
// instances -- the readiness gate is
// NOT EXISTS(requirement AND NOT EXISTS(phase)), and a phase that never
// publishes never satisfies it. Only the handler can see which relationship
// endpoints are actually present.
//
// Two shapes qualify. The ec2_instance_uses_ami verb names an edge whose
// SOURCE is always an instance node, so the verb alone implies EC2 work. Any
// other verb can still resolve against an instance node as source or target
// (a CloudWatch alarm observing an EC2 metric is the #6228 case: the generic
// AWS_cloudwatch_alarm_observes_metric edge raced the instance-node commit
// while the family's own AWS_COVERS_alarm edge waited on both phases), so an
// EC2 instance endpoint identity is the second trigger. That trigger
// additionally requires live EC2 inventory in the same scope generation (a
// non-tombstoned aws_ec2_instance aws_resource fact): the real EC2 scanner
// co-emits that identity fact with the ec2_instance_posture fact from the
// same DescribeInstances pass, so its presence means the instance-node phase
// will publish, while a bare EC2 ARN with no such fact (an alarm naming a
// terminated or never-scanned instance) means no EC2 work exists and waiting
// would stall the batch forever.
func batchNeedsEC2InstanceNodes(resourceEnvelopes, relationshipEnvelopes []facts.Envelope) bool {
	for _, env := range relationshipEnvelopes {
		resource, err := schemadecode.DecodeAWSRelationship(env)
		if err != nil {
			// A payload this handler cannot decode is dead-lettered downstream
			// by the ordinary extract path. Do not gate on it here: refusing to
			// run because of an undecodable neighbour would convert one bad
			// fact into a stalled scope.
			continue
		}
		relType := strings.TrimSpace(resource.RelationshipType)
		if strings.EqualFold(relType, relationshipTypeEC2InstanceUsesAMI) ||
			strings.EqualFold(relType, relationshipTypeELBv2TargetGroupTargetsInstance) ||
			strings.EqualFold(relType, relationshipTypeAutoScalingGroupContainsInstance) {
			return true
		}
	}
	if !scopeHasLiveEC2InstanceResource(resourceEnvelopes) {
		return false
	}
	for _, env := range relationshipEnvelopes {
		relationship, err := schemadecode.DecodeAWSRelationship(env)
		if err != nil {
			continue
		}
		if relationshipReferencesEC2Instance(relationship) {
			return true
		}
	}
	return false
}

// scopeHasLiveEC2InstanceResource reports whether the scope generation
// carries a non-tombstoned aws_ec2_instance inventory fact. A tombstoned-only
// EC2 fact (a reaped instance) is not evidence of EC2 work: no posture fact
// accompanies it, so no instance-node phase will publish for it.
func scopeHasLiveEC2InstanceResource(resourceEnvelopes []facts.Envelope) bool {
	for _, env := range resourceEnvelopes {
		if env.FactKind != cloud.AWSResourceFactKind || env.IsTombstone {
			continue
		}
		resource, err := schemadecode.DecodeAWSResource(env)
		if err != nil {
			// Undecodable here is dead-lettered downstream by the ordinary
			// extract path; it is never evidence of live EC2 work.
			continue
		}
		if resource.ResourceType == awsv1.ResourceTypeEC2Instance {
			return true
		}
	}
	return false
}

// relationshipReferencesEC2Instance reports whether either endpoint of the
// relationship names an EC2 instance node: an EC2 instance ARN or a bare
// instance id, carried on any of the four endpoint identity fields.
func relationshipReferencesEC2Instance(relationship awsv1.Relationship) bool {
	return isEC2InstanceIdentity(relationship.SourceResourceID) ||
		isEC2InstanceIdentity(relationship.TargetResourceID) ||
		isEC2InstanceIdentity(payloadcore.DerefString(relationship.SourceARN)) ||
		isEC2InstanceIdentity(payloadcore.DerefString(relationship.TargetARN))
}

// isEC2InstanceIdentity reports whether one endpoint identity names an EC2
// instance node: an EC2 instance ARN (arn:...:instance/i-...) or a bare
// instance id (i-...). The ARN check keys on the instance resource segment
// rather than a service prefix so other partitions (aws-cn, aws-us-gov) and
// regions match the same shape.
func isEC2InstanceIdentity(value string) bool {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return false
	}
	if strings.Contains(trimmed, ":instance/i-") {
		return true
	}
	return isEC2InstanceBareID(trimmed)
}

// isEC2InstanceBareID reports whether value looks like a bare EC2 instance
// id: the i- prefix plus hex. The i- prefix is EC2-instance-exclusive in
// AWS, so no service allowlist is needed to keep this precise.
func isEC2InstanceBareID(value string) bool {
	rest, ok := strings.CutPrefix(value, "i-")
	if !ok || rest == "" {
		return false
	}
	for _, r := range rest {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') && (r < 'A' || r > 'F') {
			return false
		}
	}
	return true
}

// ec2InstanceNodesReady reports whether DomainEC2InstanceNodeMaterialization has
// committed its canonical-nodes phase for this scope and generation.
//
// It reuses the intent's scope/generation and substitutes the instance-node
// acceptance unit, because that phase is published under a different entity key
// than this domain's own. A nil lookup keeps the gate open for test wiring,
// matching canonicalNodesReady.
func (h AWSRelationshipMaterializationHandler) ec2InstanceNodesReady(intent reducercontract.Intent) bool {
	if h.ReadinessLookup == nil {
		return true
	}
	state, ok := graphProjectionPhaseStateForIntent(
		intent,
		gpphase.KeyspaceCloudResourceUID,
		gpphase.PhaseCanonicalNodesCommitted,
		time.Now().UTC(),
	)
	if !ok {
		return false
	}
	state.Key.AcceptanceUnitID = ec2InstanceNodeAcceptanceUnitPrefix + strings.TrimSpace(intent.ScopeID)
	ready, found := h.ReadinessLookup(state.Key, gpphase.PhaseCanonicalNodesCommitted)
	return found && ready
}

// AWSRelationshipTargetNotReadyFailureClass classifies a bounded commit-first
// deferral when one or more same-(account_id, region) sibling AWS scopes have
// pending ingestions or uncommitted CloudResource nodes while unresolved
// cross-slice relationship targets remain. Enrolled in
// nonCountingReducerRetryFailureClasses so waiting does not burn retries.
const AWSRelationshipTargetNotReadyFailureClass = "aws_relationship_target_not_ready"

type awsRelationshipTargetNotReadyError struct {
	scopeID      string
	generationID string
	pendingCount int
}

func (e awsRelationshipTargetNotReadyError) Error() string {
	return fmt.Sprintf(
		"%d sibling aws scope(s) pending or uncommitted for relationship scope %s generation %s",
		e.pendingCount, e.scopeID, e.generationID,
	)
}

func (awsRelationshipTargetNotReadyError) Retryable() bool { return true }

func (awsRelationshipTargetNotReadyError) FailureClass() string {
	return AWSRelationshipTargetNotReadyFailureClass
}

func (h AWSRelationshipMaterializationHandler) loadSiblingTargetResources(
	ctx context.Context,
	intentScopeID string,
	localResources []facts.Envelope,
	relationshipEnvelopes []facts.Envelope,
) ([]facts.Envelope, []string, error) {
	if h.CrossScopeTargets == nil {
		return nil, nil, nil
	}
	accountID, region, _, ok := cloudjoin.ParseAWSScopeID(intentScopeID)
	if !ok {
		return nil, nil, nil
	}
	keys := cloudjoin.CollectSiblingTargetKeys(localResources, relationshipEnvelopes, intentScopeID)
	if len(keys) == 0 {
		return nil, nil, nil
	}
	snapshot, err := h.CrossScopeTargets.LoadSiblingTargets(ctx, cloudjoin.SiblingTargetRequest{
		AccountID:      accountID,
		Region:         region,
		ExcludeScopeID: intentScopeID,
		TargetKeys:     keys,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("load sibling aws relationship targets: %w", err)
	}
	var resources []facts.Envelope
	for _, scope := range snapshot.Scopes {
		if scope.GenerationActive && scope.NodesCommitted {
			resources = append(resources, snapshot.Resources[scope.ScopeID]...)
		}
	}
	return resources, pendingSiblingScopeIDs(snapshot.Scopes), nil
}

func pendingSiblingScopeIDs(scopes []cloudjoin.SiblingTargetScope) []string {
	var pending []string
	for _, scope := range scopes {
		if scope.GenerationActive && scope.NodesCommitted {
			continue
		}
		if scope.GenerationPending || scope.GenerationActive {
			pending = append(pending, scope.ScopeID)
		}
	}
	sort.Strings(pending)
	return pending
}

func (h AWSRelationshipMaterializationHandler) nowTime() time.Time {
	if h.Now != nil {
		return h.Now().UTC()
	}
	return time.Now().UTC()
}

func awsRelationshipPendingSiblingMissing(tally awsRelationshipEdgeTally, pendingSiblings []string) []string {
	if len(pendingSiblings) == 0 {
		return nil
	}
	unresolved := 0
	for targetType, count := range tally.unresolved {
		unresolved += count - tally.ambiguous[targetType]
	}
	if unresolved <= 0 {
		return nil
	}
	return pendingSiblings
}

func (h AWSRelationshipMaterializationHandler) retractAndWriteAWSRelationshipEdges(
	ctx context.Context,
	intent reducercontract.Intent,
	rows []map[string]any,
	skipRetract bool,
) (retractDuration, writeDuration time.Duration, err error) {
	if !skipRetract {
		retractStart := time.Now()
		if h.Ledger != nil {
			uids, listErr := h.Ledger.ListSourceUIDsForScopes(ctx, awsRelationshipEvidenceSource, []string{intent.ScopeID})
			if listErr != nil {
				return 0, 0, fmt.Errorf("list source uids for aws relationship retract: %w", listErr)
			}
			if retractErr := h.EdgeWriter.RetractCloudResourceEdgesByUIDs(
				ctx, uids, []string{intent.ScopeID}, awsRelationshipEvidenceSource,
			); retractErr != nil {
				return 0, 0, fmt.Errorf("retract canonical aws relationship edges by uids: %w", retractErr)
			}
			if pruneErr := h.Ledger.PruneForScopes(ctx, awsRelationshipEvidenceSource, []string{intent.ScopeID}); pruneErr != nil {
				return 0, 0, fmt.Errorf("prune aws relationship projected sources: %w", pruneErr)
			}
		} else if retractErr := h.EdgeWriter.RetractCloudResourceEdges(
			ctx,
			[]string{intent.ScopeID},
			intent.GenerationID,
			awsRelationshipEvidenceSource,
		); retractErr != nil {
			return 0, 0, fmt.Errorf("retract canonical aws relationship edges: %w", retractErr)
		}
		retractDuration = time.Since(retractStart)
	}

	if len(rows) > 0 {
		if h.Ledger != nil {
			uids := sourceUIDsFromRowsByKey(rows, "source_uid")
			if len(uids) > 0 {
				if recErr := h.Ledger.RecordProjectedSources(
					ctx, awsRelationshipEvidenceSource, intent.ScopeID, intent.GenerationID, uids, time.Now(),
				); recErr != nil {
					return 0, 0, fmt.Errorf("record aws relationship projected sources: %w", recErr)
				}
			}
		}
		writeStart := time.Now()
		if writeErr := h.EdgeWriter.WriteCloudResourceEdges(ctx, rows, intent.ScopeID, intent.GenerationID, awsRelationshipEvidenceSource); writeErr != nil {
			return 0, 0, fmt.Errorf("write canonical aws relationship edges: %w", writeErr)
		}
		writeDuration = time.Since(writeStart)
	}
	return retractDuration, writeDuration, nil
}

func (h AWSRelationshipMaterializationHandler) pollAWSRelationshipSiblingWait(
	ctx context.Context,
	intent reducercontract.Intent,
	existingWait crossscope.ReadinessWait,
	waitFound bool,
) (reducercontract.Result, bool, error) {
	if h.ReadinessWaits == nil || !crossscope.PollEligible(existingWait, waitFound, intent.GenerationID, intent.CycleStartedAt) {
		return reducercontract.Result{}, false, nil
	}
	lister, ok := h.CrossScopeTargets.(cloudjoin.SiblingScopeLister)
	if !ok {
		return reducercontract.Result{}, false, nil
	}
	accountID, region, _, scopeOK := cloudjoin.ParseAWSScopeID(intent.ScopeID)
	if !scopeOK {
		return reducercontract.Result{}, false, nil
	}
	scopes, err := lister.ListSiblingScopes(ctx, accountID, region, intent.ScopeID)
	if err != nil {
		return reducercontract.Result{}, true, fmt.Errorf("poll sibling aws relationship scopes: %w", err)
	}
	pending := pendingSiblingScopeIDs(scopes)
	if !crossscope.SameMissingSet(existingWait, pending) {
		return reducercontract.Result{}, false, nil
	}
	decision := crossscope.DecideWait(crossscope.WaitInput{
		Existing: existingWait, Found: true, ScopeID: intent.ScopeID,
		Domain: DomainAWSRelationshipMaterialization, GenerationID: intent.GenerationID,
		CycleStartedAt: intent.CycleStartedAt, Missing: pending, Now: h.nowTime(), MaxWait: h.ReadinessMaxWait,
	})
	if decision.Commit {
		return reducercontract.Result{}, false, nil
	}
	if err := h.applyTargetWaitDecision(ctx, intent, decision); err != nil {
		return reducercontract.Result{}, true, err
	}
	if decision.Defer {
		return reducercontract.Result{}, true, awsRelationshipTargetNotReadyError{
			scopeID: intent.ScopeID, generationID: intent.GenerationID, pendingCount: len(pending),
		}
	}
	return reducercontract.Result{
		IntentID: intent.IntentID, Domain: DomainAWSRelationshipMaterialization, Status: ResultStatusSucceeded,
		EvidenceSummary: fmt.Sprintf("aws relationship sibling wait settled in generation %s; %d pending sibling(s) expired", intent.GenerationID, len(pending)),
	}, true, nil
}

func (h AWSRelationshipMaterializationHandler) evaluateAWSRelationshipWaitDecision(
	intent reducercontract.Intent,
	existingWait crossscope.ReadinessWait,
	waitFound bool,
	tally awsRelationshipEdgeTally,
	pendingSiblings []string,
) (crossscope.WaitDecision, bool) {
	waitMissing := awsRelationshipPendingSiblingMissing(tally, pendingSiblings)
	if h.ReadinessWaits == nil || (len(waitMissing) == 0 && (!waitFound || existingWait.Cleared())) {
		return crossscope.WaitDecision{Commit: true}, false
	}
	return crossscope.DecideWait(crossscope.WaitInput{
		Existing: existingWait, Found: waitFound, ScopeID: intent.ScopeID,
		Domain: DomainAWSRelationshipMaterialization, GenerationID: intent.GenerationID,
		CycleStartedAt: intent.CycleStartedAt, Missing: waitMissing, Now: h.nowTime(), MaxWait: h.ReadinessMaxWait,
	}), true
}

func (h AWSRelationshipMaterializationHandler) applyTargetWaitDecision(
	ctx context.Context,
	intent reducercontract.Intent,
	decision crossscope.WaitDecision,
) error {
	if decision.Upsert {
		if err := h.ReadinessWaits.UpsertReadinessWait(ctx, decision.Row); err != nil {
			return fmt.Errorf("upsert aws relationship readiness wait: %w", err)
		}
	}
	if decision.Clear {
		if err := h.ReadinessWaits.ClearReadinessWait(ctx, decision.Row); err != nil {
			return fmt.Errorf("clear aws relationship readiness wait: %w", err)
		}
	}
	if decision.Outcome != "" {
		if h.Instruments != nil && h.Instruments.ReducerReadinessWaits != nil {
			h.Instruments.ReducerReadinessWaits.Add(ctx, 1, metric.WithAttributes(
				telemetry.AttrDomain(string(DomainAWSRelationshipMaterialization)),
				telemetry.AttrOutcome(decision.Outcome),
			))
		}
		if h.Logger != nil {
			h.Logger.InfoContext(ctx, "aws relationship sibling readiness wait evaluated",
				log.ScopeID(intent.ScopeID),
				log.GenerationID(intent.GenerationID),
				log.Domain(string(DomainAWSRelationshipMaterialization)),
				slog.String("outcome", decision.Outcome),
				slog.Int("missing_count", len(decision.Row.MissingKeys)),
				slog.Duration("elapsed", decision.Elapsed),
			)
		}
	}
	return nil
}

func (h AWSRelationshipMaterializationHandler) extractIndirectExposurePhase2(
	intent reducercontract.Intent,
	envelopes, resourceEnvelopes, siblingResources, relationshipEnvelopes []facts.Envelope,
) (internetexposure.IndirectExposureResult, []factdecode.QuarantinedFact, error) {
	if h.IndirectExposureWriter == nil {
		return internetexposure.IndirectExposureResult{}, nil, nil
	}
	indirectRes, err := internetexposure.ExtractIndirectExposureFromMixed(
		intent.ScopeID, intent.GenerationID, resourceEnvelopes, siblingResources, relationshipEnvelopes, envelopes,
	)
	if err != nil {
		return internetexposure.IndirectExposureResult{}, nil, err
	}
	if indirectRes.TargetsEC2Instances && !h.ec2InstanceNodesReady(intent) {
		return internetexposure.IndirectExposureResult{}, nil, awsRelationshipEC2InstanceNodesNotReadyError{
			scopeID: intent.ScopeID, generationID: intent.GenerationID,
		}
	}
	return indirectRes, indirectRes.Quarantined, nil
}
