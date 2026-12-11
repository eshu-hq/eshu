// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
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
	"github.com/eshu-hq/eshu/go/internal/reducer/gpphase"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// relationshipTypeEC2InstanceUsesAMI is the AWS relationship whose SOURCE
// endpoint is an EC2 instance node (pinned to catalog.RelationshipEC2InstanceUsesAMI
// by TestAWSRelationshipInstanceNodeGateMatchesTheCollectorConstant).
// relationshipTypeECSTaskRunsOnEC2Instance targets an aws_ec2_instance node.
const (
	relationshipTypeEC2InstanceUsesAMI       = "ec2_instance_uses_ami"
	relationshipTypeECSTaskRunsOnEC2Instance = "ecs_task_runs_on_ec2_instance"
)

// ec2InstanceNodeAcceptanceUnitPrefix is the acceptance unit
// DomainEC2InstanceNodeMaterialization publishes its canonical-nodes phase
// under. It is NOT this domain's own entity key, which is why the ordinary
// readiness gate misses it.
const ec2InstanceNodeAcceptanceUnitPrefix = "ec2_instance_node_materialization:"

// AWSRelationshipEC2InstanceNodesNotReadyFailureClass classifies deferral of an
// EC2-instance relationship whose instance node has not committed yet (exempted
// as a non-counting retry class in reducer_queue_readiness_sql.go).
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
// Three shapes qualify: ec2_instance_uses_ami (SOURCE is always an instance),
// ecs_task_runs_on_ec2_instance targeting aws_ec2_instance (TARGET is always an
// instance), and any other verb referencing an EC2 instance when live EC2
// inventory exists in the same scope generation (non-tombstoned
// aws_ec2_instance aws_resource fact). Split-slice non-EC2 scopes without
// local EC2 inventory verify sibling EC2 canonical-node readiness via
// loadSiblingTargetResources rather than gating on a nonexistent local phase.
func batchNeedsEC2InstanceNodes(resourceEnvelopes, relationshipEnvelopes []facts.Envelope) bool {
	for _, env := range relationshipEnvelopes {
		resource, err := schemadecode.DecodeAWSRelationship(env)
		if err != nil {
			continue
		}
		relType := strings.TrimSpace(resource.RelationshipType)
		if strings.EqualFold(relType, relationshipTypeEC2InstanceUsesAMI) {
			return true
		}
		if strings.EqualFold(relType, relationshipTypeECSTaskRunsOnEC2Instance) &&
			strings.EqualFold(strings.TrimSpace(payloadcore.DerefString(resource.TargetType)), awsv1.ResourceTypeEC2Instance) {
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

func isSplitSliceNonEC2AWSScope(scopeID string) bool {
	_, _, slice, isAWS := cloudjoin.ParseAWSScopeID(scopeID)
	return isAWS && slice != "" && slice != "ec2"
}

func (h AWSRelationshipMaterializationHandler) checkEC2InstanceReadiness(
	intent reducercontract.Intent,
	resourceEnvelopes, relationshipEnvelopes []facts.Envelope,
) (bool, error) {
	needsEC2 := batchNeedsEC2InstanceNodes(resourceEnvelopes, relationshipEnvelopes)
	splitCrossEC2 := needsEC2 && isSplitSliceNonEC2AWSScope(intent.ScopeID) &&
		!scopeHasLiveEC2InstanceResource(resourceEnvelopes) && h.CrossScopeTargets != nil
	if needsEC2 && !splitCrossEC2 && !h.ec2InstanceNodesReady(intent) {
		return false, awsRelationshipEC2InstanceNodesNotReadyError{scopeID: intent.ScopeID, generationID: intent.GenerationID}
	}
	return splitCrossEC2, nil
}

func (h AWSRelationshipMaterializationHandler) siblingEC2InstanceNodesReady(scope cloudjoin.SiblingTargetScope) bool {
	if h.ReadinessLookup == nil {
		return true
	}
	key, ok := gpphase.KeyFromScope(
		scope.ScopeID,
		scope.ActiveGenerationID,
		[]string{fmt.Sprintf("%s%s", ec2InstanceNodeAcceptanceUnitPrefix, strings.TrimSpace(scope.ScopeID))},
		gpphase.KeyspaceCloudResourceUID,
	)
	if !ok {
		return false
	}
	ready, found := h.ReadinessLookup(key, gpphase.PhaseCanonicalNodesCommitted)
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
	needsSiblingEC2 := isSplitSliceNonEC2AWSScope(intentScopeID) &&
		!scopeHasLiveEC2InstanceResource(localResources) &&
		batchNeedsEC2InstanceNodes(localResources, relationshipEnvelopes)
	resources, uncommittedEC2 := []facts.Envelope(nil), []string(nil)
	ec2SiblingReady, sawEC2Sibling := false, false
	scopes := slices.Clone(snapshot.Scopes)
	for i, scope := range scopes {
		_, _, slice, _ := cloudjoin.ParseAWSScopeID(scope.ScopeID)
		siblingRes := snapshot.Resources[scope.ScopeID]
		isEC2 := slice == "ec2" || scopeHasLiveEC2InstanceResource(siblingRes)
		if scope.GenerationActive && scope.NodesCommitted {
			if isEC2 && !h.siblingEC2InstanceNodesReady(scope) {
				sawEC2Sibling = true
				scopes[i].NodesCommitted = false
				continue
			}
			if isEC2 {
				sawEC2Sibling, ec2SiblingReady = true, true
			}
			resources = append(resources, siblingRes...)
			continue
		}
		if needsSiblingEC2 && (slice == "ec2" || slice == "") {
			sawEC2Sibling = true
			uncommittedEC2 = append(uncommittedEC2, scope.ScopeID)
		}
	}
	pending := pendingSiblingScopeIDs(scopes)
	if needsSiblingEC2 && !ec2SiblingReady {
		if len(uncommittedEC2) > 0 {
			pending = mergePendingScopes(pending, uncommittedEC2)
		} else if !sawEC2Sibling {
			pending = mergePendingScopes(pending, []string{fmt.Sprintf("aws:%s:%s:ec2", accountID, region)})
		}
	}
	return resources, pending, nil
}

func mergePendingScopes(base, extra []string) []string {
	merged := append(slices.Clone(base), extra...)
	slices.Sort(merged)
	return slices.Compact(merged)
}

func (h AWSRelationshipMaterializationHandler) pendingSiblingScopesForPoll(scopes []cloudjoin.SiblingTargetScope, waited []string) []string {
	adjusted := slices.Clone(scopes)
	committed := make(map[string]bool, len(adjusted))
	for i, scope := range adjusted {
		_, _, slice, _ := cloudjoin.ParseAWSScopeID(scope.ScopeID)
		if scope.GenerationActive && scope.NodesCommitted && slice == "ec2" && !h.siblingEC2InstanceNodesReady(scope) {
			adjusted[i].NodesCommitted = false
		}
		if adjusted[i].GenerationActive && adjusted[i].NodesCommitted {
			committed[adjusted[i].ScopeID] = true
		}
	}
	pending := pendingSiblingScopeIDs(adjusted)
	for _, waitedID := range waited {
		if !committed[waitedID] {
			if _, _, slice, ok := cloudjoin.ParseAWSScopeID(waitedID); ok && (slice == "ec2" || slice == "") {
				pending = append(pending, waitedID)
			}
		}
	}
	slices.Sort(pending)
	return slices.Compact(pending)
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
	pending := h.pendingSiblingScopesForPoll(scopes, existingWait.MissingKeys)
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
