// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ec2instance

import (
	"fmt"
	"sort"
	"strings"

	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
)

// ExtractEC2InstanceIdentityNodeRows projects aws_ec2_instance aws_resource
// fact envelopes (#5448) into deterministic CloudResource property-augment
// rows keyed by the canonical cloud_resource_uid. It never fabricates a row
// for an instance whose identity is incomplete (same empty-identity skip
// cloudResourceNodeRow applies), and it is scoped to ONLY the aws_ec2_instance
// resource_type — every other aws_resource fact is ignored here, exactly the
// inverse of cloudResourceNodeRow's exclusion.
//
// Rows carry only the disjoint ec2_identity_* namespace plus the top-level
// ami_id, display_name, launch_template_id, and autoscaling_group_name
// properties; they NEVER carry arn/resource_id/name/state or any other
// property the EC2 instance posture node materialization already owns. This
// is what makes the write safe to MERGE onto the same uid the posture path
// created: the two writers' SET clauses touch no property in common.
func ExtractEC2InstanceIdentityNodeRows(envelopes []facts.Envelope) ([]map[string]any, []factdecode.QuarantinedFact, error) {
	if len(envelopes) == 0 {
		return nil, nil, nil
	}

	var quarantined []factdecode.QuarantinedFact
	byUID := make(map[string]map[string]any, len(envelopes))
	for _, env := range envelopes {
		if env.FactKind != cloud.AWSResourceFactKind || env.IsTombstone {
			continue
		}
		row, uid, ok, err := ec2InstanceIdentityNodeRow(env)
		if err != nil {
			q, isQuarantine, fatal := factdecode.PartitionDecodeFailures(env, err)
			if fatal != nil {
				return nil, nil, fatal
			}
			if isQuarantine {
				quarantined = append(quarantined, q)
			}
			continue
		}
		if !ok {
			continue
		}
		// #5007 Stage 1 convention: the max-source_order_key contributor wins
		// within a scope generation, matching every other CloudResource
		// extractor's duplicate-uid resolution rule.
		if payloadcore.PreferMaxSourceOrderKey(byUID[uid], row) {
			byUID[uid] = row
		}
	}

	if len(byUID) == 0 {
		return nil, quarantined, nil
	}

	uids := make([]string, 0, len(byUID))
	for uid := range byUID {
		uids = append(uids, uid)
	}
	sort.Strings(uids)

	rows := make([]map[string]any, 0, len(uids))
	for _, uid := range uids {
		rows = append(rows, byUID[uid])
	}
	return rows, quarantined, nil
}

// ec2InstanceIdentityNodeRow builds one augment row from a decoded
// aws_ec2_instance aws_resource envelope. It returns ok=false for any
// resource_type other than aws_ec2_instance (this extractor's scope) or for an
// instance whose identity cannot form a stable uid.
func ec2InstanceIdentityNodeRow(env facts.Envelope) (map[string]any, string, bool, error) {
	resource, err := schemadecode.DecodeAWSResource(env)
	if err != nil {
		return nil, "", false, err
	}
	if resource.ResourceType != awsv1.ResourceTypeEC2Instance {
		return nil, "", false, nil
	}
	uid, ok := ec2InstanceIdentityUIDForResource(resource)
	if !ok {
		return nil, "", false, nil
	}

	attrs, err := awsv1.DecodeResourceEC2InstanceAttributes(resource)
	if err != nil {
		return nil, "", false, factdecode.AttributeShapeAsFactDecodeError(env.FactKind, err)
	}
	// Skip an instance when none of the disjoint identity augment fields are
	// observed: stamping empty strings onto the posture-owned CloudResource node
	// would fabricate empty-but-present properties (a `WHERE r.ami_id IS NOT NULL`
	// reader would falsely match it). A scope-wide retract-first still removes
	// any stale identity properties, so skipping the write row is the correct
	// absence, mirroring the uid-invalid skip.
	amiID := strings.TrimSpace(attrs.AMIID)
	displayName, launchTemplateID, asgName, extraErr := decodeEC2InstanceExtraIdentityAttributes(resource)
	if extraErr != nil {
		return nil, "", false, factdecode.AttributeShapeAsFactDecodeError(env.FactKind, extraErr)
	}
	if amiID == "" && displayName == "" && launchTemplateID == "" && asgName == "" {
		return nil, "", false, nil
	}

	// The row key is source_fact_id (the shared cross-domain provenance-key
	// convention every sibling writer's Cypher reads as row.source_fact_id);
	// the persisted graph property is the disjoint r.ec2_identity_source_fact_id.
	// Optional augment properties use nil when absent so Cypher SET leaves them
	// absent/null rather than stamping empty strings.
	row := map[string]any{
		"uid":                           uid,
		"ami_id":                        optionalStringOrNil(amiID),
		"display_name":                  optionalStringOrNil(displayName),
		"launch_template_id":            optionalStringOrNil(launchTemplateID),
		"autoscaling_group_name":        optionalStringOrNil(asgName),
		"source_fact_id":                env.FactID,
		payloadcore.SourceOrderKeyField: payloadcore.SourceOrderKey(env),
	}
	return row, uid, true, nil
}

