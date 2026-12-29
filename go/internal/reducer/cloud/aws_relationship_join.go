// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/crossscope"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/internetexposure"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
	toxiccombo "github.com/eshu-hq/eshu/go/internal/reducer/toxic/combo"
)

// Join modes for the AWS relationship edge projection (issue #805). These are
// the closed enum the design doc §5.2 documents and the join_mode metric
// dimension carries. They are bounded and stable so operators can group the
// edge-projection counter by mode. joinModeARN, joinModeBareID, and
// joinModeCorrelationAnchor are shared with observability coverage correlation
// (issue #391), so their definitions live in [reducercontract]; these are
// compatibility aliases for existing root call sites (issue #6061).
const (
	// joinModeARN resolves a target whose identity is an ARN (or ARN-shaped
	// resource_id), the common case for IAM/S3/KMS/MQ targets.
	joinModeARN = reducercontract.JoinModeARN
	// joinModeBareID resolves a target whose identity is a bare AWS id such as
	// vpc-…, subnet-…, sg-…, igw-….
	joinModeBareID = reducercontract.JoinModeBareID
	// joinModeCorrelationAnchor resolves a name-only target (SageMaker
	// endpoint->config, MQ shared-configuration fallback, CloudFormation
	// stack-by-name) via the resource's published correlation anchors.
	joinModeCorrelationAnchor = reducercontract.JoinModeCorrelationAnchor
	// joinModeUnresolved labels relationship facts whose endpoint could not be
	// resolved to a materialized CloudResource node in this scope generation.
	joinModeUnresolved = "unresolved"

	// joinModeCrossScopeEndpoint counts a relationship refused because an
	// endpoint was scanned in a different ingestion scope than the intent being
	// executed. CloudResourceEdgeWriter stamps rel.scope_id/rel.generation_id
	// from the intent, never from the row, so admitting such a row attributes
	// another scope's resource to this one (#6162).
	joinModeCrossScopeEndpoint = "cross_scope_endpoint"
)

// resolveCloudResourceSource forwards to [cloudjoin.ResolveSource]. That
// logic moved to [cloudjoin] (issue #6061) because both this root call site
// and the [awscloud] cloud-image edge projection resolve their source
// endpoint through the identical index and logic, and a family package may
// never import the reducer root.
func resolveCloudResourceSource(i cloudjoin.CloudResourceJoinIndex, sourceARN, sourceResourceID string) (string, bool) {
	return cloudjoin.ResolveSource(i, sourceARN, sourceResourceID)
}

// relTypeMode is the bounded composite key for the edge-projection counter
// (eshu_dp_aws_relationship_edges_total): the AWS relationship type crossed with
// the join/resolution mode. Both members are drawn from closed enums — the
// fleet's relationship types and the four join modes — so the metric cardinality
// stays bounded (design §6).
type relTypeMode struct {
	relationshipType string
	mode             string
}

// awsRelationshipEdgeTally is the bounded, honest accounting surface for the
// edge projection (design §6). It serves two consumers with different cardinality
// needs: the metric is keyed by (relationship_type, join_mode); the completion
// log keeps the target_type breakdown so an operator can answer "which AWS
// relationship target types are losing edges, and is it because the target
// service was not scanned yet?" without a per-edge log line.
type awsRelationshipEdgeTally struct {
	// byRelTypeMode counts every relationship fact by (relationship_type,
	// join_mode) for the edge-projection counter. Resolved edges carry their
	// matched mode (arn / bare_id / correlation_anchor); a relationship whose
	// source or target did not resolve carries joinModeUnresolved. This honors
	// the (relationship_type, join_mode) metric contract.
	byRelTypeMode map[relTypeMode]int
	// resolved counts materialized edges keyed by join mode (arn / bare_id /
	// correlation_anchor) for the completion log's resolved_by_mode field.
	resolved map[string]int
	// unresolved counts relationships whose target could not be resolved,
	// keyed by target_type, for the completion log diagnostic.
	unresolved map[string]int
	// ambiguous counts relationships dropped fail-closed because multiple
	// distinct admissible CloudResource UIDs matched the target identity,
	// keyed by target_type, for the completion log diagnostic.
	ambiguous map[string]int
	// unresolvedSource counts relationships whose source could not be resolved,
	// keyed by target_type (the relationship's own classification), for the
	// completion log diagnostic.
	unresolvedSource map[string]int
	// crossScopeEndpoint counts relationships refused because an endpoint
	// belongs to an out-of-bounds ingestion scope, keyed by target_type. Kept
	// separate from unresolved so cross-boundary refusals are observable.
	crossScopeEndpoint map[string]int
}

