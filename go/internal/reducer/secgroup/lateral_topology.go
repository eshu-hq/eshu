// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package secgroup

import (
	"net/netip"
	"sort"
	"strings"

	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
)

func (t *lateralTopology) ingestRelationship(env facts.Envelope) error {
	rel, err := schemadecode.DecodeAWSRelationship(env)
	if err != nil {
		if q, f := t.recordQuarantine(env, err); q || f != nil {
			return f
		}
		return nil
	}
	src := strings.TrimSpace(rel.SourceResourceID)
	dst := strings.TrimSpace(rel.TargetResourceID)
	nested := payloadcore.PayloadMap(rel.Attributes, "attributes")

	switch rel.RelationshipType {
	case "ec2_network_interface_attached_to_resource":
		if src != "" {
			if target := payloadcore.FirstNonBlank(dst, payloadcore.DerefStringTrimmed(rel.TargetARN)); target != "" {
				t.eniToHost[src] = target
			}
			t.eniFactIDs[src] = append(t.eniFactIDs[src], env.FactID)
		}
	case "ec2_network_interface_uses_security_group":
		if sgID := extractSGID(dst); src != "" && sgID != "" {
			t.eniToSGs[src] = append(t.eniToSGs[src], sgID)
			t.eniFactIDs[src] = append(t.eniFactIDs[src], env.FactID)
		}
	case "ec2_network_interface_in_vpc":
		if src != "" && dst != "" && t.eniToVPC[src] == "" {
			t.eniToVPC[src] = dst
		}
	case "ec2_security_group_in_vpc":
		if src != "" && dst != "" {
			if sg, ok := t.sgsByID[src]; ok {
				if sg.vpcID == "" {
					sg.vpcID = dst
				}
			} else {
				t.sgsByID[src] = &lateralSGInfo{
					uid:       cloudjoin.CloudResourceUID(rel.AccountID, rel.Region, awsv1.ResourceTypeEC2SecurityGroup, src),
					accountID: rel.AccountID,
					region:    rel.Region,
					groupID:   src,
					vpcID:     dst,
					factID:    env.FactID,
				}
			}
		}
	case "rds_db_instance_uses_security_group", "rds_db_cluster_uses_security_group":
		if node := t.findNodeByAny(t.rdsByIDOrARN, src, payloadcore.DerefStringTrimmed(rel.SourceARN)); node != nil {
			sgID := extractSGID(payloadcore.FirstNonBlank(payloadcore.PayloadString(nested, "security_group_id"), dst))
			if sgID != "" {
				node.sgIDs[sgID] = struct{}{}
				node.factIDs = append(node.factIDs, env.FactID)
			}
		}
	case "rds_db_instance_in_subnet_group", "rds_db_cluster_in_subnet_group":
		if node := t.findNodeByAny(t.rdsByIDOrARN, src, payloadcore.DerefStringTrimmed(rel.SourceARN)); node != nil {
			sbg := payloadcore.FirstNonBlank(payloadcore.PayloadString(nested, "db_subnet_group_name"), dst)
			if node.subnetGroupName == "" && sbg != "" {
				node.subnetGroupName = sbg
			}
		}
	case "opensearch_domain_in_vpc":
		if node := t.findNodeByAny(t.osByIDOrARN, src, payloadcore.DerefStringTrimmed(rel.SourceARN)); node != nil {
			vpcID := payloadcore.FirstNonBlank(payloadcore.PayloadString(nested, "vpc_id"), dst)
			if node.vpcID == "" && vpcID != "" {
				node.vpcID = vpcID
			}
		}
	case "opensearch_domain_uses_security_group":
		if node := t.findNodeByAny(t.osByIDOrARN, src, payloadcore.DerefStringTrimmed(rel.SourceARN)); node != nil {
			sgID := extractSGID(payloadcore.FirstNonBlank(payloadcore.PayloadString(nested, "security_group_id"), dst))
			if sgID != "" {
				node.sgIDs[sgID] = struct{}{}
				node.factIDs = append(node.factIDs, env.FactID)
			}
		}
	case "vpc_peering_connects_vpc":
		if src != "" && dst != "" {
			info, ok := t.peeringsByID[src]
			if !ok {
				info = &lateralPeeringInfo{
					uid:       cloudjoin.CloudResourceUID(rel.AccountID, rel.Region, awsv1.ResourceTypeVPCPeeringConnection, src),
					peeringID: src,
					vpcs:      map[string]struct{}{},
				}
				t.peeringsByID[src] = info
			}
			info.vpcs[dst] = struct{}{}
			info.factIDs = append(info.factIDs, env.FactID)
		}
	case "vpc_endpoint_in_vpc":
		if node := t.nodesByUID[t.vpceByID[src]]; node != nil {
			if node.vpcID == "" && dst != "" {
				node.vpcID = dst
			}
		}
	case "transit_gateway_attachment_to_transit_gateway":
		if src != "" && dst != "" {
			att := t.ensureTGWAttachment(rel.AccountID, rel.Region, src)
			if att.tgwID == "" {
				att.tgwID = dst
			}
			att.factIDs = append(att.factIDs, env.FactID)
			if t.tgwUIDsByID[dst] == "" {
				t.tgwUIDsByID[dst] = cloudjoin.CloudResourceUID(rel.AccountID, rel.Region, awsv1.ResourceTypeEC2TransitGateway, dst)
			}
		}
	case "transit_gateway_attachment_to_vpc":
		if src != "" && dst != "" {
			att := t.ensureTGWAttachment(rel.AccountID, rel.Region, src)
			if att.vpcID == "" {
				att.vpcID = dst
			}
			att.factIDs = append(att.factIDs, env.FactID)
		}
	}
	return nil
}

