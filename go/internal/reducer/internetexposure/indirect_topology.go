// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package internetexposure

import (
	"sort"
	"strings"

	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
)

func (t *indirectTopology) indexRelationships(envelopes []facts.Envelope) {
	for _, env := range envelopes {
		if env.FactKind != cloud.AWSRelationshipFactKind || env.IsTombstone {
			continue
		}
		rel, err := schemadecode.DecodeAWSRelationship(env)
		if err != nil {
			continue
		}
		srcARN := payloadcore.DerefStringTrimmed(rel.SourceARN)
		dstARN := payloadcore.DerefStringTrimmed(rel.TargetARN)
		srcUID, srcOK := t.resolveEndpoint(srcARN, rel.SourceResourceID)
		dstUID, dstOK := t.resolveEndpoint(dstARN, rel.TargetResourceID)
		relAttrs := payloadcore.PayloadMap(rel.Attributes, "attributes")
		if len(relAttrs) == 0 {
			relAttrs = rel.Attributes
		}

		switch strings.ToLower(strings.TrimSpace(rel.RelationshipType)) {
		case awsRelELBv2LoadBalancerHasListener:
			if srcOK && dstOK {
				t.listenersByLB[srcUID] = appendUnique(t.listenersByLB[srcUID], dstUID)
			}
		case awsRelELBv2ListenerHasRule:
			if srcOK && dstOK {
				t.rulesByListener[srcUID] = appendUnique(t.rulesByListener[srcUID], dstUID)
				t.listenerByRule[dstUID] = srcUID
			}
		case awsRelELBv2ListenerRoutesToTargetGroup:
			if !srcOK || !dstOK {
				continue
			}
			t.indexListenerRouteToTG(env.FactID, srcUID, dstUID, relAttrs)
		case awsRelELBv2TargetGroupTargetsInstance:
			if !srcOK {
				continue
			}
			decoded, decErr := awsv1.DecodeRelationshipELBv2TargetGroupTargetsInstanceAttributes(rel)
			healthState := ""
			if decErr == nil {
				healthState = decoded.HealthState
			}
			if healthState == "" {
				healthState = payloadcore.PayloadString(relAttrs, "health_state")
			}
			if healthState == "" {
				healthState = payloadcore.PayloadString(relAttrs, "state")
			}
			switch strings.ToLower(strings.TrimSpace(healthState)) {
			case "unhealthy", "unused", "draining", "unavailable":
				t.skippedUnhealthyCount++
				continue
			}
			if !dstOK {
				t.unresolvedCount++
				continue
			}
			targetPort := 0
			if decErr == nil && decoded.TargetPort != nil {
				targetPort = int(*decoded.TargetPort)
			} else {
				targetPort = payloadcore.PayloadInt(relAttrs, "port")
			}
			t.tgDirectTargets[srcUID] = append(t.tgDirectTargets[srcUID], indirectBackendHop{
				backendUID:  dstUID,
				backendType: t.resourcesByUID[dstUID].resourceType,
				port:        targetPort,
				factIDs:     []string{env.FactID},
			})
		case awsRelAutoScalingGroupAttachedToTG:
			if !srcOK || !dstOK {
				continue
			}
			asgUID, tgUID := srcUID, dstUID
			if t.resourcesByUID[srcUID].resourceType == awsv1.ResourceTypeELBv2TargetGroup {
				asgUID, tgUID = dstUID, srcUID
			}
			t.asgsByTG[tgUID] = append(t.asgsByTG[tgUID], asgLink{asgUID: asgUID, factID: env.FactID})
		case awsRelAutoScalingGroupContainsInstance:
			if !srcOK {
				continue
			}
			if !dstOK {
				t.unresolvedCount++
				if tid := strings.TrimSpace(rel.TargetResourceID); tid != "" {
					t.asgUnresolvedEdges[srcUID+"\x00"+tid] = struct{}{}
				}
				if dstARN != "" {
					t.asgUnresolvedEdges[srcUID+"\x00"+dstARN] = struct{}{}
				}
				continue
			}
			t.asgInstances[srcUID] = append(t.asgInstances[srcUID], indirectBackendHop{
				backendUID:  dstUID,
				backendType: t.resourcesByUID[dstUID].resourceType,
				asgUID:      srcUID,
				factIDs:     []string{env.FactID},
			})
		case awsRelWAFv2WebACLProtectsResource:
			if dstOK {
				t.attachWAFToResource(dstUID, srcUID, srcOK)
			}
		case awsRelCloudFrontDistributionUsesWAFWebACL:
			if srcOK {
				t.attachWAFToResource(srcUID, dstUID, dstOK)
			}
		case awsRelAPIGatewayAPIIntegratesWithResource:
			if srcOK && dstOK {
				t.apigwRestInts = append(t.apigwRestInts, apigwIntegrationLink{apiUID: srcUID, targetUID: dstUID, factID: env.FactID})
			}
		case awsRelAPIGatewayV2APIHasRoute:
			if srcOK && dstOK {
				t.apigwV2Routes[srcUID] = appendUnique(t.apigwV2Routes[srcUID], dstUID)
			}
		case awsRelAPIGatewayV2RouteUsesIntegration:
			if srcOK && dstOK {
				t.apigwV2Ints[srcUID] = appendUnique(t.apigwV2Ints[srcUID], dstUID)
			}
		case awsRelAPIGatewayV2IntegrationTargetsLmbda:
			if srcOK && dstOK {
				t.apigwV2Targets[srcUID] = append(t.apigwV2Targets[srcUID], indirectBackendHop{
					backendUID: dstUID, backendType: t.resourcesByUID[dstUID].resourceType, factIDs: []string{env.FactID},
				})
			}
		case awsRelAPIGatewayV2IntegrationUsesVPCLink:
			if srcOK && dstOK {
				t.apigwV2VPCLinks[srcUID] = append(t.apigwV2VPCLinks[srcUID], indirectBackendHop{
					backendUID: dstUID, backendType: t.resourcesByUID[dstUID].resourceType, factIDs: []string{env.FactID},
				})
			}
		}
	}
}

