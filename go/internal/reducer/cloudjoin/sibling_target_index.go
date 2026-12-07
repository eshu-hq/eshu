// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudjoin

import (
	"sort"
	"strings"

	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
)

// TargetResolutionStatus classifies one target endpoint lookup across an
// ambiguity-aware CloudResource index.
type TargetResolutionStatus uint8

// TargetResolutionStatus values returned by RelationshipTargetIndex.ResolveTarget.
const (
	// TargetStatusUnresolved indicates no target node matched any lookup key.
	TargetStatusUnresolved TargetResolutionStatus = iota
	// TargetStatusResolved indicates a unique target CloudResource UID matched.
	TargetStatusResolved
	// TargetStatusAmbiguous indicates multiple distinct target UIDs matched and
	// admission failed closed.
	TargetStatusAmbiguous
)

// RelationshipTargetIndex maps trimmed ARN, resource_id, and correlation anchor
// keys to distinct CloudResource UID sets so duplicate matches fail closed as
// ambiguous rather than picking one arbitrarily.
type RelationshipTargetIndex struct {
	byARN        map[string]map[string]struct{}
	byResourceID map[string]map[string]struct{}
	byAnchor     map[string]map[string]struct{}
}

// NewRelationshipTargetIndex creates an empty ambiguity-aware target index.
func NewRelationshipTargetIndex() *RelationshipTargetIndex {
	return &RelationshipTargetIndex{
		byARN:        make(map[string]map[string]struct{}),
		byResourceID: make(map[string]map[string]struct{}),
		byAnchor:     make(map[string]map[string]struct{}),
	}
}

func addTargetUIDKey(index map[string]map[string]struct{}, key, uid string) {
	if key == "" || uid == "" {
		return
	}
	set, ok := index[key]
	if !ok {
		set = make(map[string]struct{}, 1)
		index[key] = set
	}
	set[uid] = struct{}{}
}

// Add registers a CloudResource UID under its non-empty ARN, resource_id, and
// correlation anchor keys.
func (idx *RelationshipTargetIndex) Add(uid, arn, resourceID string, anchors []string) {
	addTargetUIDKey(idx.byARN, arn, uid)
	addTargetUIDKey(idx.byResourceID, resourceID, uid)
	for _, anchor := range anchors {
		addTargetUIDKey(idx.byAnchor, anchor, uid)
	}
}

func resolveUniqueTargetUID(index map[string]map[string]struct{}, key string) (string, TargetResolutionStatus) {
	set := index[key]
	switch len(set) {
	case 0:
		return "", TargetStatusUnresolved
	case 1:
		for uid := range set {
			return uid, TargetStatusResolved
		}
	}
	return "", TargetStatusAmbiguous
}

// ResolveTarget resolves targetARN or targetResourceID through ARN ->
// resource_id -> correlation anchor precedence, failing closed on ambiguity.
func (idx *RelationshipTargetIndex) ResolveTarget(targetARN, targetResourceID string) (string, string, TargetResolutionStatus) {
	if targetARN != "" {
		if uid, status := resolveUniqueTargetUID(idx.byARN, targetARN); status != TargetStatusUnresolved {
			if status == TargetStatusAmbiguous {
				return "", "unresolved", TargetStatusAmbiguous
			}
			return uid, reducercontract.JoinModeARN, TargetStatusResolved
		}
	}
	if targetResourceID != "" {
		if strings.HasPrefix(targetResourceID, "arn:") {
			if uid, status := resolveUniqueTargetUID(idx.byARN, targetResourceID); status != TargetStatusUnresolved {
				if status == TargetStatusAmbiguous {
					return "", "unresolved", TargetStatusAmbiguous
				}
				return uid, reducercontract.JoinModeARN, TargetStatusResolved
			}
		}
		if uid, status := resolveUniqueTargetUID(idx.byResourceID, targetResourceID); status != TargetStatusUnresolved {
			if status == TargetStatusAmbiguous {
				return "", "unresolved", TargetStatusAmbiguous
			}
			if strings.HasPrefix(targetResourceID, "arn:") {
				return uid, reducercontract.JoinModeARN, TargetStatusResolved
			}
			return uid, reducercontract.JoinModeBareID, TargetStatusResolved
		}
		if uid, status := resolveUniqueTargetUID(idx.byAnchor, targetResourceID); status != TargetStatusUnresolved {
			if status == TargetStatusAmbiguous {
				return "", "unresolved", TargetStatusAmbiguous
			}
			return uid, reducercontract.JoinModeCorrelationAnchor, TargetStatusResolved
		}
	}
	return "", "unresolved", TargetStatusUnresolved
}

