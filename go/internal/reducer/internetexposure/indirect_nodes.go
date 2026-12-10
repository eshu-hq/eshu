// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package internetexposure

import (
	"fmt"
	"sort"

	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
)

func (t *indirectTopology) collectNonInternetBackends() (internal map[string]string, unknownLB map[string]string) {
	internal = make(map[string]string)
	unknownLB = make(map[string]string)
	for _, lbUID := range sortedStringKeys(t.lbs) {
		lb := t.lbs[lbUID]
		if lb.internet {
			continue
		}
		for _, lisUID := range sortedUniqueStrings(t.listenersByLB[lbUID]) {
			var routes []indirectRouteHop
			routes = append(routes, t.routesByListener[lisUID]...)
			for _, ruleUID := range sortedUniqueStrings(t.rulesByListener[lisUID]) {
				routes = append(routes, t.routesByRule[ruleUID]...)
			}
			for _, route := range routes {
				for _, bh := range t.tgBackends(route.tgUID) {
					if !t.isLocalResource(bh.backendUID) {
						continue
					}
					if lb.unknown {
						if existing, ok := unknownLB[bh.backendUID]; !ok || lbUID < existing {
							unknownLB[bh.backendUID] = lbUID
						}
					} else if lb.internal {
						internal[bh.backendUID] = mergeWAFPosture(internal[bh.backendUID], t.wafPostureFor(lbUID))
					}
				}
			}
		}
	}
	return internal, unknownLB
}

func (t *indirectTopology) buildNodeRows(
	exposedByBackend map[string][]indirectEdgeCandidate,
	internalBackends map[string]string,
	unknownBackends map[string]string,
) ([]map[string]any, bool) {
	seenUIDs := make(map[string]struct{})
	for uid := range exposedByBackend {
		seenUIDs[uid] = struct{}{}
	}
	for uid := range internalBackends {
		seenUIDs[uid] = struct{}{}
	}
	for uid := range unknownBackends {
		seenUIDs[uid] = struct{}{}
	}
	for uid, rec := range t.resourcesByUID {
		if isLambdaResource(rec) && t.isLocalResource(uid) {
			seenUIDs[uid] = struct{}{}
		}
	}

	uids := make([]string, 0, len(seenUIDs))
	for uid := range seenUIDs {
		uids = append(uids, uid)
	}
	sort.Strings(uids)

	rows := make([]map[string]any, 0, len(uids))
	targetsEC2 := false
	for _, uid := range uids {
		res, hasRes := t.resourcesByUID[uid]
		if hasRes && res.resourceType == awsv1.ResourceTypeEC2Instance {
			targetsEC2 = true
		} else if _, hasPosture := t.ec2PostureByUID[uid]; hasPosture {
			targetsEC2 = true
		}

		cands := exposedByBackend[uid]
		_, isUnknown := unknownBackends[uid]
		wafPosture, isInternal := internalBackends[uid]

		var assessment ExposureAssessment
		if hasRes && isLambdaResource(res) {
			assessment = t.buildLambdaExposureAssessment(uid, cands, isInternal, isUnknown)
		} else {
			assessment = t.deriveBackendExposureAssessment(uid, cands, isInternal, isUnknown)
		}

		if row, ok := t.buildNodeRow(uid, res, hasRes, cands, wafPosture, isInternal, unknownBackends, assessment); ok {
			rows = append(rows, row)
		}
	}

	sort.Slice(rows, func(i, j int) bool {
		ui, _ := rows[i]["uid"].(string)
		uj, _ := rows[j]["uid"].(string)
		return ui < uj
	})
	return rows, targetsEC2
}