func (t *indirectTopology) indexListenerRouteToTG(factID, srcUID, tgUID string, relAttrs map[string]any) {
	if t.resourcesByUID[srcUID].resourceType == awsv1.ResourceTypeELBv2Rule {
		listenerUID := t.listenerByRule[srcUID]
		t.routesByRule[srcUID] = append(t.routesByRule[srcUID], indirectRouteHop{
			listenerUID: listenerUID,
			ruleUID:     srcUID,
			tgUID:       tgUID,
			factIDs:     []string{factID},
		})
		return
	}
	routes := payloadcore.MapSlice(relAttrs["routes"])
	matchedRule := false
	for _, r := range routes {
		if ruleARN := strings.TrimSpace(payloadcore.PayloadString(r, "rule_arn")); ruleARN != "" {
			if ruleUID, ok := t.resolveEndpoint(ruleARN, ruleARN); ok {
				matchedRule = true
				t.routesByListener[srcUID] = append(t.routesByListener[srcUID], indirectRouteHop{
					listenerUID: srcUID,
					ruleUID:     ruleUID,
					tgUID:       tgUID,
					factIDs:     []string{factID},
				})
			}
		}
	}
	if !matchedRule {
		t.routesByListener[srcUID] = append(t.routesByListener[srcUID], indirectRouteHop{
			listenerUID: srcUID,
			tgUID:       tgUID,
			factIDs:     []string{factID},
		})
	}
}

func (t *indirectTopology) applyListenerFallbackAttributes() {
	for lisUID, lis := range t.listeners {
		if lis.lbRef == "" {
			continue
		}
		if lbUID, ok := t.resolveEndpoint(lis.lbRef, lis.lbRef); ok {
			t.listenersByLB[lbUID] = appendUnique(t.listenersByLB[lbUID], lisUID)
		}
	}
	for _, asgUID := range sortedStringKeys(t.asgs) {
		t.applyASGInstanceIDsFallback(asgUID, t.asgs[asgUID])
	}
	for resUID, res := range t.resourcesByUID {
		if res.resourceType == "aws_cloudfront_distribution" {
			t.resolveCloudFrontWebACLAttr(resUID)
		}
	}
}

func (t *indirectTopology) applyASGInstanceIDsFallback(asgUID string, rec indirectResource) {
	decoded, err := awsv1.DecodeResourceAutoScalingGroupAttributes(rec.raw)
	var instanceIDs []string
	if err == nil {
		instanceIDs = decoded.InstanceIDs
	}
	if len(instanceIDs) == 0 {
		instanceIDs = payloadcore.ToStringSlice(rec.attrs["instance_ids"])
	}
	if len(instanceIDs) == 0 {
		return
	}
	existing := make(map[string]struct{}, len(t.asgInstances[asgUID]))
	for _, hop := range t.asgInstances[asgUID] {
		existing[hop.backendUID] = struct{}{}
	}
	for _, rawID := range instanceIDs {
		instID := strings.TrimSpace(rawID)
		if instID == "" {
			continue
		}
		dstUID, dstOK := t.resolveEndpoint(instID, instID)
		if !dstOK {
			if _, counted := t.asgUnresolvedEdges[asgUID+"\x00"+instID]; !counted {
				t.unresolvedCount++
			}
			continue
		}
		if _, dup := existing[dstUID]; dup {
			continue
		}
		existing[dstUID] = struct{}{}
		t.asgInstances[asgUID] = append(t.asgInstances[asgUID], indirectBackendHop{
			backendUID:  dstUID,
			backendType: t.resourcesByUID[dstUID].resourceType,
			asgUID:      asgUID,
			factIDs:     []string{rec.factID},
		})
	}
}

