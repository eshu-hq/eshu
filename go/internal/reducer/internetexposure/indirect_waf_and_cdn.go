// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package internetexposure

import (
	"net"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu-sdk/factschema"
	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	cloudflarev1 "github.com/eshu-hq/eshu-sdk/factschema/cloudflare/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
)

type wafACLPosture struct {
	posture string
}

type cloudFrontOrigin struct {
	domainHost        string
	customHeaderNames []string
	originAccessCtrl  string
}

type cloudFrontMeta struct {
	res      indirectResource
	enabled  bool
	webACLID string
	origins  []cloudFrontOrigin
	aliases  []string
}

type apigwIntegrationLink struct {
	apiUID    string
	targetUID string
	factID    string
}

func (t *indirectTopology) addWAFv2WebACL(rec indirectResource) {
	decoded, err := awsv1.DecodeResourceWAFv2WebACLAttributes(rec.raw)
	hasL7 := false
	if err == nil {
		if decoded.HasL7ManagedRules != nil {
			hasL7 = *decoded.HasL7ManagedRules
		} else if len(decoded.ManagedRuleGroups) > 0 {
			hasL7 = true
		}
	}
	if !hasL7 {
		if refs := payloadcore.MapSlice(rec.attrs["managed_rule_set_refs"]); len(refs) > 0 {
			hasL7 = true
		}
	}
	if hasL7 {
		t.wafByACLUID[rec.uid] = wafACLPosture{posture: WAFPostureProtectedL7}
		return
	}
	t.wafByACLUID[rec.uid] = wafACLPosture{posture: WAFPostureWAFNoL7Rules}
}

func (t *indirectTopology) attachWAFToResource(targetUID, wafUID string, wafResolved bool) {
	incoming := WAFPostureUnknown
	if wafResolved {
		if acl, ok := t.wafByACLUID[wafUID]; ok {
			incoming = acl.posture
		}
	}
	existing := t.resourceWAF[targetUID]
	t.resourceWAF[targetUID] = mergeWAFPosture(existing, incoming)
}

func (t *indirectTopology) resolveCloudFrontWebACLAttr(cfUID string) {
	cf, ok := t.cfDistributions[cfUID]
	if !ok || cf.webACLID == "" {
		return
	}
	wafUID, resolved := t.resolveEndpoint(cf.webACLID, cf.webACLID)
	t.attachWAFToResource(cfUID, wafUID, resolved)
}

func (t *indirectTopology) wafPostureFor(uid string) string {
	posture := t.resourceWAF[uid]
	if cf, ok := t.cfDistributions[uid]; ok {
		for _, alias := range cf.aliases {
			if p := t.cloudflareWAF[alias]; p != "" {
				posture = mergeWAFPosture(posture, p)
			}
		}
		if posture == "" && (t.cloudflareWAFTruncated || t.globalExposureTruncated) {
			return WAFPostureUnknown
		}
	}
	if posture == "" {
		return WAFPostureNoWAF
	}
	return posture
}

func mergeWAFPosture(existing, incoming string) string {
	rank := map[string]int{
		"":                     0,
		WAFPostureNoWAF:        1,
		WAFPostureUnknown:      2,
		WAFPostureWAFNoL7Rules: 3,
		WAFPostureProtectedL7:  4,
	}
	if rank[incoming] > rank[existing] {
		return incoming
	}
	return existing
}

func (t *indirectTopology) indexCloudflareEnvelopes(envelopes []facts.Envelope) error {
	for _, env := range envelopes {
		if env.FactKind != factschema.FactKindCloudflareWAFRuleset || env.IsTombstone {
			continue
		}
		ruleset, err := factschema.DecodeCloudflareWAFRuleset(schemadecode.FactschemaEnvelope(env))
		if err != nil {
			continue
		}
		if ruleset.Enabled != nil && !*ruleset.Enabled {
			continue
		}
		posture := WAFPostureWAFNoL7Rules
		if cloudflareWAFRulesetHasManagedL7Rules(ruleset) {
			posture = WAFPostureProtectedL7
		}
		zoneKey := normalizeOriginHost(payloadcore.DerefString(ruleset.ZoneName))
		if zoneKey != "" {
			t.cloudflareWAF[zoneKey] = mergeWAFPosture(t.cloudflareWAF[zoneKey], posture)
		}
		for _, anchor := range ruleset.CorrelationAnchors {
			if a := normalizeOriginHost(anchor); a != "" {
				t.cloudflareWAF[a] = mergeWAFPosture(t.cloudflareWAF[a], posture)
			}
		}
	}
	return nil
}