func (t *lateralTopology) ensureTGWAttachment(acct, region, attID string) *lateralTGWAttachmentInfo {
	if existing, ok := t.tgwAttachByID[attID]; ok {
		return existing
	}
	info := &lateralTGWAttachmentInfo{
		uid:          cloudjoin.CloudResourceUID(acct, region, awsv1.ResourceTypeEC2TransitGatewayAttachment, attID),
		attachmentID: attID,
	}
	t.tgwAttachByID[attID] = info
	return info
}

func (t *lateralTopology) findNodeByAny(index map[string]string, keys ...string) *lateralNode {
	for _, k := range keys {
		if k == "" {
			continue
		}
		if uid, ok := index[k]; ok {
			if node, exists := t.nodesByUID[uid]; exists {
				return node
			}
		}
	}
	return nil
}

func (t *lateralTopology) ingestRules(ruleEnvs []facts.Envelope) error {
	for _, env := range ruleEnvs {
		rule, err := schemadecode.DecodeAWSSecurityGroupRule(env)
		if err != nil {
			if q, f := t.recordQuarantine(env, err); q || f != nil {
				return f
			}
			continue
		}
		groupID := strings.TrimSpace(rule.GroupID)
		direction := strings.ToLower(strings.TrimSpace(rule.Direction))
		sourceKind := strings.TrimSpace(rule.SourceKind)
		sourceValue := strings.TrimSpace(rule.SourceValue)
		if groupID == "" || sourceKind == "" || sourceKind == securityGroupRuleSourceUnknown {
			t.skipped++
			continue
		}
		sgUID := cloudjoin.CloudResourceUID(rule.AccountID, rule.Region, awsv1.ResourceTypeEC2SecurityGroup, groupID)
		if sgInfo, ok := t.sgsByID[groupID]; ok && sgInfo.uid != "" {
			sgUID = sgInfo.uid
		}
		fromPort := normalizeSecurityGroupRulePort(int32PtrToAny(rule.FromPort))
		toPort := normalizeSecurityGroupRulePort(int32PtrToAny(rule.ToPort))
		ruleUID := securityGroupRuleUIDFromTokens(sgUID, rule.Direction, rule.IPProtocol, fromPort, toPort, sourceKind, sourceValue)
		proto := normalizeRuleProtocol(rule.IPProtocol)
		pFrom, pTo := normalizeRulePorts(rule.FromPort, rule.ToPort, proto)

		ev := evaluatedSGRule{
			factID:      env.FactID,
			ruleUID:     ruleUID,
			sgUID:       sgUID,
			groupID:     groupID,
			accountID:   strings.TrimSpace(rule.AccountID),
			region:      strings.TrimSpace(rule.Region),
			direction:   direction,
			protocol:    proto,
			fromPort:    pFrom,
			toPort:      pTo,
			sourceKind:  sourceKind,
			sourceValue: sourceValue,
		}
		if sourceKind == securityGroupRuleSourceCIDRIPv4 || sourceKind == securityGroupRuleSourceCIDRIPv6 {
			p, ok := parseCIDRPrefix(sourceValue)
			if !ok {
				t.skipped++
				continue
			}
			ev.cidrPrefix = p
			ev.hasCIDR = true
		}
		switch direction {
		case "egress":
			t.egressBySG[groupID] = append(t.egressBySG[groupID], ev)
		case "ingress":
			t.ingressBySG[groupID] = append(t.ingressBySG[groupID], ev)
		}
	}
	return nil
}

