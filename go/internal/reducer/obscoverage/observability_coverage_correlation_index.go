// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package obscoverage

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

// Coverage signal classes (issue #391). They map the AWS-native observability
// objects to the issue's dashboard/monitor/scrape/rule/pipeline/alert vocabulary
// and form a bounded, stable metric dimension.
const (
	coverageSignalAlarm          = "alarm"
	coverageSignalCompositeAlarm = "composite_alarm"
	coverageSignalDashboard      = "dashboard"
	coverageSignalLogGroup       = "log_group"
	coverageSignalTraceSampling  = "trace_sampling"
)

// Observability object resource types on main that PR1 correlates. Each maps to
// one coverage signal class.
var observabilityResourceSignals = map[string]string{
	"aws_cloudwatch_alarm":           coverageSignalAlarm,
	"aws_cloudwatch_composite_alarm": coverageSignalCompositeAlarm,
	"aws_cloudwatch_dashboard":       coverageSignalDashboard,
	"aws_cloudwatch_logs_log_group":  coverageSignalLogGroup,
	"aws_xray_sampling_rule":         coverageSignalTraceSampling,
	"aws_xray_group":                 coverageSignalTraceSampling,
}

// Observability relationship types that carry a coverage target (alarm→resource
// via metric dimension, X-Ray rule→service by name).
const (
	relAlarmObservesMetric = "cloudwatch_alarm_observes_metric"
	relXRayMatchesService  = "xray_sampling_rule_matches_service"
)

// Resolution modes for observability coverage target matches (issue #391). They
// mirror the AWS relationship edge join_mode enum (issue #805) so the durable
// fact records which identity path matched: a target's ARN, its bare resource
// id, or one of its published correlation anchors.
const (
	coverageResolutionARN               = reducercontract.JoinModeARN
	coverageResolutionBareID            = reducercontract.JoinModeBareID
	coverageResolutionCorrelationAnchor = reducercontract.JoinModeCorrelationAnchor
)

// observabilityTargetIndex resolves a monitored resource identity to the uid(s)
// of materialized CloudResource nodes. It is built once per scope generation
// from the non-observability aws_resource facts so target resolution is O(1) per
// edge — no per-edge graph round trip, no N+1 (the #805 §5.1 bounded join).
//
// A key can resolve to multiple uids (a dimension value that is non-unique
// across regions/accounts in scope); those keys yield an ambiguous outcome and
// never an exact pick. Tombstoned-only matches surface as stale.
type observabilityTargetIndex struct {
	byKey map[string]map[string]targetResource // identity key -> uid -> resource
}

// targetResource is one monitored CloudResource candidate. resolutionMode records
// which identity path (ARN / bare id / correlation anchor) registered this entry
// so an exact pick can report the join mode that actually matched rather than a
// hardcoded value. sibling marks a candidate replayed from another scope in the
// same (account_id, region): it may resolve coverage, but the gap pass never
// emits findings for it because this scope does not own it.
type targetResource struct {
	uid            string
	resourceType   string
	tombstone      bool
	sibling        bool
	resolutionMode string
}

// observabilityObject is one observability source object (alarm, dashboard, log
// group, X-Ray rule) discovered as an aws_resource fact.
type observabilityObject struct {
	ref          string
	uid          string
	signal       string
	resourceType string
	factID       string
}

// coverageRelationship is one observability aws_relationship fact, pre-extracted
// into the fields the classifier needs.
type coverageRelationship struct {
	factID           string
	relationshipType string
	sourceRef        string
	targetKeys       []string
	serviceRef       string
}

// observabilityCoverageIndex is the bounded in-memory model the classifier reads.
type observabilityCoverageIndex struct {
	targets      observabilityTargetIndex
	objectsByRef map[string]observabilityObject
	objectOrder  []string
	relsBySource map[string][]coverageRelationship
}

