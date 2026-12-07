// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package secgroup

import (
	"context"
	"fmt"
	"net/netip"
	"strings"

	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/gpphase"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"go.opentelemetry.io/otel/metric"
)

const vpcLateralReachabilityEvidenceSource = "reducer/vpc-lateral-reachability"

// VPCLateralReachabilityEvidenceSource returns the bounded evidence_source
// stamp emitted by Phase 2 VPC lateral reachability projection.
func VPCLateralReachabilityEvidenceSource() string {
	return vpcLateralReachabilityEvidenceSource
}

// VPCLateralReachabilityWriter persists Phase 2 evaluated CAN_REACH_LATERALLY
// edges between already-materialized CloudResource nodes without fabricating
// missing nodes.
type VPCLateralReachabilityWriter interface {
	WriteVPCLateralReachabilityEdges(ctx context.Context, rows []map[string]any, scopeID, generationID, evidenceSource string) error
	RetractVPCLateralReachabilityEdges(ctx context.Context, scopeIDs []string, generationID, evidenceSource string) error
}

type lateralNode struct {
	uid             string
	accountID       string
	region          string
	resourceType    string
	resourceID      string
	authPosture     string
	vpcID           string
	subnetGroupName string
	sgIDs           map[string]struct{}
	factIDs         []string
	isVPCE          bool
	vpceType        string
}

type lateralSGInfo struct {
	uid       string
	accountID string
	region    string
	groupID   string
	vpcID     string
	factID    string
}

type lateralVPCInfo struct {
	uid     string
	vpcID   string
	cidrs   []netip.Prefix
	factIDs []string
}

type lateralPeeringInfo struct {
	uid       string
	peeringID string
	state     string
	vpcs      map[string]struct{}
	factIDs   []string
}

type lateralTGWAttachmentInfo struct {
	uid          string
	attachmentID string
	tgwID        string
	vpcID        string
	state        string
	factIDs      []string
}

// VPCLateralReachabilityResult captures extracted CAN_REACH_LATERALLY rows plus
// whether any candidate edge connects to an EC2 instance CloudResource node.
type VPCLateralReachabilityResult struct {
	Rows            []map[string]any
	Quarantined     []factdecode.QuarantinedFact
	HasEC2Endpoints bool
	HasEC2Posture   bool
	Skipped         int
}

func (h SecurityGroupReachabilityMaterializationHandler) handleLateralReachability(
	ctx context.Context,
	intent reducercontract.Intent,
	envelopes []facts.Envelope,
	skipRetract bool,
) (int, error) {
	if h.LateralWriter == nil {
		return 0, nil
	}
	lateral, err := ExtractVPCLateralReachabilityRows(envelopes)
	if err != nil {
		return 0, err
	}
	if len(lateral.Quarantined) > 0 {
		factdecode.RecordQuarantinedFacts(
			ctx, h.Instruments,
			reducercontract.DomainSecurityGroupReachabilityMaterialization,
			intent.ScopeID, intent.GenerationID, lateral.Quarantined,
		)
	}
	if lateral.HasEC2Posture && lateral.HasEC2Endpoints && !h.ec2InstanceNodesReady(intent) {
		return 0, securityGroupReachabilityNotReadyError{
			scopeID:      intent.ScopeID,
			generationID: intent.GenerationID,
			keyspace:     gpphase.KeyspaceCloudResourceUID,
		}
	}
	if !skipRetract {
		if err := h.LateralWriter.RetractVPCLateralReachabilityEdges(
			ctx, []string{intent.ScopeID}, intent.GenerationID, vpcLateralReachabilityEvidenceSource,
		); err != nil {
			return 0, fmt.Errorf("retract canonical vpc lateral reachability edges: %w", err)
		}
	}
	if len(lateral.Rows) > 0 {
		if err := h.LateralWriter.WriteVPCLateralReachabilityEdges(
			ctx, lateral.Rows, intent.ScopeID, intent.GenerationID, vpcLateralReachabilityEvidenceSource,
		); err != nil {
			return 0, fmt.Errorf("write canonical vpc lateral reachability edges: %w", err)
		}
		if h.Instruments != nil && h.Instruments.SecurityGroupReachabilityEdges != nil {
			h.Instruments.SecurityGroupReachabilityEdges.Add(ctx, int64(len(lateral.Rows)), metric.WithAttributes(
				telemetry.AttrEdgeType(string(edgetype.CanReachLaterally)),
			))
		}
	}
	return len(lateral.Rows), nil
}