func (t *indirectTopology) buildNodeRow(
	uid string,
	res indirectResource,
	hasRes bool,
	cands []indirectEdgeCandidate,
	wafPosture string,
	isInternal bool,
	unknownBackends map[string]string,
	assessment ExposureAssessment,
) (map[string]any, bool) {
	if len(cands) > 0 && isExposedTier(assessment.Tier) {
		best := pickSummaryCandidate(cands)
		return map[string]any{
			"uid":                 uid,
			"indirectly_exposed":  true,
			"state":               IndirectExposureStateExposed,
			"reason":              t.exposedReason(uid, best.exposureMode),
			"entry_point_uid":     best.entryPointUID,
			"hop_count":           best.hopCount,
			"via_uids":            payloadcore.NonNilStrings(best.viaUIDs),
			"waf_posture":         best.wafPosture,
			"origin_bypass_risk":  best.originBypassRisk,
			"exposure_tier":       exposureTierValue(assessment.Tier),
			"open_internet_ports": assessment.OpenInternetPorts,
			"source_fact_id":      t.nodeSourceFactID(uid, best.factIDs),
		}, true
	}
	if hasRes && isLambdaResource(res) && isExposedTier(assessment.Tier) {
		return t.buildNonEdgeNodeRow(uid, true, IndirectExposureStateExposed, assessment.Reason, "", WAFPostureNoWAF, assessment, nil), true
	}
	if lbUID, ok := unknownBackends[uid]; ok {
		return t.buildNonEdgeNodeRow(uid, false, IndirectExposureStateUnknown, "load_balancer_scheme_unknown", lbUID, WAFPostureUnknown, assessment, []string{t.resourcesByUID[lbUID].factID}), true
	}
	if hasRes && isLambdaResource(res) && assessment.Ambiguous {
		return t.buildNonEdgeNodeRow(uid, nil, IndirectExposureStateUnknown, assessment.Reason, "", WAFPostureUnknown, assessment, nil), true
	}
	if isInternal {
		return t.buildNonEdgeNodeRow(uid, false, IndirectExposureStateNotExposed, "internal_load_balancer_only", "", wafPosture, assessment, nil), true
	}
	if hasRes && isLambdaResource(res) {
		return t.buildNonEdgeNodeRow(uid, false, IndirectExposureStateNotExposed, assessment.Reason, "", WAFPostureUnknown, assessment, nil), true
	}
	return nil, false
}

func (t *indirectTopology) buildNonEdgeNodeRow(
	uid string,
	indirectlyExposed any,
	state string,
	reason string,
	entryPointUID string,
	wafPosture string,
	assessment ExposureAssessment,
	fallbackFactIDs []string,
) map[string]any {
	return map[string]any{
		"uid":                 uid,
		"indirectly_exposed":  indirectlyExposed,
		"state":               state,
		"reason":              reason,
		"entry_point_uid":     entryPointUID,
		"hop_count":           0,
		"via_uids":            []string{},
		"waf_posture":         wafPosture,
		"origin_bypass_risk":  false,
		"exposure_tier":       exposureTierValue(assessment.Tier),
		"open_internet_ports": assessment.OpenInternetPorts,
		"source_fact_id":      t.nodeSourceFactID(uid, fallbackFactIDs),
	}
}

func (t *indirectTopology) deriveBackendExposureAssessment(
	uid string,
	cands []indirectEdgeCandidate,
	internalOnly bool,
	unknownLB bool,
) ExposureAssessment {
	var publicIP *bool
	if posture, ok := t.ec2PostureByUID[uid]; ok {
		publicIP = posture.publicIP
	}
	if len(cands) > 0 {
		ports := make([]int, 0, len(cands))
		for _, cand := range cands {
			ports = append(ports, candidatePorts(cand)...)
		}
		return DeriveEC2ExposureTier(EC2ExposureTierInput{
			PublicIPAssociated:     publicIP,
			IndirectExposed:        true,
			IndirectReachablePorts: ports,
		})
	}
	if unknownLB {
		return ExposureAssessment{
			Tier:              "",
			OpenInternetPorts: []int{},
			Reason:            "load_balancer_scheme_unknown",
			Ambiguous:         true,
		}
	}
	return DeriveEC2ExposureTier(EC2ExposureTierInput{
		PublicIPAssociated: publicIP,
		InternalOnlyLB:     internalOnly,
	})
}