func (t *lateralTopology) finalizeNodes() {
	eniIDs := make([]string, 0, len(t.eniToHost))
	for eniID := range t.eniToHost {
		eniIDs = append(eniIDs, eniID)
	}
	sort.Strings(eniIDs)
	for _, eniID := range eniIDs {
		hostRef := t.eniToHost[eniID]
		node := t.findNodeByAny(t.ec2ByIDOrARN, hostRef)
		if node == nil {
			node = t.findNodeByAny(t.vpceByID, hostRef)
		}
		if node == nil {
			node = t.findNodeByAny(t.rdsByIDOrARN, hostRef)
		}
		if node == nil {
			node = t.findNodeByAny(t.osByIDOrARN, hostRef)
		}
		if node == nil {
			continue
		}
		if node.vpcID == "" && t.eniToVPC[eniID] != "" {
			node.vpcID = t.eniToVPC[eniID]
		}
		for _, sgID := range t.eniToSGs[eniID] {
			node.sgIDs[sgID] = struct{}{}
		}
		node.factIDs = append(node.factIDs, t.eniFactIDs[eniID]...)
	}
	for _, node := range t.nodesByUID {
		if node.vpcID == "" && node.subnetGroupName != "" {
			node.vpcID = t.subnetGroupVPC[node.subnetGroupName]
		}
		if node.vpcID == "" && len(node.sgIDs) > 0 {
			var inferred string
			ambiguous := false
			for sgID := range node.sgIDs {
				if sg, ok := t.sgsByID[sgID]; ok && sg.vpcID != "" {
					if inferred == "" {
						inferred = sg.vpcID
					} else if inferred != sg.vpcID {
						ambiguous = true
						break
					}
				}
			}
			if !ambiguous && inferred != "" {
				node.vpcID = inferred
			}
		}
	}
}

func vpcPairKey(a, b string) string {
	if a < b {
		return a + "\x00" + b
	}
	return b + "\x00" + a
}