// buildObservabilityCoverageIndex partitions the scope generation's facts into
// monitored-target resources, observability objects, and coverage relationships.
// Each aws_resource and aws_relationship fact is decoded through the factschema
// seam, so a payload missing a required identity field dead-letters
// (input_invalid); verb-specific and service-specific fields are read from the
// decoded struct's Attributes pass-through, never the raw envelope payload.
func buildObservabilityCoverageIndex(envelopes []facts.Envelope) (observabilityCoverageIndex, []factdecode.QuarantinedFact, error) {
	index := observabilityCoverageIndex{
		targets:      observabilityTargetIndex{byKey: make(map[string]map[string]targetResource)},
		objectsByRef: make(map[string]observabilityObject),
		relsBySource: make(map[string][]coverageRelationship),
	}
	var quarantined []factdecode.QuarantinedFact
	for _, env := range envelopes {
		switch env.FactKind {
		case cloud.AWSResourceFactKind:
			resource, err := schemadecode.DecodeAWSResource(env)
			if err != nil {
				q, isQuarantine, fatal := factdecode.PartitionDecodeFailures(env, err)
				if fatal != nil {
					return observabilityCoverageIndex{}, nil, fatal
				}
				if isQuarantine {
					quarantined = append(quarantined, q)
				}
				continue
			}
			index.ingestResource(resource, env.FactID, env.IsTombstone)
		case cloud.AWSRelationshipFactKind:
			relationship, err := schemadecode.DecodeAWSRelationship(env)
			if err != nil {
				q, isQuarantine, fatal := factdecode.PartitionDecodeFailures(env, err)
				if fatal != nil {
					return observabilityCoverageIndex{}, nil, fatal
				}
				if isQuarantine {
					quarantined = append(quarantined, q)
				}
				continue
			}
			if attrErr := index.ingestRelationship(relationship, env.FactID); attrErr != nil {
				quarantined = append(quarantined, factdecode.QuarantinedAttributeShapeFact(env, attrErr))
			}
		}
	}
	sort.Strings(index.objectOrder)
	return index, quarantined, nil
}

// buildObservabilityCoverageIndexWithSiblings builds the coverage index from
// scope-local envelopes plus sibling-service targets replayed from other
// scopes in the same (account_id, region) (#12977). Siblings are ingested
// strictly as target-only candidates: a sibling observability object (log
// group, X-Ray group, ...) is skipped, never promoted into this scope's
// objects, and an undecodable sibling envelope is dropped silently — its own
// scope already quarantined it, so re-quarantining it here would attribute a
// foreign malformed fact to this scope. The returned quarantine slice covers
// local envelopes only.
func buildObservabilityCoverageIndexWithSiblings(
	local []facts.Envelope,
	siblings []facts.Envelope,
) (observabilityCoverageIndex, []factdecode.QuarantinedFact, error) {
	index, quarantined, err := buildObservabilityCoverageIndex(local)
	if err != nil {
		return observabilityCoverageIndex{}, nil, err
	}
	for _, env := range siblings {
		if env.FactKind != cloud.AWSResourceFactKind {
			continue
		}
		resource, err := schemadecode.DecodeAWSResource(env)
		if err != nil {
			continue
		}
		if _, isObservabilityObject := observabilityResourceSignals[resource.ResourceType]; isObservabilityObject {
			continue
		}
		index.ingestSiblingTargetResource(resource, env.IsTombstone)
	}
	return index, quarantined, nil
}

func (index *observabilityCoverageIndex) ingestResource(resource awsv1.Resource, factID string, tombstone bool) {
	if resource.ResourceType == "" {
		return
	}
	if signal, ok := observabilityResourceSignals[resource.ResourceType]; ok {
		// A tombstoned observability object (a deleted alarm/dashboard/rule) is no
		// longer live coverage. Ingesting it would let a stale relationship fact
		// classify a monitored target as exact/covered and overstate current
		// coverage, so tombstoned observability objects never enter the index. The
		// uncovered target then surfaces correctly as a gap.
		if tombstone {
			return
		}
		index.ingestObservabilityObject(resource, factID, signal)
		return
	}
	index.ingestTargetResource(resource, tombstone)
}