// HasAnyMatch reports whether targetARN or targetResourceID matches any entry in
// the index (used to detect foreign/cross-account targets).
func (idx *RelationshipTargetIndex) HasAnyMatch(targetARN, targetResourceID string) bool {
	if targetARN != "" && len(idx.byARN[targetARN]) > 0 {
		return true
	}
	if targetResourceID == "" {
		return false
	}
	if strings.HasPrefix(targetResourceID, "arn:") && len(idx.byARN[targetResourceID]) > 0 {
		return true
	}
	return len(idx.byResourceID[targetResourceID]) > 0 || len(idx.byAnchor[targetResourceID]) > 0
}

// EndpointTargetIndexes holds the source and admissible/foreign target indexes
// built from one generation's local resources plus admissible sibling scopes.
type EndpointTargetIndexes struct {
	SourceIndex       CloudResourceJoinIndex
	MixedSourceIndex  CloudResourceJoinIndex
	AdmissibleTargets *RelationshipTargetIndex
	ForeignTargets    *RelationshipTargetIndex
	InIntentScopeUIDs map[string]bool
	Quarantined       []factdecode.QuarantinedFact
}

// BuildEndpointTargetIndexes partitions local and sibling aws_resource
// envelopes into intent-scoped source indexes plus admissible vs cross-account
// target indexes.
func BuildEndpointTargetIndexes(
	localResourceEnvelopes []facts.Envelope,
	siblingResourceEnvelopes []facts.Envelope,
	intentScopeID string,
) (EndpointTargetIndexes, error) {
	sourceEnvelopes := make([]facts.Envelope, 0, len(localResourceEnvelopes))
	for _, env := range localResourceEnvelopes {
		if intentScopeID != "" && env.FactKind == cloud.AWSResourceFactKind && env.ScopeID != "" && env.ScopeID != intentScopeID {
			continue
		}
		sourceEnvelopes = append(sourceEnvelopes, env)
	}
	index, quarantined, err := BuildCloudResourceJoinIndex(sourceEnvelopes)
	if err != nil {
		return EndpointTargetIndexes{}, err
	}
	mixedSourceIndex, _, err := BuildCloudResourceJoinIndex(localResourceEnvelopes)
	if err != nil {
		return EndpointTargetIndexes{}, err
	}

	intentAccount, _, _, _ := ParseAWSScopeID(intentScopeID)
	admissibleTargets := NewRelationshipTargetIndex()
	foreignTargets := NewRelationshipTargetIndex()
	inIntentScopeUIDs := make(map[string]bool, len(localResourceEnvelopes))

	localQuarantined, err := IndexTargetEnvelopes(
		localResourceEnvelopes, intentScopeID, intentAccount, admissibleTargets, foreignTargets, inIntentScopeUIDs, true,
	)
	if err != nil {
		return EndpointTargetIndexes{}, err
	}
	if len(sourceEnvelopes) != len(localResourceEnvelopes) {
		quarantined = localQuarantined
	}
	if len(siblingResourceEnvelopes) > 0 {
		if _, err := IndexTargetEnvelopes(
			siblingResourceEnvelopes, intentScopeID, intentAccount, admissibleTargets, foreignTargets, inIntentScopeUIDs, false,
		); err != nil {
			return EndpointTargetIndexes{}, err
		}
	}
	return EndpointTargetIndexes{
		SourceIndex:       index,
		MixedSourceIndex:  mixedSourceIndex,
		AdmissibleTargets: admissibleTargets,
		ForeignTargets:    foreignTargets,
		InIntentScopeUIDs: inIntentScopeUIDs,
		Quarantined:       quarantined,
	}, nil
}

// IsTargetScopeAdmissible enforces same-(account_id, region) admission for
// cross-slice relationship targets while rejecting cross-account/region scopes.
func IsTargetScopeAdmissible(intentScopeID, intentAccount, envScopeID, resourceAccount string) bool {
	if intentScopeID == "" || envScopeID == "" || envScopeID == intentScopeID {
		return true
	}
	if !SameAWSAccountRegionScope(intentScopeID, envScopeID) {
		return false
	}
	return intentAccount == "" || resourceAccount == intentAccount
}