func (t *indirectTopology) resolveEndpoint(arn, id string) (string, bool) {
	for _, key := range []string{strings.TrimSpace(arn), strings.TrimSpace(id)} {
		if key == "" {
			continue
		}
		if uids := t.uidsByARN[key]; len(uids) == 1 {
			return uids[0], true
		} else if len(uids) > 1 {
			return "", false
		}
		if uids := t.uidsByID[key]; len(uids) == 1 {
			return uids[0], true
		} else if len(uids) > 1 {
			return "", false
		}
		if _, ok := t.resourcesByUID[key]; ok {
			return key, true
		}
	}
	return "", false
}

func (t *indirectTopology) composeExposureCandidates() []indirectEdgeCandidate {
	var out []indirectEdgeCandidate
	lbUIDs := sortedStringKeys(t.lbs)
	for _, lbUID := range lbUIDs {
		lb := t.lbs[lbUID]
		if !lb.internet || lb.lbType == "gateway" {
			continue
		}
		mode := ExposureModeALBTarget
		if lb.lbType == "network" {
			mode = ExposureModeNLBTarget
		}
		wafPosture := t.wafPostureFor(lbUID)
		bypassRisk := mode == ExposureModeALBTarget && wafPosture == WAFPostureNoWAF
		out = append(out, t.expandLBBackends(lbUID, lbUID, mode, nil, wafPosture, bypassRisk)...)
	}
	out = append(out, t.composeCloudFrontCandidates()...)
	out = append(out, t.composeAPIGWCandidates()...)
	return out
}

func (t *indirectTopology) expandLBBackends(
	lbUID string,
	entryPointUID string,
	mode string,
	prefixVia []string,
	wafPosture string,
	bypassRisk bool,
) []indirectEdgeCandidate {
	var out []indirectEdgeCandidate
	listenerUIDs := append([]string(nil), t.listenersByLB[lbUID]...)
	sort.Strings(listenerUIDs)

	for _, lisUID := range listenerUIDs {
		lis := t.listeners[lisUID]
		var routes []indirectRouteHop
		routes = append(routes, t.routesByListener[lisUID]...)
		for _, ruleUID := range sortedUniqueStrings(t.rulesByListener[lisUID]) {
			routes = append(routes, t.routesByRule[ruleUID]...)
		}
		for _, route := range routes {
			tg := t.targetGroups[route.tgUID]
			port := lis.port
			if port <= 0 {
				port = tg.port
			}
			protocol := lis.protocol
			if protocol == "" {
				protocol = tg.protocol
			}
			viaBase := append([]string(nil), prefixVia...)
			viaBase = append(viaBase, lisUID)
			if route.ruleUID != "" {
				viaBase = append(viaBase, route.ruleUID)
			}
			viaBase = append(viaBase, route.tgUID)

			chainFacts := []string{t.lbs[lbUID].res.factID, lis.res.factID, tg.res.factID}
			if route.ruleUID != "" {
				chainFacts = append(chainFacts, t.resourcesByUID[route.ruleUID].factID)
			}
			chainFacts = append(chainFacts, route.factIDs...)

			for _, bh := range t.tgBackends(route.tgUID) {
				via := append([]string(nil), viaBase...)
				if bh.asgUID != "" {
					via = append(via, bh.asgUID)
				}
				effPort := port
				if effPort <= 0 {
					effPort = bh.port
				}
				factsAll := append(append([]string(nil), chainFacts...), bh.factIDs...)
				out = append(out, indirectEdgeCandidate{
					backendUID:       bh.backendUID,
					entryPointUID:    entryPointUID,
					exposureMode:     mode,
					viaUIDs:          via,
					hopCount:         len(via) + 1,
					port:             effPort,
					protocol:         protocol,
					wafPosture:       wafPosture,
					originBypassRisk: bypassRisk,
					factIDs:          factsAll,
				})
			}
		}
	}
	return out
}

func (t *indirectTopology) tgBackends(tgUID string) []indirectBackendHop {
	var out []indirectBackendHop
	out = append(out, t.tgDirectTargets[tgUID]...)
	for _, asgLink := range t.asgsByTG[tgUID] {
		asgFact := t.resourcesByUID[asgLink.asgUID].factID
		for _, inst := range t.asgInstances[asgLink.asgUID] {
			hop := inst
			hop.factIDs = append(append([]string(nil), inst.factIDs...), asgLink.factID, asgFact)
			out = append(out, hop)
		}
	}
	return out
}