func (index *observabilityCoverageIndex) ingestObservabilityObject(resource awsv1.Resource, factID, signal string) {
	arn := payloadcore.DerefString(resource.ARN)
	resourceID := resource.ResourceID
	ref := payloadcore.FirstNonBlank(arn, resourceID)
	if ref == "" {
		return
	}
	uid := payloadcore.CloudResourceUID(
		resource.AccountID,
		resource.Region,
		resource.ResourceType,
		payloadcore.FirstNonBlank(resourceID, arn),
	)
	if _, exists := index.objectsByRef[ref]; !exists {
		index.objectOrder = append(index.objectOrder, ref)
	}
	index.objectsByRef[ref] = observabilityObject{
		ref:          ref,
		uid:          uid,
		signal:       signal,
		resourceType: resource.ResourceType,
		factID:       factID,
	}
}

func (index *observabilityCoverageIndex) ingestTargetResource(resource awsv1.Resource, tombstone bool) {
	index.ingestTargetResourceWithOrigin(resource, tombstone, false)
}

// ingestSiblingTargetResource registers one sibling-scope target candidate.
// It shares the local identity-key registration exactly; only the sibling
// flag differs, so coverage resolution treats both uniformly while the gap
// pass can tell them apart.
func (index *observabilityCoverageIndex) ingestSiblingTargetResource(resource awsv1.Resource, tombstone bool) {
	index.ingestTargetResourceWithOrigin(resource, tombstone, true)
}

func (index *observabilityCoverageIndex) ingestTargetResourceWithOrigin(resource awsv1.Resource, tombstone, sibling bool) {
	arn := payloadcore.DerefString(resource.ARN)
	resourceID := resource.ResourceID
	if resourceID == "" {
		resourceID = arn
	}
	if resourceID == "" {
		return
	}
	uid := payloadcore.CloudResourceUID(resource.AccountID, resource.Region, resource.ResourceType, resourceID)
	for _, ident := range targetIdentityKeys(arn, resourceID, resource.CorrelationAnchors) {
		index.targets.add(ident.key, targetResource{
			uid:            uid,
			resourceType:   resource.ResourceType,
			tombstone:      tombstone,
			sibling:        sibling,
			resolutionMode: ident.mode,
		})
	}
}

// targetIdentity is one identity key for a monitored resource paired with the
// resolution mode it represents (ARN, bare id, or correlation anchor).
type targetIdentity struct {
	key  string
	mode string
}

// targetIdentityKeys returns the identity keys an observability relationship can
// use to resolve this resource — its ARN, its bare resource id, and its
// published correlation anchors — each tagged with the resolution mode it
// represents. Keys are the same precise identities the #805 join index uses so
// resolution stays exact and the matched join mode is preserved on the fact. The
// correlation anchors come from the decoded aws_resource struct, not the raw
// payload.
func targetIdentityKeys(arn, resourceID string, correlationAnchors []string) []targetIdentity {
	var idents []targetIdentity
	if trimmed := strings.TrimSpace(arn); trimmed != "" {
		idents = append(idents, targetIdentity{key: trimmed, mode: coverageResolutionARN})
	}
	if trimmed := strings.TrimSpace(resourceID); trimmed != "" {
		idents = append(idents, targetIdentity{key: trimmed, mode: coverageResolutionBareID})
	}
	for _, anchor := range correlationAnchors {
		if trimmed := strings.TrimSpace(anchor); trimmed != "" {
			idents = append(idents, targetIdentity{key: trimmed, mode: coverageResolutionCorrelationAnchor})
		}
	}
	return idents
}

// add registers one identity key for a resource. When the same uid is reachable
// through multiple key classes, the more specific mode wins (ARN over bare id
// over anchor) so an exact match reports the strongest identity that matched.
// A local registration always wins over a sibling replay of the same uid
// regardless of mode: the same physical resource can appear both locally (for
// example when the intent scope is the unsliced parent) and replayed from a
// service slice, and gap ownership follows the scope that owns the fact.
func (i observabilityTargetIndex) add(key string, resource targetResource) {
	key = strings.TrimSpace(key)
	if key == "" {
		return
	}
	bucket, ok := i.byKey[key]
	if !ok {
		bucket = make(map[string]targetResource)
		i.byKey[key] = bucket
	}
	if existing, dup := bucket[resource.uid]; dup {
		if existing.sibling != resource.sibling {
			if !resource.sibling {
				bucket[resource.uid] = resource
			}
			return
		}
		if coverageResolutionRank(existing.resolutionMode) <= coverageResolutionRank(resource.resolutionMode) {
			return
		}
	}
	bucket[resource.uid] = resource
}

