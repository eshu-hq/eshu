// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package secgroup

import (
	"strings"

	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
)

func (t *lateralTopology) ingestSecurityGroup(env facts.Envelope, res awsv1.Resource, uid, resID string, nested map[string]any) {
	vpcID := payloadcore.PayloadString(nested, "vpc_id")
	if existing, ok := t.sgsByID[resID]; ok {
		if existing.vpcID == "" && vpcID != "" {
			existing.vpcID = vpcID
		}
		if existing.factID == "" {
			existing.factID = env.FactID
		}
		return
	}
	t.sgsByID[resID] = &lateralSGInfo{
		uid:       uid,
		accountID: res.AccountID,
		region:    res.Region,
		groupID:   resID,
		vpcID:     vpcID,
		factID:    env.FactID,
	}
}

func (t *lateralTopology) ingestOpenSearchDomain(env facts.Envelope, res awsv1.Resource, uid, resID string) error {
	osAttr, attrErr := awsv1.DecodeResourceOpenSearchDomainAttributes(res)
	if attrErr != nil {
		if q, f := t.recordQuarantine(env, attrErr); q || f != nil {
			return f
		}
	}
	authPosture := "unknown"
	if osAttr.FineGrainedAccessControlEnabled != nil {
		if *osAttr.FineGrainedAccessControlEnabled {
			authPosture = "fgac_enabled"
		} else {
			authPosture = "unauthenticated"
		}
	}
	node := t.upsertNode(uid, res.AccountID, res.Region, res.ResourceType, resID, authPosture, osAttr.VPCID, env.FactID)
	for _, sgRaw := range osAttr.SecurityGroupIDs {
		if sgID := extractSGID(sgRaw); sgID != "" {
			node.sgIDs[sgID] = struct{}{}
		}
	}
	t.osByIDOrARN[resID] = uid
	if arn := payloadcore.DerefStringTrimmed(res.ARN); arn != "" {
		t.osByIDOrARN[arn] = uid
	}
	return nil
}

func (t *lateralTopology) ingestVPCPeeringConnection(env facts.Envelope, res awsv1.Resource, uid, resID string, nested map[string]any) {
	info, ok := t.peeringsByID[resID]
	if !ok {
		info = &lateralPeeringInfo{
			uid:       uid,
			peeringID: resID,
			vpcs:      map[string]struct{}{},
		}
		t.peeringsByID[resID] = info
	}
	if state := strings.ToLower(strings.TrimSpace(payloadcore.DerefString(res.State))); info.state == "" && state != "" {
		info.state = state
	}
	if env.FactID != "" {
		info.factIDs = append(info.factIDs, env.FactID)
	}
	for _, key := range []string{"requester_vpc_id", "accepter_vpc_id"} {
		if v := payloadcore.PayloadString(nested, key); v != "" {
			info.vpcs[v] = struct{}{}
		}
	}
	for _, side := range []string{"requester", "accepter"} {
		if sideMap := payloadcore.PayloadMap(nested, side); sideMap != nil {
			if v := payloadcore.PayloadString(sideMap, "vpc_id"); v != "" {
				info.vpcs[v] = struct{}{}
			}
		}
	}
}

func (t *lateralTopology) ingestTGWAttachment(env facts.Envelope, res awsv1.Resource, resID string, nested map[string]any) {
	att := t.ensureTGWAttachment(res.AccountID, res.Region, resID)
	if tgwID := payloadcore.PayloadString(nested, "transit_gateway_id"); att.tgwID == "" && tgwID != "" {
		att.tgwID = tgwID
	}
	if vpcID := tgwAttachedVPC(nested); att.vpcID == "" && vpcID != "" {
		att.vpcID = vpcID
	}
	if state := strings.ToLower(strings.TrimSpace(payloadcore.DerefString(res.State))); att.state == "" && state != "" {
		att.state = state
	}
	if env.FactID != "" {
		att.factIDs = append(att.factIDs, env.FactID)
	}
}

func (t *lateralTopology) ingestVPCEndpoint(env facts.Envelope, res awsv1.Resource, uid, resID string, nested map[string]any) {
	state := strings.ToLower(strings.TrimSpace(payloadcore.DerefString(res.State)))
	if state == "deleted" || state == "failed" || state == "rejected" {
		return
	}
	vpcID := payloadcore.PayloadString(nested, "vpc_id")
	node := t.upsertNode(uid, res.AccountID, res.Region, res.ResourceType, resID, "unknown", vpcID, env.FactID)
	node.isVPCE = true
	node.vpceType = strings.TrimSpace(payloadcore.FirstNonBlank(
		payloadcore.PayloadString(nested, "vpc_endpoint_type"),
		payloadcore.PayloadString(nested, "endpoint_type"),
	))
	for _, sgRaw := range payloadcore.PayloadOrderedStrings(nested, "security_group_ids") {
		if sgID := extractSGID(sgRaw); sgID != "" {
			node.sgIDs[sgID] = struct{}{}
		}
	}
	t.vpceByID[resID] = uid
}

func tgwAttachedVPC(nested map[string]any) string {
	if !strings.EqualFold(payloadcore.PayloadString(nested, "resource_type"), "vpc") {
		return ""
	}
	return payloadcore.PayloadString(nested, "resource_id")
}