func (t *lateralTopology) buildCrossVPCPaths() map[string][]networkPathMatch {
	paths := map[string][]networkPathMatch{}
	addPair := func(v1, v2 string, match networkPathMatch) {
		if v1 == "" || v2 == "" || v1 == v2 {
			return
		}
		k := vpcPairKey(v1, v2)
		paths[k] = append(paths[k], match)
	}

	for _, peering := range t.peeringsByID {
		if peering.state != "" && peering.state != "active" {
			continue
		}
		vpcs := payloadcore.SortedKeys(peering.vpcs)
		for i := 0; i < len(vpcs); i++ {
			for j := i + 1; j < len(vpcs); j++ {
				v1, v2 := vpcs[i], vpcs[j]
				v1UID := t.vpcUIDOrSynthetic(v1, "", "")
				v2UID := t.vpcUIDOrSynthetic(v2, "", "")
				addPair(v1, v2, networkPathMatch{
					scope:          "vpc_peering",
					resolutionMode: "sg_peering_topology",
					networkUIDs:    []string{v1UID, peering.uid, v2UID},
					factIDs:        peering.factIDs,
				})
			}
		}
	}

	byTGW := map[string][]*lateralTGWAttachmentInfo{}
	for _, att := range t.tgwAttachByID {
		if att.state != "" && att.state != "available" && att.state != "active" {
			continue
		}
		if att.tgwID == "" || att.vpcID == "" {
			continue
		}
		byTGW[att.tgwID] = append(byTGW[att.tgwID], att)
	}
	for tgwID, atts := range byTGW {
		sort.Slice(atts, func(i, j int) bool { return atts[i].attachmentID < atts[j].attachmentID })
		tgwUID := t.tgwUIDsByID[tgwID]
		for i := 0; i < len(atts); i++ {
			for j := i + 1; j < len(atts); j++ {
				a, b := atts[i], atts[j]
				if a.vpcID == b.vpcID {
					continue
				}
				v1UID := t.vpcUIDOrSynthetic(a.vpcID, "", "")
				v2UID := t.vpcUIDOrSynthetic(b.vpcID, "", "")
				factsCombined := append([]string(nil), a.factIDs...)
				factsCombined = append(factsCombined, b.factIDs...)
				addPair(a.vpcID, b.vpcID, networkPathMatch{
					scope:          "transit_gateway",
					resolutionMode: "sg_tgw_topology",
					networkUIDs:    []string{v1UID, tgwUID, v2UID, a.uid, b.uid},
					factIDs:        factsCombined,
				})
			}
		}
	}
	return paths
}

func (t *lateralTopology) vpcUIDOrSynthetic(vpcID, acct, region string) string {
	if v, ok := t.vpcsByID[vpcID]; ok {
		return v.uid
	}
	return cloudjoin.CloudResourceUID(acct, region, awsv1.ResourceTypeEC2VPC, vpcID)
}

func (t *lateralTopology) vpcCIDRs(vpcID string) []netip.Prefix {
	if v, ok := t.vpcsByID[vpcID]; ok {
		return v.cidrs
	}
	return nil
}

func (t *lateralTopology) vpcFactIDs(vpcID string) []string {
	if v, ok := t.vpcsByID[vpcID]; ok {
		return v.factIDs
	}
	return nil
}