func (t *indirectTopology) exposedReason(uid, mode string) string {
	if posture, ok := t.ec2PostureByUID[uid]; ok && posture.publicIP != nil {
		if !*posture.publicIP {
			return "private_ip_behind_" + mode
		}
		return "public_ip_also_behind_" + mode
	}
	return "exposed_behind_" + mode
}

func (t *indirectTopology) nodeSourceFactID(uid string, fallbackIDs []string) string {
	if posture, ok := t.ec2PostureByUID[uid]; ok && posture.factID != "" {
		return posture.factID
	}
	if res, ok := t.resourcesByUID[uid]; ok && res.factID != "" {
		return res.factID
	}
	for _, id := range payloadcore.UniqueSortedStrings(fallbackIDs) {
		if id != "" {
			return id
		}
	}
	return ""
}

func candidatePorts(c indirectEdgeCandidate) []int {
	if len(c.ports) > 0 {
		return c.ports
	}
	if c.port > 0 {
		return []int{c.port}
	}
	return nil
}

func pickBetterEdgeCandidate(a, b indirectEdgeCandidate) indirectEdgeCandidate {
	mergedPorts := mergeOpenInternetPorts(candidatePorts(a), candidatePorts(b))
	if a.originBypassRisk != b.originBypassRisk {
		if b.originBypassRisk {
			b.factIDs = mergeFacts(a.factIDs, b.factIDs)
			b.ports = mergedPorts
			return b
		}
		a.factIDs = mergeFacts(a.factIDs, b.factIDs)
		a.ports = mergedPorts
		return a
	}
	if b.hopCount != a.hopCount && b.hopCount < a.hopCount {
		b.factIDs = mergeFacts(a.factIDs, b.factIDs)
		b.ports = mergedPorts
		return b
	}
	if b.hopCount == a.hopCount && fmt.Sprintf("%s:%d:%v", b.exposureMode, b.port, b.viaUIDs) < fmt.Sprintf("%s:%d:%v", a.exposureMode, a.port, a.viaUIDs) {
		b.factIDs = mergeFacts(a.factIDs, b.factIDs)
		b.ports = mergedPorts
		return b
	}
	a.factIDs = mergeFacts(a.factIDs, b.factIDs)
	a.ports = mergedPorts
	return a
}

func pickSummaryCandidate(cands []indirectEdgeCandidate) indirectEdgeCandidate {
	sorted := slicesClone(cands)
	sort.Slice(sorted, func(i, j int) bool {
		ci, cj := sorted[i], sorted[j]
		if (ci.exposureMode == ExposureModeCloudFrontOrigin) != (cj.exposureMode == ExposureModeCloudFrontOrigin) {
			return ci.exposureMode == ExposureModeCloudFrontOrigin
		}
		if ci.originBypassRisk != cj.originBypassRisk {
			return ci.originBypassRisk
		}
		if ci.hopCount != cj.hopCount {
			return ci.hopCount < cj.hopCount
		}
		return ci.entryPointUID < cj.entryPointUID
	})
	return sorted[0]
}

func slicesClone[T any](in []T) []T {
	out := make([]T, len(in))
	copy(out, in)
	return out
}

func mergeFacts(a, b []string) []string {
	merged := make([]string, 0, len(a)+len(b))
	merged = append(merged, a...)
	merged = append(merged, b...)
	return payloadcore.UniqueSortedStrings(merged)
}

func appendUnique(items []string, item string) []string {
	for _, existing := range items {
		if existing == item {
			return items
		}
	}
	return append(items, item)
}

func sortedUniqueStrings(items []string) []string {
	return payloadcore.UniqueSortedStrings(items)
}

func sortedStringKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