func newAWSRelationshipEdgeTally() awsRelationshipEdgeTally {
	return awsRelationshipEdgeTally{
		byRelTypeMode:      make(map[relTypeMode]int),
		resolved:           make(map[string]int),
		unresolved:         make(map[string]int),
		ambiguous:          make(map[string]int),
		unresolvedSource:   make(map[string]int),
		crossScopeEndpoint: make(map[string]int),
	}
}

// ExtractAWSRelationshipEdgeRows builds canonical AWS relationship edge rows by
// resolving each aws_relationship fact's endpoints against an in-memory index
// built from the scope generation's aws_resource facts. It never fabricates a
// node: an unresolved, out-of-scope, or ambiguous endpoint produces no row.
//
// Returned rows are deduplicated by (source_uid, relationship_type,
// target_uid) and sorted deterministically so the batched write is stable
// across retries and reprojections.
func ExtractAWSRelationshipEdgeRows(
	resourceEnvelopes []facts.Envelope,
	relationshipEnvelopes []facts.Envelope,
	intentScopeID string,
) ([]map[string]any, awsRelationshipEdgeTally, []factdecode.QuarantinedFact, error) {
	return extractAWSRelationshipEdgeRowsWithSiblings(resourceEnvelopes, nil, relationshipEnvelopes, intentScopeID)
}

