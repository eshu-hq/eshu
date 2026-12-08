// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"sort"
	"strings"

	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	"github.com/eshu-hq/eshu/go/internal/reducer/ec2instance"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
)

func collectCloudCandidates(envelopes []facts.Envelope) ([]cloudCandidate, bool, int, []factdecode.QuarantinedFact, error) {
	byUID := make(map[string]cloudCandidate, len(envelopes))
	bestOrderRow := make(map[string]map[string]any, len(envelopes))
	var ec2Envelopes []facts.Envelope
	var quarantined []factdecode.QuarantinedFact
	skipped := 0

	for _, env := range envelopes {
		switch env.FactKind {
		case cloud.EC2InstancePostureFactKind:
			if env.IsTombstone {
				skipped++
				continue
			}
			ec2Envelopes = append(ec2Envelopes, env)
		case cloud.AWSResourceFactKind:
			if env.IsTombstone {
				skipped++
				continue
			}
			resource, err := schemadecode.DecodeAWSResource(env)
			if err != nil {
				q, isQuarantined, fatal := factdecode.PartitionDecodeFailures(env, err)
				if fatal != nil {
					return nil, false, 0, nil, fatal
				}
				if isQuarantined {
					quarantined = append(quarantined, q)
				}
				continue
			}
			if resource.ResourceType == awsv1.ResourceTypeEC2Instance {
				continue
			}
			arn := strings.TrimSpace(payloadcore.DerefString(resource.ARN))
			resourceID := strings.TrimSpace(resource.ResourceID)
			if resourceID == "" {
				resourceID = arn
			}
			if resource.ResourceType == "" || resourceID == "" || arn == "" {
				skipped++
				continue
			}
			uid := cloudjoin.CloudResourceUID(resource.AccountID, resource.Region, resource.ResourceType, resourceID)
			orderRow := map[string]any{
				payloadcore.SourceOrderKeyField: payloadcore.SourceOrderKey(env),
				"source_fact_id":                env.FactID,
			}
			if payloadcore.PreferMaxSourceOrderKey(bestOrderRow[uid], orderRow) {
				bestOrderRow[uid] = orderRow
				name := strings.TrimSpace(payloadcore.DerefString(resource.Name))
				var copiedTags map[string]string
				if resource.Tags != nil && len(*resource.Tags) > 0 {
					copiedTags = make(map[string]string, len(*resource.Tags))
					for k, v := range *resource.Tags {
						copiedTags[k] = v
					}
				}
				byUID[uid] = cloudCandidate{
					TargetUID:            uid,
					ARN:                  arn,
					ResourceID:           resourceID,
					Name:                 name,
					ResourceType:         resource.ResourceType,
					Tags:                 copiedTags,
					PhysicalAnchorHashes: collectPhysicalAnchorHashes(arn, resourceID, name, resource.CorrelationAnchors),
					SourceOrderKey:       payloadcore.AnyToString(orderRow[payloadcore.SourceOrderKeyField]),
				}
			}
		}
	}

	if len(ec2Envelopes) > 0 {
		ec2Rows, _, ec2Quarantined, err := ec2instance.ExtractEC2InstanceNodeRowsWithSkips(ec2Envelopes)
		if err != nil {
			return nil, true, 0, nil, err
		}
		quarantined = append(quarantined, ec2Quarantined...)
		for _, row := range ec2Rows {
			uid := strings.TrimSpace(payloadcore.AnyToString(row["uid"]))
			arn := strings.TrimSpace(payloadcore.AnyToString(row["arn"]))
			if uid == "" || arn == "" {
				skipped++
				continue
			}
			if _, exists := byUID[uid]; !exists {
				byUID[uid] = cloudCandidate{
					TargetUID:      uid,
					ARN:            arn,
					ResourceType:   payloadcore.AnyToString(row["resource_type"]),
					SourceOrderKey: payloadcore.AnyToString(row[payloadcore.SourceOrderKeyField]),
				}
			}
		}
	}

	uids := make([]string, 0, len(byUID))
	for uid := range byUID {
		uids = append(uids, uid)
	}
	sort.Strings(uids)

	candidates := make([]cloudCandidate, 0, len(uids))
	for _, uid := range uids {
		candidates = append(candidates, byUID[uid])
	}
	return candidates, len(ec2Envelopes) > 0, skipped, quarantined, nil
}

func distinctSortedCandidateARNs(candidates []cloudCandidate) []string {
	if len(candidates) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(candidates))
	for _, c := range candidates {
		if c.ARN != "" {
			seen[c.ARN] = struct{}{}
		}
	}
	arns := make([]string, 0, len(seen))
	for arn := range seen {
		arns = append(arns, arn)
	}
	sort.Strings(arns)
	return arns
}

func indexStateMatchesByARN(matches []ActiveStateARNMatch) map[string][]ActiveStateARNMatch {
	byARN := make(map[string][]ActiveStateARNMatch, len(matches))
	seen := make(map[string]struct{}, len(matches))
	for _, match := range matches {
		arn := strings.TrimSpace(match.ARN)
		scopeID := strings.TrimSpace(match.StateScopeID)
		lineage := strings.TrimSpace(match.Lineage)
		address := strings.TrimSpace(match.Address)
		if arn == "" || scopeID == "" || address == "" {
			continue
		}
		dedupeKey := arn + "\x00" + scopeID + "\x00" + lineage + "\x00" + address
		if _, exists := seen[dedupeKey]; exists {
			continue
		}
		seen[dedupeKey] = struct{}{}
		match.ARN = arn
		match.StateScopeID = scopeID
		match.Lineage = lineage
		match.Address = address
		byARN[arn] = append(byARN[arn], match)
	}
	return byARN
}

func buildAppliedAsRows(
	candidates []cloudCandidate,
	skippedCount int,
	matchesByARN map[string][]ActiveStateARNMatch,
) ([]map[string]any, tfstateCloudTally) {
	tally := tfstateCloudTally{skipped: skippedCount}
	rows := make([]map[string]any, 0, len(candidates))

	for _, c := range candidates {
		matches := matchesByARN[c.ARN]
		switch len(matches) {
		case 0:
			tally.unmanaged++
		case 1:
			m := matches[0]
			sourceUID := terraformStateResourceUID(m.StateScopeID, m.Lineage, m.Address)
			resourceType := strings.TrimSpace(m.ResourceType)
			if resourceType == "" {
				resourceType = strings.TrimSpace(c.ResourceType)
			}
			rows = append(rows, map[string]any{
				"source_uid":        sourceUID,
				"target_uid":        c.TargetUID,
				"relationship_type": "APPLIED_AS",
				"resolution_mode":   "arn_exact",
				"resource_type":     resourceType,
			})
			tally.materialized++
		default:
			// Exact-only promotion: more than one active state scope or address
			// claiming the same ARN emits zero APPLIED_AS edges.
			tally.ambiguous++
		}
	}

	sort.Slice(rows, func(i, j int) bool {
		li := payloadcore.AnyToString(rows[i]["source_uid"]) + "\x00" + payloadcore.AnyToString(rows[i]["target_uid"])
		lj := payloadcore.AnyToString(rows[j]["source_uid"]) + "\x00" + payloadcore.AnyToString(rows[j]["target_uid"])
		return li < lj
	})
	return rows, tally
}

func terraformStateResourceUID(stateScopeID, lineage, address string) string {
	return facts.StableID("TerraformStateCanonicalNode", map[string]any{
		"kind":    "resource",
		"scope":   stateScopeID,
		"lineage": lineage,
		"key":     address,
	})
}