// IndexTargetEnvelopes indexes decoded aws_resource envelopes into admissible vs
// foreign target indexes and records intent-scoped source UIDs when requested.
func IndexTargetEnvelopes(
	envelopes []facts.Envelope,
	intentScopeID string,
	intentAccount string,
	admissible *RelationshipTargetIndex,
	foreign *RelationshipTargetIndex,
	inIntentScopeUIDs map[string]bool,
	collectSource bool,
) ([]factdecode.QuarantinedFact, error) {
	var quarantined []factdecode.QuarantinedFact
	for _, env := range envelopes {
		if env.FactKind != cloud.AWSResourceFactKind || env.IsTombstone {
			continue
		}
		resource, err := schemadecode.DecodeAWSResource(env)
		if err != nil {
			if collectSource {
				q, ok, fatal := factdecode.PartitionDecodeFailures(env, err)
				if fatal != nil {
					return nil, fatal
				}
				if ok {
					quarantined = append(quarantined, q)
				}
			}
			continue
		}
		arn := strings.TrimSpace(payloadcore.DerefString(resource.ARN))
		resourceID := strings.TrimSpace(resource.ResourceID)
		if resourceID == "" {
			resourceID = arn
		}
		if resource.ResourceType == "" || resourceID == "" {
			continue
		}
		uid := CloudResourceUID(resource.AccountID, resource.Region, resource.ResourceType, resourceID)
		anchors := payloadcore.UniqueSortedStrings(resource.CorrelationAnchors)
		if collectSource && (intentScopeID == "" || env.ScopeID == "" || env.ScopeID == intentScopeID) {
			inIntentScopeUIDs[uid] = true
		}
		if IsTargetScopeAdmissible(intentScopeID, intentAccount, env.ScopeID, resource.AccountID) {
			admissible.Add(uid, arn, resourceID, anchors)
		} else {
			foreign.Add(uid, arn, resourceID, anchors)
		}
	}
	return quarantined, nil
}

// CollectSiblingTargetKeys gathers sorted target ARN and resource_id lookup
// keys referenced by valid relationships whose source lives in intentScopeID.
func CollectSiblingTargetKeys(
	localResourceEnvelopes []facts.Envelope,
	relationshipEnvelopes []facts.Envelope,
	intentScopeID string,
) []string {
	localIndex, _, err := BuildCloudResourceJoinIndex(localResourceEnvelopes)
	if err != nil {
		return nil
	}
	keySet := make(map[string]struct{}, len(relationshipEnvelopes)*2)
	for _, env := range relationshipEnvelopes {
		if env.FactKind != cloud.AWSRelationshipFactKind {
			continue
		}
		relationship, err := schemadecode.DecodeAWSRelationship(env)
		if err != nil || relationship.RelationshipType == "" {
			continue
		}
		sourceARN := payloadcore.DerefString(relationship.SourceARN)
		sourceID := relationship.SourceResourceID
		sourceUID, sourceOK := ResolveSource(localIndex, sourceARN, sourceID)
		if !sourceOK || !localIndex.ScopeInBounds(sourceUID, intentScopeID) {
			continue
		}
		if arn := strings.TrimSpace(payloadcore.DerefString(relationship.TargetARN)); arn != "" {
			keySet[arn] = struct{}{}
		}
		if rid := strings.TrimSpace(relationship.TargetResourceID); rid != "" {
			keySet[rid] = struct{}{}
		}
	}
	for _, env := range localResourceEnvelopes {
		if env.FactKind != cloud.AWSResourceFactKind || env.IsTombstone {
			continue
		}
		resource, err := schemadecode.DecodeAWSResource(env)
		if err != nil || resource.ResourceType != awsv1.ResourceTypeAutoScalingGroup {
			continue
		}
		resourceID := strings.TrimSpace(resource.ResourceID)
		if resourceID == "" {
			resourceID = strings.TrimSpace(payloadcore.DerefString(resource.ARN))
		}
		if resourceID == "" {
			continue
		}
		uid := CloudResourceUID(resource.AccountID, resource.Region, resource.ResourceType, resourceID)
		if !localIndex.ScopeInBounds(uid, intentScopeID) {
			continue
		}
		attrs, err := awsv1.DecodeResourceAutoScalingGroupAttributes(resource)
		if err != nil {
			continue
		}
		for _, instID := range attrs.InstanceIDs {
			if trimmed := strings.TrimSpace(instID); trimmed != "" {
				keySet[trimmed] = struct{}{}
			}
		}
	}
	if len(keySet) == 0 {
		return nil
	}
	keys := make([]string, 0, len(keySet))
	for k := range keySet {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