func cloudflareWAFRulesetHasManagedL7Rules(ruleset cloudflarev1.WAFRuleset) bool {
	if ruleset.EnabledRuleCount != nil && *ruleset.EnabledRuleCount <= 0 {
		return false
	}
	if ruleset.EnabledRuleCount == nil && len(ruleset.RuleSummaries) > 0 && !hasEnabledRuleSummary(ruleset.RuleSummaries) {
		return false
	}
	if hasNonEmptyString(ruleset.ManagedRulesetRefs) {
		return true
	}
	isManaged := strings.EqualFold(strings.TrimSpace(ruleset.Phase), "http_request_firewall_managed") ||
		strings.EqualFold(strings.TrimSpace(ruleset.Kind), "managed")
	if !isManaged {
		return false
	}
	if ruleset.EnabledRuleCount != nil && *ruleset.EnabledRuleCount > 0 {
		return true
	}
	return hasEnabledRuleSummary(ruleset.RuleSummaries)
}

func hasNonEmptyString(items []string) bool {
	for _, item := range items {
		if strings.TrimSpace(item) != "" {
			return true
		}
	}
	return false
}

func hasEnabledRuleSummary(summaries []cloudflarev1.WAFRuleSummary) bool {
	for _, summary := range summaries {
		if summary.Enabled {
			return true
		}
	}
	return false
}

func (t *indirectTopology) addCloudFront(rec indirectResource) {
	enabled := true
	if val, ok := rec.attrs["enabled"]; ok {
		if b, isBool := val.(bool); isBool {
			enabled = b
		}
	}
	var origins []cloudFrontOrigin
	for _, item := range payloadcore.MapSlice(rec.attrs["origins"]) {
		host := normalizeOriginHost(payloadcore.PayloadString(item, "domain_name"))
		if host == "" {
			continue
		}
		origins = append(origins, cloudFrontOrigin{
			domainHost:        host,
			customHeaderNames: payloadcore.ToStringSlice(item["custom_header_names"]),
			originAccessCtrl:  strings.TrimSpace(payloadcore.PayloadString(item, "origin_access_control_id")),
		})
	}
	var aliases []string
	for _, alias := range payloadcore.ToStringSlice(rec.attrs["aliases"]) {
		if host := normalizeOriginHost(alias); host != "" {
			aliases = append(aliases, host)
		}
	}
	t.cfDistributions[rec.uid] = cloudFrontMeta{
		res:      rec,
		enabled:  enabled,
		webACLID: strings.TrimSpace(payloadcore.PayloadString(rec.attrs, "web_acl_id")),
		origins:  origins,
		aliases:  aliases,
	}
}

func (t *indirectTopology) composeCloudFrontCandidates() []indirectEdgeCandidate {
	var out []indirectEdgeCandidate
	for _, cfUID := range sortedStringKeys(t.cfDistributions) {
		cf := t.cfDistributions[cfUID]
		if !cf.enabled {
			continue
		}
		cfWAF := t.wafPostureFor(cfUID)
		for _, origin := range cf.origins {
			lbUIDs := t.lbUIDsByDNS[origin.domainHost]
			if len(lbUIDs) > 1 {
				t.unresolvedCount++
				continue
			}
			if len(lbUIDs) == 1 {
				lbUID := lbUIDs[0]
				lb := t.lbs[lbUID]
				albWAF := t.wafPostureFor(lbUID)
				bypass := false
				if lb.internet {
					missingOriginHeaders := len(origin.customHeaderNames) == 0
					if missingOriginHeaders || albWAF == WAFPostureNoWAF {
						bypass = true
					}
				}
				cands := t.expandLBBackends(lbUID, cfUID, ExposureModeCloudFrontOrigin, []string{lbUID}, cfWAF, bypass)
				for idx := range cands {
					if cands[idx].port <= 0 {
						cands[idx].port = 443
					}
					if cands[idx].protocol == "" {
						cands[idx].protocol = "HTTPS"
					}
					cands[idx].factIDs = append(cands[idx].factIDs, cf.res.factID)
				}
				out = append(out, cands...)
				continue
			}
			// Direct non-LB origin matching unique CloudResource anchor.
			anchorMatches := t.anchorUIDs[origin.domainHost]
			if len(anchorMatches) > 1 {
				t.unresolvedCount++
				continue
			}
			if len(anchorMatches) == 1 {
				targetUID := anchorMatches[0]
				if targetUID == cfUID {
					continue
				}
				out = append(out, indirectEdgeCandidate{
					backendUID:       targetUID,
					entryPointUID:    cfUID,
					exposureMode:     ExposureModeCloudFrontOrigin,
					viaUIDs:          []string{},
					hopCount:         1,
					port:             443,
					protocol:         "HTTPS",
					wafPosture:       cfWAF,
					originBypassRisk: origin.originAccessCtrl == "" && cfWAF == WAFPostureNoWAF,
					factIDs:          []string{cf.res.factID, t.resourcesByUID[targetUID].factID},
				})
			}
		}
	}
	return out
}