func extractAWSRelationshipEdgeRowsWithSiblings(
	localResourceEnvelopes []facts.Envelope,
	siblingResourceEnvelopes []facts.Envelope,
	relationshipEnvelopes []facts.Envelope,
	intentScopeID string,
) ([]map[string]any, awsRelationshipEdgeTally, []factdecode.QuarantinedFact, error) {
	tally := newAWSRelationshipEdgeTally()
	if len(relationshipEnvelopes) == 0 {
		return nil, tally, nil, nil
	}

	idx, err := cloudjoin.BuildEndpointTargetIndexes(localResourceEnvelopes, siblingResourceEnvelopes, intentScopeID)
	if err != nil {
		return nil, tally, nil, err
	}
	quarantined := idx.Quarantined
	index := idx.SourceIndex
	mixedSourceIndex := idx.MixedSourceIndex
	admissibleTargets := idx.AdmissibleTargets
	foreignTargets := idx.ForeignTargets
	inIntentScopeUIDs := idx.InIntentScopeUIDs

	type edgeKey struct {
		source           string
		relationshipType string
		target           string
	}
	seen := make(map[edgeKey]struct{}, len(relationshipEnvelopes))
	rows := make([]map[string]any, 0, len(relationshipEnvelopes))

	for _, env := range relationshipEnvelopes {
		if env.FactKind != cloud.AWSRelationshipFactKind {
			continue
		}
		relationship, err := schemadecode.DecodeAWSRelationship(env)
		if err != nil {
			q, ok, fatal := factdecode.PartitionDecodeFailures(env, err)
			if fatal != nil {
				return nil, tally, nil, fatal
			}
			if ok {
				quarantined = append(quarantined, q)
			}
			continue
		}
		relationshipType := relationship.RelationshipType
		sourceARN := payloadcore.DerefString(relationship.SourceARN)
		sourceResourceID := relationship.SourceResourceID
		targetARN := payloadcore.DerefString(relationship.TargetARN)
		targetResourceID := relationship.TargetResourceID
		targetType := payloadcore.DerefString(relationship.TargetType)
		if targetType == "" {
			targetType = "unknown"
		}
		if relationshipType == "" {
			continue
		}

		sourceUID, sourceOK := resolveCloudResourceSource(index, sourceARN, sourceResourceID)
		if !sourceOK || (intentScopeID != "" && !inIntentScopeUIDs[sourceUID]) {
			mixedUID, mixedOK := resolveCloudResourceSource(mixedSourceIndex, sourceARN, sourceResourceID)
			if mixedOK && (intentScopeID != "" && !inIntentScopeUIDs[mixedUID]) {
				tally.crossScopeEndpoint[targetType]++
				tally.byRelTypeMode[relTypeMode{relationshipType, joinModeCrossScopeEndpoint}]++
				continue
			}
			tally.unresolvedSource[targetType]++
			tally.byRelTypeMode[relTypeMode{relationshipType, joinModeUnresolved}]++
			continue
		}

		targetUID, mode, targetStatus := admissibleTargets.ResolveTarget(targetARN, targetResourceID)
		switch targetStatus {
		case cloudjoin.TargetStatusResolved:
		case cloudjoin.TargetStatusAmbiguous:
			tally.ambiguous[targetType]++
			tally.unresolved[targetType]++
			tally.byRelTypeMode[relTypeMode{relationshipType, joinModeUnresolved}]++
			continue
		default:
			if foreignTargets.HasAnyMatch(targetARN, targetResourceID) {
				tally.crossScopeEndpoint[targetType]++
				tally.byRelTypeMode[relTypeMode{relationshipType, joinModeCrossScopeEndpoint}]++
				continue
			}
			tally.unresolved[targetType]++
			tally.byRelTypeMode[relTypeMode{relationshipType, joinModeUnresolved}]++
			continue
		}

		if sourceUID == targetUID {
			// A self-loop carries no relationship truth; skip without counting
			// it as unresolved (both endpoints did resolve).
			continue
		}

		key := edgeKey{source: sourceUID, relationshipType: relationshipType, target: targetUID}
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}

		tally.resolved[mode]++
		tally.byRelTypeMode[relTypeMode{relationshipType, mode}]++
		rows = append(rows, map[string]any{
			"source_uid":        sourceUID,
			"target_uid":        targetUID,
			"relationship_type": relationshipType,
			"target_type":       targetType,
			"resolution_mode":   mode,
		})
	}

	if len(rows) == 0 {
		return nil, tally, quarantined, nil
	}

	sort.Slice(rows, func(a, b int) bool {
		left := payloadcore.AnyToString(rows[a]["relationship_type"]) + ":" +
			payloadcore.AnyToString(rows[a]["source_uid"]) + "->" +
			payloadcore.AnyToString(rows[a]["target_uid"])
		right := payloadcore.AnyToString(rows[b]["relationship_type"]) + ":" +
			payloadcore.AnyToString(rows[b]["source_uid"]) + "->" +
			payloadcore.AnyToString(rows[b]["target_uid"])
		return left < right
	})
	return rows, tally, quarantined, nil
}

// derefString forwards to [payloadcore.DerefString].
type awsRelationshipPhase2Input struct {
	envelopes             []facts.Envelope
	resourceEnvelopes     []facts.Envelope
	siblingResources      []facts.Envelope
	relationshipEnvelopes []facts.Envelope
}

type awsRelationshipCommitOutcome struct {
	retractDuration      time.Duration
	writeDuration        time.Duration
	indirectExtractDur   time.Duration
	indirectInputInvalid int
	canonicalWrites      int
	skipRetract          bool
	deferredErr          error
}

func (h AWSRelationshipMaterializationHandler) extractIndirectExposurePhase2(
	ctx context.Context,
	intent reducercontract.Intent,
	envelopes, resourceEnvelopes, siblingResources, relationshipEnvelopes []facts.Envelope,
) (internetexposure.IndirectExposureResult, []factdecode.QuarantinedFact, error) {
	if h.IndirectExposureWriter == nil {
		return internetexposure.IndirectExposureResult{}, nil, nil
	}
	indirectRes, err := internetexposure.ExtractIndirectExposureWithCrossScope(
		ctx,
		internetexposure.CrossScopeIndirectExposureInput{
			ScopeID:               intent.ScopeID,
			GenerationID:          intent.GenerationID,
			ResourceEnvelopes:     resourceEnvelopes,
			SiblingResources:      siblingResources,
			RelationshipEnvelopes: relationshipEnvelopes,
			AllEnvelopes:          envelopes,
			GlobalExposureTargets: h.GlobalExposureTargets,
			CloudflareWAF:         h.CloudflareWAF,
		},
	)
	if err != nil {
		return internetexposure.IndirectExposureResult{}, nil, err
	}
	hasLocalEC2 := scopeHasLiveEC2InstanceResource(resourceEnvelopes) || internetexposure.HasLiveEC2InstancePosture(envelopes)
	if indirectRes.TargetsEC2Instances && hasLocalEC2 && !h.ec2InstanceNodesReady(intent) {
		return internetexposure.IndirectExposureResult{}, nil, awsRelationshipEC2InstanceNodesNotReadyError{
			scopeID: intent.ScopeID, generationID: intent.GenerationID,
		}
	}
	return indirectRes, indirectRes.Quarantined, nil
}

