// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package secgroup

import (
	"fmt"
	"net/netip"
	"sort"
	"strconv"
	"strings"

	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
)

type evaluatedSGRule struct {
	factID      string
	ruleUID     string
	sgUID       string
	groupID     string
	accountID   string
	region      string
	direction   string
	protocol    string
	fromPort    int32
	toPort      int32
	sourceKind  string
	sourceValue string
	cidrPrefix  netip.Prefix
	hasCIDR     bool
}

type networkPathMatch struct {
	scope          string
	resolutionMode string
	networkUIDs    []string
	factIDs        []string
}

type lateralEdgeAccumulator struct {
	sourceUID         string
	targetUID         string
	targetAuthPosture string
	confidenceTier    string
	scopePriority     int
	reachabilityScope string
	resolutionMode    string
	protocols         map[string]struct{}
	portRanges        map[string]struct{}
	sgUIDs            map[string]struct{}
	ruleUIDs          map[string]struct{}
	networkUIDs       map[string]struct{}
	factIDs           map[string]struct{}
}

func newLateralEdgeAccumulator(sourceUID, targetUID, targetAuthPosture string) *lateralEdgeAccumulator {
	if targetAuthPosture == "" {
		targetAuthPosture = "unknown"
	}
	return &lateralEdgeAccumulator{
		sourceUID:         sourceUID,
		targetUID:         targetUID,
		targetAuthPosture: targetAuthPosture,
		confidenceTier:    "rule_evaluated",
		scopePriority:     99,
		protocols:         map[string]struct{}{},
		portRanges:        map[string]struct{}{},
		sgUIDs:            map[string]struct{}{},
		ruleUIDs:          map[string]struct{}{},
		networkUIDs:       map[string]struct{}{},
		factIDs:           map[string]struct{}{},
	}
}

func (a *lateralEdgeAccumulator) add(
	path networkPathMatch,
	proto string,
	portRange string,
	sgUIDs []string,
	ruleUIDs []string,
	factIDs []string,
) {
	prio := reachabilityScopePriority(path.scope)
	if prio < a.scopePriority {
		a.scopePriority = prio
		a.reachabilityScope = path.scope
		a.resolutionMode = path.resolutionMode
	}
	a.protocols[proto] = struct{}{}
	a.portRanges[portRange] = struct{}{}
	for _, s := range sgUIDs {
		if s != "" {
			a.sgUIDs[s] = struct{}{}
		}
	}
	for _, r := range ruleUIDs {
		if r != "" {
			a.ruleUIDs[r] = struct{}{}
		}
	}
	for _, n := range path.networkUIDs {
		if n != "" {
			a.networkUIDs[n] = struct{}{}
		}
	}
	for _, f := range path.factIDs {
		if f != "" {
			a.factIDs[f] = struct{}{}
		}
	}
	for _, f := range factIDs {
		if f != "" {
			a.factIDs[f] = struct{}{}
		}
	}
}

func (a *lateralEdgeAccumulator) row() map[string]any {
	return map[string]any{
		"source_uid":          a.sourceUID,
		"target_uid":          a.targetUID,
		"relationship_type":   string(edgetype.CanReachLaterally),
		"protocols":           payloadcore.SortedKeys(a.protocols),
		"port_ranges":         payloadcore.SortedKeys(a.portRanges),
		"reachability_scope":  a.reachabilityScope,
		"via_sg_uids":         payloadcore.SortedKeys(a.sgUIDs),
		"via_rule_uids":       payloadcore.SortedKeys(a.ruleUIDs),
		"via_network_uids":    payloadcore.SortedKeys(a.networkUIDs),
		"target_auth_posture": a.targetAuthPosture,
		"resolution_mode":     a.resolutionMode,
		"confidence_tier":     a.confidenceTier,
		"source_fact_ids":     payloadcore.SortedKeys(a.factIDs),
	}
}

func reachabilityScopePriority(scope string) int {
	switch scope {
	case "same_vpc":
		return 1
	case "vpc_endpoint":
		return 2
	case "vpc_peering":
		return 3
	case "transit_gateway":
		return 4
	default:
		return 99
	}
}

func normalizeRuleProtocol(raw string) string {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	if trimmed == "" || trimmed == "-1" || trimmed == "all" {
		return "all"
	}
	return trimmed
}

func normalizeRulePorts(fromPtr, toPtr *int32, proto string) (int32, int32) {
	if proto == "all" {
		return 0, 65535
	}
	var fromPort, toPort int32 = -1, -1
	if fromPtr != nil {
		fromPort = *fromPtr
	}
	if toPtr != nil {
		toPort = *toPtr
	}
	if fromPort < 0 || toPort < 0 {
		return 0, 65535
	}
	if fromPort > toPort {
		return toPort, fromPort
	}
	return fromPort, toPort
}

func intersectRules(egress, ingress evaluatedSGRule, srcCIDRs, dstCIDRs []netip.Prefix) (string, string, bool) {
	proto, ok := intersectProtocol(egress.protocol, ingress.protocol)
	if !ok {
		return "", "", false
	}
	fromPort := egress.fromPort
	if ingress.fromPort > fromPort {
		fromPort = ingress.fromPort
	}
	toPort := egress.toPort
	if ingress.toPort < toPort {
		toPort = ingress.toPort
	}
	if fromPort > toPort {
		return "", "", false
	}
	if !egressAllowsTarget(egress, ingress.groupID, ingress.accountID, dstCIDRs) {
		return "", "", false
	}
	if !ingressAllowsSource(ingress, egress.groupID, egress.accountID, srcCIDRs) {
		return "", "", false
	}
	return proto, formatPortRange(fromPort, toPort), true
}

