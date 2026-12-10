// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package internetexposure

import (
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

const (
	awsRelELBv2LoadBalancerHasListener        = "elbv2_load_balancer_has_listener"
	awsRelELBv2ListenerHasRule                = "elbv2_listener_has_rule"
	awsRelELBv2ListenerRoutesToTargetGroup    = "elbv2_listener_routes_to_target_group"
	awsRelELBv2TargetGroupTargetsInstance     = "elbv2_target_group_targets_instance"
	awsRelAutoScalingGroupAttachedToTG        = "autoscaling_group_attached_to_target_group"
	awsRelAutoScalingGroupContainsInstance    = "autoscaling_group_contains_instance"
	awsRelWAFv2WebACLProtectsResource         = "wafv2_web_acl_protects_resource"
	awsRelCloudFrontDistributionUsesWAFWebACL = "cloudfront_distribution_uses_waf_web_acl"
	awsRelAPIGatewayAPIIntegratesWithResource = "apigateway_api_integrates_with_resource"
	awsRelAPIGatewayV2APIHasRoute             = "apigatewayv2_api_has_route"
	awsRelAPIGatewayV2RouteUsesIntegration    = "apigatewayv2_route_uses_integration"
	awsRelAPIGatewayV2IntegrationTargetsLmbda = "apigatewayv2_integration_targets_lambda"
	awsRelAPIGatewayV2IntegrationUsesVPCLink  = "apigatewayv2_integration_uses_vpc_link"
)

type indirectResource struct {
	uid          string
	factID       string
	scopeID      string
	local        bool
	accountID    string
	region       string
	resourceType string
	resourceID   string
	arn          string
	attrs        map[string]any
	raw          awsv1.Resource
}

type indirectLB struct {
	res      indirectResource
	scheme   string
	lbType   string
	dnsHost  string
	internet bool
	internal bool
	unknown  bool
}

type indirectListener struct {
	res      indirectResource
	port     int
	protocol string
	lbRef    string
}

type indirectTargetGroup struct {
	res        indirectResource
	port       int
	protocol   string
	targetType string
}

type indirectRouteHop struct {
	listenerUID string
	ruleUID     string
	tgUID       string
	factIDs     []string
}

type indirectBackendHop struct {
	backendUID  string
	backendType string
	asgUID      string
	port        int
	factIDs     []string
}

type indirectEdgeCandidate struct {
	backendUID       string
	entryPointUID    string
	exposureMode     string
	viaUIDs          []string
	hopCount         int
	port             int
	ports            []int
	protocol         string
	wafPosture       string
	originBypassRisk bool
	factIDs          []string
}

type indirectTopology struct {
	scopeID                 string
	resourcesByUID          map[string]indirectResource
	uidsByARN               map[string][]string
	uidsByID                map[string][]string
	lbUIDsByDNS             map[string][]string
	anchorUIDs              map[string][]string
	ec2PostureByUID         map[string]ec2PostureInfo
	wafByACLUID             map[string]wafACLPosture
	resourceWAF             map[string]string
	lbs                     map[string]indirectLB
	listeners               map[string]indirectListener
	listenersByLB           map[string][]string
	rulesByListener         map[string][]string
	listenerByRule          map[string]string
	targetGroups            map[string]indirectTargetGroup
	routesByListener        map[string][]indirectRouteHop
	routesByRule            map[string][]indirectRouteHop
	asgs                    map[string]indirectResource
	asgsByTG                map[string][]asgLink
	tgDirectTargets         map[string][]indirectBackendHop
	asgInstances            map[string][]indirectBackendHop
	asgUnresolvedEdges      map[string]struct{}
	cfDistributions         map[string]cloudFrontMeta
	apigwRestInts           []apigwIntegrationLink
	apigwV2Routes           map[string][]string
	apigwV2Ints             map[string][]string
	apigwV2Targets          map[string][]indirectBackendHop
	apigwV2VPCLinks         map[string][]indirectBackendHop
	cloudflareWAF           map[string]string
	ecrImageCandidates      map[string]ecrImageCandidate
	cloudflareWAFTruncated  bool
	globalExposureTruncated bool
	unresolvedCount         int
	skippedUnhealthyCount   int
}

type ec2PostureInfo struct {
	factID     string
	publicIP   *bool
	instanceID string
}

type asgLink struct {
	asgUID string
	factID string
}

// ExtractIndirectExposureRows derives deterministic EXPOSED_VIA edges and
// disjoint indirect_exposure_* node property rows from AWS/edge resource,
// relationship, and EC2 posture facts.
func ExtractIndirectExposureRows(input IndirectExposureInput) (IndirectExposureResult, error) {
	topo, quarantined, err := buildIndirectTopology(input)
	if err != nil {
		return IndirectExposureResult{}, err
	}

	candidates := topo.composeExposureCandidates()
	internalBackends, unknownSchemeBackends := topo.collectNonInternetBackends()

	edgesByKey := make(map[string]indirectEdgeCandidate, len(candidates))
	candidatesByBackend := make(map[string][]indirectEdgeCandidate)
	targetsEC2 := false
	for _, cand := range candidates {
		if res, ok := topo.resourcesByUID[cand.backendUID]; ok && res.resourceType == awsv1.ResourceTypeEC2Instance {
			targetsEC2 = true
		} else if _, hasPosture := topo.ec2PostureByUID[cand.backendUID]; hasPosture {
			targetsEC2 = true
		}
		key := cand.backendUID + "\x00" + cand.entryPointUID
		if existing, ok := edgesByKey[key]; !ok {
			edgesByKey[key] = cand
		} else {
			edgesByKey[key] = pickBetterEdgeCandidate(existing, cand)
		}
	}

	edgeKeys := make([]string, 0, len(edgesByKey))
	for key := range edgesByKey {
		edgeKeys = append(edgeKeys, key)
	}
	sort.Strings(edgeKeys)

	edgeRows := make([]map[string]any, 0, len(edgeKeys))
	bypassCount := 0
	for _, key := range edgeKeys {
		edge := edgesByKey[key]
		if edge.originBypassRisk {
			bypassCount++
		}
		candidatesByBackend[edge.backendUID] = append(candidatesByBackend[edge.backendUID], edge)
		edgeRows = append(edgeRows, map[string]any{
			"backend_uid":        edge.backendUID,
			"entry_point_uid":    edge.entryPointUID,
			"exposure_mode":      edge.exposureMode,
			"via_uids":           payloadcore.NonNilStrings(edge.viaUIDs),
			"hop_count":          edge.hopCount,
			"port":               edge.port,
			"protocol":           edge.protocol,
			"waf_posture":        edge.wafPosture,
			"origin_bypass_risk": edge.originBypassRisk,
			"resolution_mode":    indirectExposureResolutionMode,
			"source_fact_ids":    payloadcore.UniqueSortedStrings(edge.factIDs),
		})
	}

	nodeRows, nodeTargetsEC2 := topo.buildNodeRows(candidatesByBackend, internalBackends, unknownSchemeBackends)
	if nodeTargetsEC2 {
		targetsEC2 = true
	}

	return IndirectExposureResult{
		EdgeRows:                edgeRows,
		NodeRows:                nodeRows,
		BypassRiskCount:         bypassCount,
		UnresolvedTargets:       topo.unresolvedCount,
		SkippedUnhealthyTargets: topo.skippedUnhealthyCount,
		TargetsEC2Instances:     targetsEC2,
		CloudflareWAFTruncated:  input.CloudflareWAFTruncated,
		GlobalExposureTruncated: input.GlobalExposureTruncated,
		Quarantined:             quarantined,
	}, nil
}

func buildIndirectTopology(input IndirectExposureInput) (*indirectTopology, []factdecode.QuarantinedFact, error) {
	topo := &indirectTopology{
		scopeID:                 input.ScopeID,
		resourcesByUID:          make(map[string]indirectResource),
		uidsByARN:               make(map[string][]string),
		uidsByID:                make(map[string][]string),
		lbUIDsByDNS:             make(map[string][]string),
		anchorUIDs:              make(map[string][]string),
		ec2PostureByUID:         make(map[string]ec2PostureInfo),
		wafByACLUID:             make(map[string]wafACLPosture),
		resourceWAF:             make(map[string]string),
		lbs:                     make(map[string]indirectLB),
		listeners:               make(map[string]indirectListener),
		listenersByLB:           make(map[string][]string),
		rulesByListener:         make(map[string][]string),
		listenerByRule:          make(map[string]string),
		targetGroups:            make(map[string]indirectTargetGroup),
		routesByListener:        make(map[string][]indirectRouteHop),
		routesByRule:            make(map[string][]indirectRouteHop),
		asgs:                    make(map[string]indirectResource),
		asgsByTG:                make(map[string][]asgLink),
		tgDirectTargets:         make(map[string][]indirectBackendHop),
		asgInstances:            make(map[string][]indirectBackendHop),
		asgUnresolvedEdges:      make(map[string]struct{}),
		cfDistributions:         make(map[string]cloudFrontMeta),
		apigwV2Routes:           make(map[string][]string),
		apigwV2Ints:             make(map[string][]string),
		apigwV2Targets:          make(map[string][]indirectBackendHop),
		apigwV2VPCLinks:         make(map[string][]indirectBackendHop),
		cloudflareWAF:           make(map[string]string),
		ecrImageCandidates:      make(map[string]ecrImageCandidate),
		cloudflareWAFTruncated:  input.CloudflareWAFTruncated,
		globalExposureTruncated: input.GlobalExposureTruncated,
	}

	if err := topo.indexCloudflareEnvelopes(input.CloudflareEnvelopes); err != nil {
		return nil, nil, err
	}

	for _, batch := range []struct {
		envelopes []facts.Envelope
		local     bool
	}{
		{input.ResourceEnvelopes, true},
		{input.SiblingResources, false},
	} {
		for _, env := range batch.envelopes {
			if env.IsTombstone {
				continue
			}
			if env.FactKind == cloud.AWSImageReferenceFactKind && batch.local {
				topo.addAWSImageReferenceEnvelope(env)
				continue
			}
			if env.FactKind != cloud.AWSResourceFactKind {
				continue
			}
			res, err := schemadecode.DecodeAWSResource(env)
			if err != nil {
				continue
			}
			topo.addResource(env.FactID, env.ScopeID, batch.local, res)
		}
	}
	for _, env := range input.ImageReferenceEnvelopes {
		if env.FactKind != cloud.AWSImageReferenceFactKind || env.IsTombstone {
			continue
		}
		topo.addAWSImageReferenceEnvelope(env)
	}

	quarantined, err := topo.indexEC2Postures(input.EC2PostureEnvelopes)
	if err != nil {
		return nil, nil, err
	}
	topo.indexRelationships(input.RelationshipEnvelopes)
	topo.applyListenerFallbackAttributes()
	return topo, quarantined, nil
}

func (t *indirectTopology) indexEC2Postures(envelopes []facts.Envelope) ([]factdecode.QuarantinedFact, error) {
	var quarantined []factdecode.QuarantinedFact
	for _, env := range envelopes {
		if env.FactKind != cloud.EC2InstancePostureFactKind || env.IsTombstone {
			continue
		}
		posture, err := schemadecode.DecodeEC2InstancePosture(env)
		if err != nil {
			q, ok, fatal := factdecode.PartitionDecodeFailures(env, err)
			if fatal != nil {
				return nil, fatal
			}
			if ok {
				quarantined = append(quarantined, q)
			}
			continue
		}
		uid, instanceID, ok := ec2InternetExposureIdentity(posture)
		if !ok {
			continue
		}
		t.ec2PostureByUID[uid] = ec2PostureInfo{
			factID:     env.FactID,
			publicIP:   payloadcore.CloneBoolPointer(posture.PublicIPAssociated),
			instanceID: instanceID,
		}
		arn := payloadcore.DerefStringTrimmed(posture.ARN)
		if _, exists := t.resourcesByUID[uid]; !exists {
			t.addResource(env.FactID, env.ScopeID, true, awsv1.Resource{
				AccountID:    posture.AccountID,
				Region:       posture.Region,
				ResourceType: awsv1.ResourceTypeEC2Instance,
				ResourceID:   instanceID,
				ARN:          payloadcore.StringPointer(arn),
			})
		}
	}
	return quarantined, nil
}

func (t *indirectTopology) isLocalResource(uid string) bool {
	res, ok := t.resourcesByUID[uid]
	if !ok || !res.local {
		return false
	}
	return t.scopeID == "" || res.scopeID == "" || res.scopeID == t.scopeID
}

func (t *indirectTopology) addResource(factID, scopeID string, local bool, res awsv1.Resource) {
	uid := cloudjoin.CloudResourceUID(res.AccountID, res.Region, res.ResourceType, res.ResourceID)
	if existing, exists := t.resourcesByUID[uid]; exists && existing.local && !local {
		return
	}
	arn := payloadcore.DerefStringTrimmed(res.ARN)
	attrs := payloadcore.PayloadMap(res.Attributes, "attributes")
	if len(attrs) == 0 {
		attrs = res.Attributes
	}
	rec := indirectResource{
		uid:          uid,
		factID:       factID,
		scopeID:      scopeID,
		local:        local,
		accountID:    res.AccountID,
		region:       res.Region,
		resourceType: res.ResourceType,
		resourceID:   res.ResourceID,
		arn:          arn,
		attrs:        attrs,
		raw:          res,
	}
	t.resourcesByUID[uid] = rec
	if arn != "" {
		t.uidsByARN[arn] = appendUnique(t.uidsByARN[arn], uid)
	}
	if res.ResourceID != "" {
		t.uidsByID[res.ResourceID] = appendUnique(t.uidsByID[res.ResourceID], uid)
	}
	for _, anchor := range res.CorrelationAnchors {
		if a := normalizeOriginHost(anchor); a != "" {
			t.anchorUIDs[a] = appendUnique(t.anchorUIDs[a], uid)
		}
	}

	switch res.ResourceType {
	case awsv1.ResourceTypeELBv2LoadBalancer:
		t.addLoadBalancer(rec)
	case awsv1.ResourceTypeELBv2Listener:
		port := payloadcore.PayloadInt(attrs, "port")
		proto := strings.ToUpper(payloadcore.PayloadString(attrs, "protocol"))
		lbRef := strings.TrimSpace(payloadcore.PayloadString(attrs, "load_balancer_arn"))
		t.listeners[uid] = indirectListener{res: rec, port: port, protocol: proto, lbRef: lbRef}
	case awsv1.ResourceTypeELBv2TargetGroup:
		t.targetGroups[uid] = indirectTargetGroup{
			res:        rec,
			port:       payloadcore.PayloadInt(attrs, "port"),
			protocol:   strings.ToUpper(payloadcore.PayloadString(attrs, "protocol")),
			targetType: strings.ToLower(payloadcore.PayloadString(attrs, "target_type")),
		}
	case awsv1.ResourceTypeWAFv2WebACL:
		t.addWAFv2WebACL(rec)
	case awsv1.ResourceTypeAutoScalingGroup:
		t.asgs[uid] = rec
	case "aws_cloudfront_distribution":
		t.addCloudFront(rec)
	}
}

func (t *indirectTopology) addLoadBalancer(rec indirectResource) {
	decoded, err := awsv1.DecodeResourceELBv2LoadBalancerAttributes(rec.raw)
	scheme := strings.ToLower(strings.TrimSpace(decoded.Scheme))
	lbType := strings.ToLower(strings.TrimSpace(decoded.LoadBalancerType))
	dnsHost := normalizeOriginHost(decoded.DNSName)
	if err != nil || scheme == "" {
		if s := strings.ToLower(strings.TrimSpace(payloadcore.PayloadString(rec.attrs, "scheme"))); s != "" {
			scheme = s
		}
		if tp := strings.ToLower(strings.TrimSpace(payloadcore.PayloadString(rec.attrs, "type"))); tp != "" {
			lbType = tp
		}
		if dnsHost == "" {
			dnsHost = normalizeOriginHost(payloadcore.PayloadString(rec.attrs, "dns_name"))
		}
	}
	if dnsHost != "" {
		t.lbUIDsByDNS[dnsHost] = appendUnique(t.lbUIDsByDNS[dnsHost], rec.uid)
	}
	t.lbs[rec.uid] = indirectLB{
		res:      rec,
		scheme:   scheme,
		lbType:   lbType,
		dnsHost:  dnsHost,
		internet: scheme == "internet-facing",
		internal: scheme == "internal",
		unknown:  scheme == "",
	}
}