func (t *indirectTopology) composeAPIGWCandidates() []indirectEdgeCandidate {
	var out []indirectEdgeCandidate
	for _, link := range t.apigwRestInts {
		if !t.apiGatewayIsPubliclyExposable(link.apiUID, false) {
			continue
		}
		apiFact := t.resourcesByUID[link.apiUID].factID
		dstRes := t.resourcesByUID[link.targetUID]
		waf := t.wafPostureFor(link.apiUID)
		out = append(out, indirectEdgeCandidate{
			backendUID:       link.targetUID,
			entryPointUID:    link.apiUID,
			exposureMode:     ExposureModeAPIGWLambda,
			viaUIDs:          []string{},
			hopCount:         1,
			port:             443,
			protocol:         "HTTPS",
			wafPosture:       waf,
			originBypassRisk: waf == WAFPostureNoWAF,
			factIDs:          []string{apiFact, dstRes.factID, link.factID},
		})
	}

	apiUIDs := sortedStringKeys(t.apigwV2Routes)
	for _, apiUID := range apiUIDs {
		if !t.apiGatewayIsPubliclyExposable(apiUID, true) {
			continue
		}
		apiFact := t.resourcesByUID[apiUID].factID
		waf := t.wafPostureFor(apiUID)
		routes := append([]string(nil), t.apigwV2Routes[apiUID]...)
		sort.Strings(routes)
		for _, routeUID := range routes {
			ints := append([]string(nil), t.apigwV2Ints[routeUID]...)
			sort.Strings(ints)
			for _, intUID := range ints {
				for _, bh := range t.apigwV2Targets[intUID] {
					via := []string{routeUID, intUID}
					out = append(out, indirectEdgeCandidate{
						backendUID:       bh.backendUID,
						entryPointUID:    apiUID,
						exposureMode:     ExposureModeAPIGWLambda,
						viaUIDs:          via,
						hopCount:         len(via) + 1,
						port:             443,
						protocol:         "HTTPS",
						wafPosture:       waf,
						originBypassRisk: waf == WAFPostureNoWAF,
						factIDs:          append([]string{apiFact, t.resourcesByUID[routeUID].factID, t.resourcesByUID[intUID].factID}, bh.factIDs...),
					})
				}
				for _, bh := range t.apigwV2VPCLinks[intUID] {
					via := []string{routeUID, intUID}
					out = append(out, indirectEdgeCandidate{
						backendUID:       bh.backendUID,
						entryPointUID:    apiUID,
						exposureMode:     ExposureModeAPIGWVPCLink,
						viaUIDs:          via,
						hopCount:         len(via) + 1,
						port:             443,
						protocol:         "HTTPS",
						wafPosture:       waf,
						originBypassRisk: waf == WAFPostureNoWAF,
						factIDs:          append([]string{apiFact, t.resourcesByUID[routeUID].factID, t.resourcesByUID[intUID].factID}, bh.factIDs...),
					})
				}
			}
		}
	}
	return out
}

func (t *indirectTopology) apiGatewayIsPubliclyExposable(apiUID string, isV2 bool) bool {
	res := t.resourcesByUID[apiUID]
	if payloadBoolAttr(res.attrs, "disable_execute_api_endpoint") {
		return false
	}
	epTypes := extractAPIGWEndpointTypes(res.attrs)
	if len(epTypes) == 0 {
		// HTTP API v2 is public REGIONAL by default when endpoint_types is
		// omitted; REST API v1 requires explicit EDGE or REGIONAL evidence.
		return isV2
	}
	hasPublic := false
	for _, et := range epTypes {
		switch strings.ToUpper(strings.TrimSpace(et)) {
		case "PRIVATE":
			return false
		case "EDGE", "REGIONAL":
			hasPublic = true
		}
	}
	return hasPublic
}

func normalizeOriginHost(raw string) string {
	host := strings.TrimSpace(strings.ToLower(raw))
	host = strings.TrimSuffix(host, ".")
	if host == "" {
		return ""
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		return h
	}
	return host
}