func intersectProtocol(a, b string) (string, bool) {
	if a == "all" {
		return b, true
	}
	if b == "all" {
		return a, true
	}
	if a == b {
		return a, true
	}
	return "", false
}

func formatPortRange(fromPort, toPort int32) string {
	if fromPort <= 0 && toPort >= 65535 {
		return "all"
	}
	if fromPort == toPort {
		return strconv.FormatInt(int64(fromPort), 10)
	}
	return fmt.Sprintf("%d-%d", fromPort, toPort)
}

func egressAllowsTarget(rule evaluatedSGRule, targetSGID, targetAcct string, dstCIDRs []netip.Prefix) bool {
	return ruleMatchesPeer(rule, targetSGID, targetAcct, dstCIDRs)
}

func ingressAllowsSource(rule evaluatedSGRule, sourceSGID, sourceAcct string, srcCIDRs []netip.Prefix) bool {
	return ruleMatchesPeer(rule, sourceSGID, sourceAcct, srcCIDRs)
}

func ruleMatchesPeer(rule evaluatedSGRule, peerSGID, _ string, peerCIDRs []netip.Prefix) bool {
	switch rule.sourceKind {
	case securityGroupRuleSourceSecurityGroup:
		return rule.sourceValue != "" && rule.sourceValue == peerSGID
	case securityGroupRuleSourceCIDRIPv4, securityGroupRuleSourceCIDRIPv6:
		if !rule.hasCIDR {
			return false
		}
		if rule.cidrPrefix.Bits() == 0 {
			return true
		}
		for _, peer := range peerCIDRs {
			if rule.cidrPrefix.Overlaps(peer) {
				return true
			}
		}
		return false
	default:
		return false
	}
}

func extractSGID(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if idx := strings.LastIndex(trimmed, "/sg-"); idx >= 0 {
		return trimmed[idx+1:]
	}
	if idx := strings.LastIndex(trimmed, ":security-group/"); idx >= 0 {
		return trimmed[idx+len(":security-group/"):]
	}
	return trimmed
}

func parseCIDRPrefix(raw string) (netip.Prefix, bool) {
	p, err := netip.ParsePrefix(strings.TrimSpace(raw))
	if err != nil {
		return netip.Prefix{}, false
	}
	return p.Masked(), true
}

func sortedUniqueAccumulatedRows(acc map[string]*lateralEdgeAccumulator) []map[string]any {
	keys := make([]string, 0, len(acc))
	for k := range acc {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	rows := make([]map[string]any, 0, len(keys))
	for _, k := range keys {
		rows = append(rows, acc[k].row())
	}
	return rows
}

// egressAllowsGatewayVPCE returns true only when an egress rule can reach an
// AWS Gateway VPC Endpoint (S3/DynamoDB): either an unrestricted wildcard CIDR
// (0.0.0.0/0 or ::/0) or a non-empty managed prefix list target (pl-*). Narrow
// CIDRs and referenced security groups cannot route to a Gateway VPCE.
func egressAllowsGatewayVPCE(rule evaluatedSGRule) bool {
	switch rule.sourceKind {
	case securityGroupRuleSourceCIDRIPv4, securityGroupRuleSourceCIDRIPv6:
		return rule.hasCIDR && rule.cidrPrefix.Bits() == 0
	case securityGroupRuleSourcePrefixList:
		return rule.sourceValue != ""
	default:
		return false
	}
}

func (t *lateralTopology) evaluateGatewayVPCE(
	src, dst *lateralNode,
	path networkPathMatch,
	acc map[string]*lateralEdgeAccumulator,
	hasEC2 *bool,
) {
	for srcSG := range src.sgIDs {
		sgSrcInfo := t.sgsByID[srcSG]
		if sgSrcInfo != nil && sgSrcInfo.vpcID != "" && sgSrcInfo.vpcID != src.vpcID {
			continue
		}
		for _, eg := range t.egressBySG[srcSG] {
			if !egressAllowsGatewayVPCE(eg) {
				continue
			}
			key := src.uid + "->" + dst.uid
			entry, exists := acc[key]
			if !exists {
				entry = newLateralEdgeAccumulator(src.uid, dst.uid, dst.authPosture)
				// Gateway VPCE reachability also depends on VPC route-table entries
				// which are not evaluated here; keep provenance distinct from
				// SG-to-SG/CIDR peer-evaluated rows.
				entry.confidenceTier = "gateway_egress_inferred"
				acc[key] = entry
			}
			facts := []string{eg.factID}
			if sgSrcInfo != nil && sgSrcInfo.factID != "" {
				facts = append(facts, sgSrcInfo.factID)
			}
			facts = append(facts, src.factIDs...)
			facts = append(facts, dst.factIDs...)
			entry.add(path, eg.protocol, formatPortRange(eg.fromPort, eg.toPort), []string{eg.sgUID}, []string{eg.ruleUID}, facts)
			if src.resourceType == awsv1.ResourceTypeEC2Instance {
				*hasEC2 = true
			}
		}
	}
}