func collectAWSRelationshipEC2HostUIDs(
	scopeID string,
	resourceEnvelopes []facts.Envelope,
	allEnvelopes []facts.Envelope,
) []string {
	scopeID = strings.TrimSpace(scopeID)
	seen := make(map[string]struct{})
	add := func(uid string) {
		uid = strings.TrimSpace(uid)
		if uid == "" {
			return
		}
		seen[uid] = struct{}{}
	}
	for _, env := range resourceEnvelopes {
		if envScope := strings.TrimSpace(env.ScopeID); scopeID != "" && envScope != "" && envScope != scopeID {
			continue
		}
		if env.FactKind != cloud.AWSResourceFactKind || env.IsTombstone {
			continue
		}
		res, err := schemadecode.DecodeAWSResource(env)
		if err != nil || strings.TrimSpace(res.ResourceType) != awsv1.ResourceTypeEC2Instance {
			continue
		}
		id := strings.TrimSpace(res.ResourceID)
		if id == "" {
			id = strings.TrimSpace(payloadcore.DerefString(res.ARN))
		}
		if id != "" {
			add(cloudjoin.CloudResourceUID(res.AccountID, res.Region, awsv1.ResourceTypeEC2Instance, id))
		}
	}
	for _, env := range allEnvelopes {
		if envScope := strings.TrimSpace(env.ScopeID); scopeID != "" && envScope != "" && envScope != scopeID {
			continue
		}
		if env.FactKind != cloud.EC2InstancePostureFactKind || env.IsTombstone {
			continue
		}
		posture, err := schemadecode.DecodeEC2InstancePosture(env)
		if err != nil {
			continue
		}
		id := strings.TrimSpace(payloadcore.DerefString(posture.InstanceID))
		if id == "" {
			id = strings.TrimSpace(payloadcore.DerefString(posture.ARN))
		}
		if id == "" {
			continue
		}
		rt := strings.TrimSpace(payloadcore.DerefString(posture.ResourceType))
		if rt == "" {
			rt = awsv1.ResourceTypeEC2Instance
		}
		add(cloudjoin.CloudResourceUID(posture.AccountID, posture.Region, rt, id))
	}
	out := make([]string, 0, len(seen))
	for uid := range seen {
		out = append(out, uid)
	}
	sort.Strings(out)
	return out
}