func (h SecurityGroupReachabilityMaterializationHandler) ec2InstanceNodesReady(intent reducercontract.Intent) bool {
	if h.ReadinessLookup == nil {
		return true
	}
	key, ok := gpphase.KeyFromScope(
		intent.ScopeID,
		intent.GenerationID,
		[]string{"ec2_instance_node_materialization:" + intent.ScopeID},
		gpphase.KeyspaceCloudResourceUID,
	)
	if !ok {
		return false
	}
	ready, found := h.ReadinessLookup(key, gpphase.PhaseCanonicalNodesCommitted)
	return found && ready
}

// ExtractVPCLateralReachabilityRows builds evaluated CAN_REACH_LATERALLY edge
// rows from resource, relationship, security-group-rule, and EC2 posture facts.
func ExtractVPCLateralReachabilityRows(envelopes []facts.Envelope) (VPCLateralReachabilityResult, error) {
	topology := newLateralTopology()
	var ruleEnvs []facts.Envelope

	for _, env := range envelopes {
		switch env.FactKind {
		case cloud.AWSResourceFactKind:
			if err := topology.ingestResource(env); err != nil {
				return VPCLateralReachabilityResult{}, err
			}
		case cloud.EC2InstancePostureFactKind:
			topology.hasEC2Posture = true
			if err := topology.ingestEC2Posture(env); err != nil {
				return VPCLateralReachabilityResult{}, err
			}
		case cloud.AWSRelationshipFactKind:
			if err := topology.ingestRelationship(env); err != nil {
				return VPCLateralReachabilityResult{}, err
			}
		case cloud.AWSSecurityGroupRuleFactKind:
			ruleEnvs = append(ruleEnvs, env)
		}
	}

	if err := topology.ingestRules(ruleEnvs); err != nil {
		return VPCLateralReachabilityResult{}, err
	}
	return topology.evaluate(), nil
}

type lateralTopology struct {
	hasEC2Posture  bool
	quarantined    []factdecode.QuarantinedFact
	nodesByUID     map[string]*lateralNode
	ec2ByIDOrARN   map[string]string
	rdsByIDOrARN   map[string]string
	osByIDOrARN    map[string]string
	vpceByID       map[string]string
	subnetGroupVPC map[string]string
	sgsByID        map[string]*lateralSGInfo
	vpcsByID       map[string]*lateralVPCInfo
	eniToSGs       map[string][]string
	eniToVPC       map[string]string
	eniToHost      map[string]string
	eniFactIDs     map[string][]string
	peeringsByID   map[string]*lateralPeeringInfo
	tgwAttachByID  map[string]*lateralTGWAttachmentInfo
	tgwUIDsByID    map[string]string
	egressBySG     map[string][]evaluatedSGRule
	ingressBySG    map[string][]evaluatedSGRule
	skipped        int
}

func newLateralTopology() *lateralTopology {
	return &lateralTopology{
		nodesByUID:     map[string]*lateralNode{},
		ec2ByIDOrARN:   map[string]string{},
		rdsByIDOrARN:   map[string]string{},
		osByIDOrARN:    map[string]string{},
		vpceByID:       map[string]string{},
		subnetGroupVPC: map[string]string{},
		sgsByID:        map[string]*lateralSGInfo{},
		vpcsByID:       map[string]*lateralVPCInfo{},
		eniToSGs:       map[string][]string{},
		eniToVPC:       map[string]string{},
		eniToHost:      map[string]string{},
		eniFactIDs:     map[string][]string{},
		peeringsByID:   map[string]*lateralPeeringInfo{},
		tgwAttachByID:  map[string]*lateralTGWAttachmentInfo{},
		tgwUIDsByID:    map[string]string{},
		egressBySG:     map[string][]evaluatedSGRule{},
		ingressBySG:    map[string][]evaluatedSGRule{},
	}
}