func (t *lateralTopology) evaluate() VPCLateralReachabilityResult {
	t.finalizeNodes()
	crossPaths := t.buildCrossVPCPaths()

	nodeUIDs := make([]string, 0, len(t.nodesByUID))
	for uid := range t.nodesByUID {
		nodeUIDs = append(nodeUIDs, uid)
	}
	sort.Strings(nodeUIDs)

	acc := map[string]*lateralEdgeAccumulator{}
	hasEC2 := false

	srcUIDs := make([]string, 0, len(nodeUIDs))
	dstUIDs := make([]string, 0, len(nodeUIDs))
	for _, uid := range nodeUIDs {
		node := t.nodesByUID[uid]
		if node.vpcID == "" {
			t.skipped++
			continue
		}
		isGatewayVPCE := node.isVPCE && len(node.sgIDs) == 0 && strings.EqualFold(node.vpceType, "Gateway")
		if len(node.sgIDs) == 0 && !isGatewayVPCE {
			t.skipped++
			continue
		}
		dstUIDs = append(dstUIDs, uid)
		if !node.isVPCE {
			srcUIDs = append(srcUIDs, uid)
		}
	}

	for _, srcUID := range srcUIDs {
		src := t.nodesByUID[srcUID]
		srcVPCUID := t.vpcUIDOrSynthetic(src.vpcID, src.accountID, src.region)
		srcCIDRs := t.vpcCIDRs(src.vpcID)

		for _, dstUID := range dstUIDs {
			if dstUID == srcUID {
				continue
			}
			dst := t.nodesByUID[dstUID]

			var candidatePaths []networkPathMatch
			if dst.isVPCE {
				if src.vpcID != dst.vpcID {
					continue
				}
				candidatePaths = []networkPathMatch{{
					scope:          "vpc_endpoint",
					resolutionMode: "vpc_endpoint_topology",
					networkUIDs:    []string{srcVPCUID, dst.uid},
					factIDs:        append(append([]string(nil), t.vpcFactIDs(src.vpcID)...), dst.factIDs...),
				}}
			} else if src.vpcID == dst.vpcID {
				candidatePaths = []networkPathMatch{{
					scope:          "same_vpc",
					resolutionMode: "sg_vpc_topology",
					networkUIDs:    []string{srcVPCUID},
					factIDs:        t.vpcFactIDs(src.vpcID),
				}}
			} else {
				candidatePaths = crossPaths[vpcPairKey(src.vpcID, dst.vpcID)]
			}
			if len(candidatePaths) == 0 {
				continue
			}
			dstCIDRs := t.vpcCIDRs(dst.vpcID)

			if dst.isVPCE && len(dst.sgIDs) == 0 && strings.EqualFold(dst.vpceType, "Gateway") {
				t.evaluateGatewayVPCE(src, dst, candidatePaths[0], acc, &hasEC2)
				continue
			}

			for srcSG := range src.sgIDs {
				sgSrcInfo := t.sgsByID[srcSG]
				if sgSrcInfo != nil && sgSrcInfo.vpcID != "" && sgSrcInfo.vpcID != src.vpcID {
					continue
				}
				for _, eg := range t.egressBySG[srcSG] {
					for dstSG := range dst.sgIDs {
						sgDstInfo := t.sgsByID[dstSG]
						if sgDstInfo != nil && sgDstInfo.vpcID != "" && sgDstInfo.vpcID != dst.vpcID {
							continue
						}
						for _, in := range t.ingressBySG[dstSG] {
							proto, portRange, ok := intersectRules(eg, in, srcCIDRs, dstCIDRs)
							if !ok {
								continue
							}
							key := src.uid + "->" + dst.uid
							entry, exists := acc[key]
							if !exists {
								entry = newLateralEdgeAccumulator(src.uid, dst.uid, dst.authPosture)
								acc[key] = entry
							}
							sgFacts := []string{eg.factID, in.factID}
							if sgSrcInfo != nil {
								sgFacts = append(sgFacts, sgSrcInfo.factID)
							}
							if sgDstInfo != nil {
								sgFacts = append(sgFacts, sgDstInfo.factID)
							}
							sgFacts = append(sgFacts, src.factIDs...)
							sgFacts = append(sgFacts, dst.factIDs...)
							for _, path := range candidatePaths {
								entry.add(path, proto, portRange, []string{eg.sgUID, in.sgUID}, []string{eg.ruleUID, in.ruleUID}, sgFacts)
							}
							if src.resourceType == awsv1.ResourceTypeEC2Instance || dst.resourceType == awsv1.ResourceTypeEC2Instance {
								hasEC2 = true
							}
						}
					}
				}
			}
		}
	}

	return VPCLateralReachabilityResult{
		Rows:            sortedUniqueAccumulatedRows(acc),
		Quarantined:     t.quarantined,
		HasEC2Endpoints: hasEC2,
		HasEC2Posture:   t.hasEC2Posture,
		Skipped:         t.skipped,
	}
}