// coverageResolutionRank orders resolution modes from most to least specific so
// add can keep the strongest mode when one key string is registered for a uid
// under more than one class. Lower rank is more specific.
func coverageResolutionRank(mode string) int {
	switch mode {
	case coverageResolutionARN:
		return 0
	case coverageResolutionBareID:
		return 1
	case coverageResolutionCorrelationAnchor:
		return 2
	default:
		return 3
	}
}

// ingestRelationship indexes one coverage relationship fact. It returns a
// non-nil error only when the verb-specific typed attribute decode
// (DecodeRelationshipCloudWatchAlarmObservesMetricAttributes or
// DecodeRelationshipXRaySamplingRuleMatchesServiceAttributes) rejects a
// present-but-malformed field; the caller quarantines the fact rather than
// silently indexing it with a missing dimension/service-name signal, which
// would understate coverage rather than surface the bad fact.
func (index *observabilityCoverageIndex) ingestRelationship(relationship awsv1.Relationship, factID string) error {
	source := payloadcore.FirstNonBlank(payloadcore.DerefString(relationship.SourceARN), relationship.SourceResourceID)
	if source == "" {
		return nil
	}
	rel := coverageRelationship{
		factID:           factID,
		relationshipType: relationship.RelationshipType,
		sourceRef:        source,
	}
	switch relationship.RelationshipType {
	case relAlarmObservesMetric:
		// The verb-specific dimension summary lives in the decoded relationship's
		// Attributes pass-through (the nested "attributes" object), not a named
		// identity field.
		keys, err := alarmDimensionTargetKeys(relationship)
		if err != nil {
			return err
		}
		rel.targetKeys = keys
	case relXRayMatchesService:
		serviceRef, err := relationshipServiceRef(relationship)
		if err != nil {
			return err
		}
		rel.serviceRef = serviceRef
	default:
		// Only resource-bearing coverage relationships are indexed in PR1. The
		// alarm→SNS paging fan-out targets an SNS topic, not a monitored resource,
		// so it carries no coverage edge and is skipped.
		return nil
	}
	index.relsBySource[source] = append(index.relsBySource[source], rel)
	return nil
}

// alarmDimensionTargetKeys extracts the resource identity from a
// cloudwatch_alarm_observes_metric fact's redacted dimension summary. AWS system
// dimension values (InstanceId, FunctionName, DBInstanceIdentifier, …) are the
// bare resource id of the monitored CloudResource and are not redacted;
// customer-tag dimension values were redacted at the scanner and contribute
// nothing. An alarm whose dimensions resolve to nothing is a metric-name-only
// signal and is rejected by the classifier.
func alarmDimensionTargetKeys(relationship awsv1.Relationship) ([]string, error) {
	decoded, err := awsv1.DecodeRelationshipCloudWatchAlarmObservesMetricAttributes(relationship)
	if err != nil {
		return nil, err
	}
	var keys []string
	for _, dim := range decoded.Dimensions {
		value := strings.TrimSpace(dim.Value)
		if value == "" {
			continue
		}
		keys = append(keys, value)
	}
	return keys, nil
}

func relationshipServiceRef(relationship awsv1.Relationship) (string, error) {
	decoded, err := awsv1.DecodeRelationshipXRaySamplingRuleMatchesServiceAttributes(relationship)
	if err != nil {
		return "", err
	}
	return decoded.ServiceName, nil
}

// resolve returns the active and tombstoned-only resource matches for a key set.
// A key that maps to multiple active uids is the ambiguity signal; the caller
// decides the outcome.
func (i observabilityTargetIndex) resolve(keys []string) (active map[string]targetResource, tombstoned map[string]targetResource) {
	active = make(map[string]targetResource)
	tombstoned = make(map[string]targetResource)
	for _, key := range keys {
		bucket, ok := i.byKey[strings.TrimSpace(key)]
		if !ok {
			continue
		}
		for uid, resource := range bucket {
			if resource.tombstone {
				if _, live := active[uid]; !live {
					tombstoned[uid] = resource
				}
				continue
			}
			active[uid] = resource
			delete(tombstoned, uid)
		}
	}
	return active, tombstoned
}