func (t *lateralTopology) recordQuarantine(env facts.Envelope, err error) (bool, error) {
	q, ok, fatal := factdecode.PartitionDecodeFailures(env, err)
	if fatal != nil {
		return false, fatal
	}
	if ok {
		t.quarantined = append(t.quarantined, q)
		return true, nil
	}
	return false, nil
}

func (t *lateralTopology) ensureVPC(accountID, region, vpcID string) *lateralVPCInfo {
	if existing, ok := t.vpcsByID[vpcID]; ok {
		return existing
	}
	info := &lateralVPCInfo{
		uid:   cloudjoin.CloudResourceUID(accountID, region, awsv1.ResourceTypeEC2VPC, vpcID),
		vpcID: vpcID,
	}
	t.vpcsByID[vpcID] = info
	return info
}

func (t *lateralTopology) upsertNode(uid, acct, region, resType, resID, authPosture, vpcID string, factID string) *lateralNode {
	node, ok := t.nodesByUID[uid]
	if !ok {
		node = &lateralNode{
			uid:          uid,
			accountID:    acct,
			region:       region,
			resourceType: resType,
			resourceID:   resID,
			authPosture:  authPosture,
			sgIDs:        map[string]struct{}{},
		}
		t.nodesByUID[uid] = node
	}
	if node.vpcID == "" && vpcID != "" {
		node.vpcID = vpcID
	}
	if node.authPosture == "" && authPosture != "" {
		node.authPosture = authPosture
	}
	if factID != "" {
		node.factIDs = append(node.factIDs, factID)
	}
	return node
}

func (t *lateralTopology) ingestEC2Posture(env facts.Envelope) error {
	posture, err := schemadecode.DecodeEC2InstancePosture(env)
	if err != nil {
		if q, f := t.recordQuarantine(env, err); q || f != nil {
			return f
		}
		return nil
	}
	instanceID := payloadcore.DerefStringTrimmed(posture.InstanceID)
	if instanceID == "" {
		return nil
	}
	uid := cloudjoin.CloudResourceUID(posture.AccountID, posture.Region, awsv1.ResourceTypeEC2Instance, instanceID)
	t.upsertNode(uid, posture.AccountID, posture.Region, awsv1.ResourceTypeEC2Instance, instanceID, "unknown", "", env.FactID)
	t.ec2ByIDOrARN[instanceID] = uid
	if arn := payloadcore.DerefStringTrimmed(posture.ARN); arn != "" {
		t.ec2ByIDOrARN[arn] = uid
	}
	return nil
}