// decodeEC2InstanceExtraIdentityAttributes extracts optional string identity
// attributes (display_name, launch_template_id, autoscaling_group_name) from
// resource.Attributes["attributes"]. Mirrors factschema nestedAttributes by
// supporting both map[string]any and map[string]string and failing with a
// typed attribute shape error whenever a present field is non-string so
// malformed inputs quarantine per-fact instead of silently dropping.
func decodeEC2InstanceExtraIdentityAttributes(resource awsv1.Resource) (displayName, launchTemplateID, asgName string, err error) {
	if len(resource.Attributes) == 0 {
		return "", "", "", nil
	}
	rawNested, exists := resource.Attributes["attributes"]
	if !exists || rawNested == nil {
		return "", "", "", nil
	}
	switch nested := rawNested.(type) {
	case map[string]any:
		if displayName, err = decodeOptionalStringAttr(nested, "display_name"); err != nil {
			return "", "", "", err
		}
		if launchTemplateID, err = decodeOptionalStringAttr(nested, "launch_template_id"); err != nil {
			return "", "", "", err
		}
		if asgName, err = decodeOptionalStringAttr(nested, "autoscaling_group_name"); err != nil {
			return "", "", "", err
		}
		return displayName, launchTemplateID, asgName, nil
	case map[string]string:
		return strings.TrimSpace(nested["display_name"]),
			strings.TrimSpace(nested["launch_template_id"]),
			strings.TrimSpace(nested["autoscaling_group_name"]),
			nil
	default:
		return "", "", "", fmt.Errorf("attributes: expected object, got %T", rawNested)
	}
}

func decodeOptionalStringAttr(attrs map[string]any, key string) (string, error) {
	raw, exists := attrs[key]
	if !exists || raw == nil {
		return "", nil
	}
	str, ok := raw.(string)
	if !ok {
		return "", fmt.Errorf("attributes.%s: expected string, got %T", key, raw)
	}
	return strings.TrimSpace(str), nil
}

func optionalStringOrNil(value string) any {
	if value == "" {
		return nil
	}
	return value
}

// ec2InstanceIdentityUIDForResource derives the stable CloudResource node uid
// from an already-decoded aws_ec2_instance aws_resource struct. It mirrors the
// reducer root's cloudResourceUIDForResource identity rules (resource_id with
// arn fallback, empty-identity rejection) inline because this family must never
// import its parent package, and the helper has only this one family consumer
// besides the root's workload slice — a hoist to cloudjoin would drag the
// staying root caller along for no family-substrate reason (issue #6061 hoist
// rule: hoist only substrate with 2+ family consumers).
func ec2InstanceIdentityUIDForResource(resource awsv1.Resource) (string, bool) {
	resourceID := resource.ResourceID
	if resourceID == "" {
		resourceID = payloadcore.DerefString(resource.ARN)
	}
	if resource.ResourceType == "" || resourceID == "" {
		return "", false
	}
	return cloudjoin.CloudResourceUID(resource.AccountID, resource.Region, resource.ResourceType, resourceID), true
}