func (h AWSRelationshipMaterializationHandler) commitAndWaitAWSRelationships(
	ctx context.Context,
	intent reducercontract.Intent,
	existingWait crossscope.ReadinessWait,
	waitFound bool,
	rows []map[string]any,
	tally awsRelationshipEdgeTally,
	pendingSiblings []string,
	phase2 awsRelationshipPhase2Input,
) (awsRelationshipCommitOutcome, error) {
	var out awsRelationshipCommitOutcome
	waitDecision, hasWait := h.evaluateAWSRelationshipWaitDecision(intent, existingWait, waitFound, tally, pendingSiblings)
	if waitDecision.Commit {
		indirectStart := time.Now()
		indirectRes, indirectQuarantined, err := h.extractIndirectExposurePhase2(
			ctx, intent, phase2.envelopes, phase2.resourceEnvelopes, phase2.siblingResources, phase2.relationshipEnvelopes,
		)
		if err != nil {
			return out, err
		}
		out.indirectExtractDur = time.Since(indirectStart)
		out.indirectInputInvalid = factdecode.RecordQuarantinedFacts(
			ctx, h.Instruments, reducercontract.DomainAWSRelationshipMaterialization, intent.ScopeID, intent.GenerationID, indirectQuarantined,
		)
		sameGenRefresh := crossscope.CommittedInGeneration(existingWait, waitFound, intent.GenerationID) ||
			intent.AttemptCount > 1 ||
			strings.TrimSpace(intent.RequeueReason) != ""
		if !sameGenRefresh {
			if out.skipRetract, err = h.shouldSkipRetract(ctx, intent); err != nil {
				return out, err
			}
		}
		out.retractDuration, out.writeDuration, err = h.retractAndWriteAWSRelationshipEdges(ctx, intent, rows, out.skipRetract)
		if err != nil {
			return out, err
		}
		if err = internetexposure.CommitIndirectExposure(ctx, h.IndirectExposureWriter, intent.ScopeID, intent.GenerationID, out.skipRetract, sameGenRefresh, indirectRes); err != nil {
			return out, fmt.Errorf("commit indirect exposure: %w", err)
		}
		if h.ToxicCombinationWriter != nil {
			hasLocalEC2 := scopeHasLiveEC2InstanceResource(phase2.resourceEnvelopes) || internetexposure.HasLiveEC2InstancePosture(phase2.envelopes)
			if hasLocalEC2 && !h.ec2InstanceNodesReady(intent) {
				return out, awsRelationshipEC2InstanceNodesNotReadyError{
					scopeID: intent.ScopeID, generationID: intent.GenerationID,
				}
			}
			hostUIDs := collectAWSRelationshipEC2HostUIDs(intent.ScopeID, phase2.resourceEnvelopes, phase2.envelopes)
			if err = toxiccombo.CommitToxicCombinations(ctx, h.ToxicCombinationWriter, intent.ScopeID, intent.GenerationID, out.skipRetract, sameGenRefresh, hostUIDs, h.nowTime()); err != nil {
				return out, fmt.Errorf("commit toxic combinations: %w", err)
			}
		}
		out.canonicalWrites = len(rows)
	}
	if hasWait {
		if err := h.applyTargetWaitDecision(ctx, intent, waitDecision); err != nil {
			return out, err
		}
		if waitDecision.Defer {
			out.deferredErr = awsRelationshipTargetNotReadyError{scopeID: intent.ScopeID, generationID: intent.GenerationID, pendingCount: len(pendingSiblings)}
		}
	}
	out.skipRetract = out.skipRetract || !waitDecision.Commit
	return out, nil
}

func (h AWSRelationshipMaterializationHandler) retractAndWriteAWSRelationshipEdges(
	ctx context.Context,
	intent reducercontract.Intent,
	rows []map[string]any,
	skipRetract bool,
) (retractDuration, writeDuration time.Duration, err error) {
	if !skipRetract {
		retractStart := h.nowTime()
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
			ctx, []string{intent.ScopeID}, intent.GenerationID, awsRelationshipEvidenceSource,
		); retractErr != nil {
			return 0, 0, fmt.Errorf("retract canonical aws relationship edges: %w", retractErr)
		}
		retractDuration = h.nowTime().Sub(retractStart)
	}
	if len(rows) > 0 {
		if h.Ledger != nil {
			if uids := payloadcore.SourceUIDsFromRowsByKey(rows, "source_uid"); len(uids) > 0 {
				if recErr := h.Ledger.RecordProjectedSources(
					ctx, awsRelationshipEvidenceSource, intent.ScopeID, intent.GenerationID, uids, h.nowTime(),
				); recErr != nil {
					return 0, 0, fmt.Errorf("record aws relationship projected sources: %w", recErr)
				}
			}
		}
		writeStart := h.nowTime()
		if writeErr := h.EdgeWriter.WriteCloudResourceEdges(ctx, rows, intent.ScopeID, intent.GenerationID, awsRelationshipEvidenceSource); writeErr != nil {
			return 0, 0, fmt.Errorf("write canonical aws relationship edges: %w", writeErr)
		}
		writeDuration = h.nowTime().Sub(writeStart)
	}
	return retractDuration, writeDuration, nil
}