func (t *lateralTopology) ingestResource(env facts.Envelope) error {
	res, err := schemadecode.DecodeAWSResource(env)
	if err != nil {
		if q, f := t.recordQuarantine(env, err); q || f != nil {
			return f
		}
		return nil
	}
	resID := payloadcore.FirstNonBlank(res.ResourceID, payloadcore.DerefString(res.ARN))
	if resID == "" {
		return nil
	}
	uid := cloudjoin.CloudResourceUID(res.AccountID, res.Region, res.ResourceType, resID)
	nested := payloadcore.PayloadMap(res.Attributes, "attributes")

	switch res.ResourceType {
	case awsv1.ResourceTypeEC2VPC:
		vpc := t.ensureVPC(res.AccountID, res.Region, resID)
		vpc.factIDs = append(vpc.factIDs, env.FactID)
		if p, ok := parseCIDRPrefix(payloadcore.PayloadString(nested, "cidr_block")); ok {
			vpc.cidrs = append(vpc.cidrs, p)
		}
	case awsv1.ResourceTypeEC2SecurityGroup:
		vpcID := payloadcore.PayloadString(nested, "vpc_id")
		t.sgsByID[resID] = &lateralSGInfo{
			uid:       uid,
			accountID: res.AccountID,
			region:    res.Region,
			groupID:   resID,
			vpcID:     vpcID,
			factID:    env.FactID,
		}
	case awsv1.ResourceTypeEC2NetworkInterface:
		if vpcID := payloadcore.PayloadString(nested, "vpc_id"); vpcID != "" {
			t.eniToVPC[resID] = vpcID
		}
		t.eniFactIDs[resID] = append(t.eniFactIDs[resID], env.FactID)
	case awsv1.ResourceTypeEC2Instance:
		t.upsertNode(uid, res.AccountID, res.Region, res.ResourceType, resID, "unknown", payloadcore.PayloadString(nested, "vpc_id"), env.FactID)
		t.ec2ByIDOrARN[resID] = uid
		if arn := payloadcore.DerefStringTrimmed(res.ARN); arn != "" {
			t.ec2ByIDOrARN[arn] = uid
		}
	case "aws_rds_db_subnet_group":
		if vpcID := payloadcore.PayloadString(nested, "vpc_id"); vpcID != "" {
			if name := payloadcore.FirstNonBlank(payloadcore.DerefString(res.Name), resID); name != "" {
				t.subnetGroupVPC[name] = vpcID
			}
			t.subnetGroupVPC[resID] = vpcID
		}
	case awsv1.ResourceTypeRDSDBInstance, "aws_rds_db_cluster":
		vpcID := payloadcore.PayloadString(nested, "vpc_id")
		sbg := payloadcore.PayloadString(nested, "db_subnet_group_name")
		node := t.upsertNode(uid, res.AccountID, res.Region, res.ResourceType, resID, "unknown", vpcID, env.FactID)
		if node.subnetGroupName == "" && sbg != "" {
			node.subnetGroupName = sbg
		}
		for _, sgRaw := range payloadcore.PayloadOrderedStrings(nested, "vpc_security_group_ids") {
			if sgID := extractSGID(sgRaw); sgID != "" {
				node.sgIDs[sgID] = struct{}{}
			}
		}
		t.rdsByIDOrARN[resID] = uid
		if arn := payloadcore.DerefStringTrimmed(res.ARN); arn != "" {
			t.rdsByIDOrARN[arn] = uid
		}
	case awsv1.ResourceTypeOpenSearchDomain:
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
	case awsv1.ResourceTypeVPCPeeringConnection:
		info := &lateralPeeringInfo{
			uid:       uid,
			peeringID: resID,
			state:     strings.ToLower(strings.TrimSpace(payloadcore.DerefString(res.State))),
			vpcs:      map[string]struct{}{},
			factIDs:   []string{env.FactID},
		}
		for _, side := range []string{"requester", "accepter"} {
			if sideMap := payloadcore.PayloadMap(nested, side); sideMap != nil {
				if v := payloadcore.PayloadString(sideMap, "vpc_id"); v != "" {
					info.vpcs[v] = struct{}{}
				}
			}
		}
		t.peeringsByID[resID] = info
	case awsv1.ResourceTypeEC2TransitGateway:
		t.tgwUIDsByID[resID] = uid
	case awsv1.ResourceTypeEC2TransitGatewayAttachment:
		t.tgwAttachByID[resID] = &lateralTGWAttachmentInfo{
			uid:          uid,
			attachmentID: resID,
			tgwID:        payloadcore.PayloadString(nested, "transit_gateway_id"),
			vpcID:        tgwAttachedVPC(nested),
			state:        strings.ToLower(strings.TrimSpace(payloadcore.DerefString(res.State))),
			factIDs:      []string{env.FactID},
		}
	case awsv1.ResourceTypeVPCEndpoint:
		state := strings.ToLower(strings.TrimSpace(payloadcore.DerefString(res.State)))
		if state == "deleted" || state == "failed" || state == "rejected" {
			return nil
		}
		vpcID := payloadcore.PayloadString(nested, "vpc_id")
		node := t.upsertNode(uid, res.AccountID, res.Region, res.ResourceType, resID, "unknown", vpcID, env.FactID)
		node.isVPCE = true
		node.vpceType = strings.TrimSpace(payloadcore.PayloadString(nested, "endpoint_type"))
		for _, sgRaw := range payloadcore.PayloadOrderedStrings(nested, "security_group_ids") {
			if sgID := extractSGID(sgRaw); sgID != "" {
				node.sgIDs[sgID] = struct{}{}
			}
		}
		t.vpceByID[resID] = uid
	}
	return nil
}

func tgwAttachedVPC(nested map[string]any) string {
	if !strings.EqualFold(payloadcore.PayloadString(nested, "resource_type"), "vpc") {
		return ""
	}
	return payloadcore.PayloadString(nested, "resource_id")
}
