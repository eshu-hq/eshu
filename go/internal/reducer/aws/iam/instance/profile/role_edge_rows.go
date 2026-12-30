// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package profile

import (
	"sort"
	"strings"

	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
	"github.com/eshu-hq/eshu/go/internal/reducer/aws/endpoint/join"
	"github.com/eshu-hq/eshu/go/internal/reducer/aws/iam/policy"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/decode"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/payload"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/schema"
)

const (
	iamInstanceProfileRoleResourceTypeInstanceProfile = "aws_iam_instance_profile"
	iamInstanceProfileRoleRelationshipType            = string(edgetype.HasRole)
	iamInstanceProfileRoleModeARN                     = "arn"
)

const (
	iamInstanceProfileRoleSkipSourceUnresolved = "source_unresolved"
	iamInstanceProfileRoleSkipTargetUnresolved = "target_unresolved"
)

type iamInstanceProfileRoleEdgeTally struct {
	resolved map[string]int
	skipped  map[string]int
}

func newIAMInstanceProfileRoleEdgeTally() iamInstanceProfileRoleEdgeTally {
	return iamInstanceProfileRoleEdgeTally{
		resolved: make(map[string]int),
		skipped:  make(map[string]int),
	}
}

func (t iamInstanceProfileRoleEdgeTally) totalSkipped() int {
	total := 0
	for _, count := range t.skipped {
		total += count
	}
	return total
}

type iamRoleJoinIndex struct {
	byARN map[string]string
}

func buildIAMRoleJoinIndex(envelopes []facts.Envelope) (iamRoleJoinIndex, []decode.QuarantinedFact, error) {
	index := iamRoleJoinIndex{byARN: make(map[string]string, len(envelopes))}
	var quarantined []decode.QuarantinedFact
	for _, env := range envelopes {
		if env.FactKind != cloud.AWSResourceFactKind || env.IsTombstone {
			continue
		}
		resource, err := schema.DecodeAWSResource(env)
		if err != nil {
			q, ok, fatal := decode.PartitionDecodeFailures(env, err)
			if fatal != nil {
				return iamRoleJoinIndex{}, nil, fatal
			}
			if ok {
				quarantined = append(quarantined, q)
			}
			continue
		}
		if resource.ResourceType != policy.ResourceTypeRole {
			continue
		}
		arn := strings.TrimSpace(payload.DerefString(resource.ARN))
		resourceID := resource.ResourceID
		if resourceID == "" {
			resourceID = arn
		}
		if resourceID == "" {
			continue
		}
		uid := join.CloudResourceUID(resource.AccountID, resource.Region, policy.ResourceTypeRole, resourceID)
		if arn != "" {
			if _, exists := index.byARN[arn]; !exists {
				index.byARN[arn] = uid
			}
		}
		if resourceID != arn {
			if _, exists := index.byARN[resourceID]; !exists {
				index.byARN[resourceID] = uid
			}
		}
	}
	return index, quarantined, nil
}

func (i iamRoleJoinIndex) resolve(arn string) (string, bool) {
	uid, ok := i.byARN[strings.TrimSpace(arn)]
	return uid, ok
}

// ExtractIAMInstanceProfileRoleEdgeRows builds canonical HAS_ROLE edge rows from
// scanned IAM instance-profile aws_resource facts. The profile fact names role
// ARNs through role_arns, while target role nodes come from aws_iam_role
// aws_resource facts in the same generation. Resolution is exact ARN membership
// in a bounded in-memory index; unresolved roles are counted and never
// fabricated.
func ExtractIAMInstanceProfileRoleEdgeRows(
	envelopes []facts.Envelope,
) ([]map[string]any, iamInstanceProfileRoleEdgeTally, []decode.QuarantinedFact, error) {
	tally := newIAMInstanceProfileRoleEdgeTally()
	if len(envelopes) == 0 {
		return nil, tally, nil, nil
	}

	index, quarantined, err := buildIAMRoleJoinIndex(envelopes)
	if err != nil {
		return nil, tally, nil, err
	}

	type edgeKey struct {
		profile string
		role    string
	}
	seen := make(map[edgeKey]struct{}, len(envelopes))
	rows := make([]map[string]any, 0, len(envelopes))

	for _, env := range envelopes {
		if env.FactKind != cloud.AWSResourceFactKind || env.IsTombstone {
			continue
		}
		resource, err := schema.DecodeAWSResource(env)
		if err != nil {
			q, ok, fatal := decode.PartitionDecodeFailures(env, err)
			if fatal != nil {
				return nil, tally, nil, fatal
			}
			if ok {
				quarantined = append(quarantined, q)
			}
			continue
		}
		if resource.ResourceType != iamInstanceProfileRoleResourceTypeInstanceProfile {
			continue
		}

		// role_arns is a service-specific field on the instance-profile
		// aws_resource fact. The awscloud IAM scanner emitter
		// (awscloud.NewResourceEnvelope -> awsPayloadAttributes) nests every
		// scanner-provided attribute, including role_arns, one level deeper
		// under the decoded resource's Attributes["attributes"] map rather
		// than at Attributes' own top level (see #4633). Read through the typed
		// awsv1.DecodeResourceIAMInstanceProfileAttributes accessor (#4631): a
		// present-but-malformed role_arns entry is a decode failure the
		// extractor must quarantine, since a malformed ARN would otherwise
		// silently fail to resolve against the role index and just look like
		// an ordinary target_unresolved skip.
		instanceProfileAttrs, attrErr := awsv1.DecodeResourceIAMInstanceProfileAttributes(resource)
		if attrErr != nil {
			quarantined = append(quarantined, decode.QuarantinedAttributeShapeFact(env, attrErr))
			continue
		}
		roleARNs := instanceProfileAttrs.RoleARNs
		if len(roleARNs) == 0 {
			continue
		}

		profileUID, ok := iamInstanceProfileRoleProfileUID(resource)
		if !ok {
			tally.skipped[iamInstanceProfileRoleSkipSourceUnresolved]++
			continue
		}

		for _, roleARN := range roleARNs {
			roleUID, roleOK := index.resolve(roleARN)
			if !roleOK {
				tally.skipped[iamInstanceProfileRoleSkipTargetUnresolved]++
				continue
			}
			key := edgeKey{profile: profileUID, role: roleUID}
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}

			tally.resolved[iamInstanceProfileRoleModeARN]++
			rows = append(rows, map[string]any{
				"profile_uid":       profileUID,
				"role_uid":          roleUID,
				"relationship_type": iamInstanceProfileRoleRelationshipType,
				"resolution_mode":   iamInstanceProfileRoleModeARN,
			})
		}
	}

	if len(rows) == 0 {
		return nil, tally, quarantined, nil
	}

	sort.Slice(rows, func(a, b int) bool {
		left := payload.AnyToString(rows[a]["profile_uid"]) + "->" + payload.AnyToString(rows[a]["role_uid"])
		right := payload.AnyToString(rows[b]["profile_uid"]) + "->" + payload.AnyToString(rows[b]["role_uid"])
		return left < right
	})
	return rows, tally, quarantined, nil
}

func iamInstanceProfileRoleProfileUID(resource awsv1.Resource) (string, bool) {
	arn := payload.DerefString(resource.ARN)
	resourceID := resource.ResourceID
	if resourceID == "" {
		resourceID = arn
	}
	if resourceID == "" {
		return "", false
	}
	return join.CloudResourceUID(resource.AccountID, resource.Region, iamInstanceProfileRoleResourceTypeInstanceProfile, resourceID), true
}
