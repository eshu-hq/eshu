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
	workloadAssessments := make(map[string]ExposureAssessment, len(uids))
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
		workloadAssessments[uid] = assessment

		if len(cands) > 0 {
			best := pickSummaryCandidate(cands)
			reason := t.exposedReason(uid, best.exposureMode)
			sourceFactID := t.nodeSourceFactID(uid, best.factIDs)
			rows = append(rows, map[string]any{
				"uid":                 uid,
				"indirectly_exposed":  true,
				"state":               IndirectExposureStateExposed,
				"reason":              reason,
				"entry_point_uid":     best.entryPointUID,
				"hop_count":           best.hopCount,
				"via_uids":            payloadcore.NonNilStrings(best.viaUIDs),
				"waf_posture":         best.wafPosture,
				"origin_bypass_risk":  best.originBypassRisk,
				"exposure_tier":       exposureTierValue(assessment.Tier),
				"open_internet_ports": assessment.OpenInternetPorts,
				"source_fact_id":      sourceFactID,
			})
			continue
		}
		if hasRes && isLambdaResource(res) && isExposedTier(assessment.Tier) {
			rows = append(rows, map[string]any{
				"uid":                 uid,
				"indirectly_exposed":  true,
				"state":               IndirectExposureStateExposed,
				"reason":              assessment.Reason,
				"entry_point_uid":     "",
				"hop_count":           0,
				"via_uids":            []string{},
				"waf_posture":         WAFPostureNoWAF,
				"origin_bypass_risk":  false,
				"exposure_tier":       exposureTierValue(assessment.Tier),
				"open_internet_ports": assessment.OpenInternetPorts,
				"source_fact_id":      t.nodeSourceFactID(uid, nil),
			})
			continue
		}
		if lbUID, ok := unknownBackends[uid]; ok {
			rows = append(rows, map[string]any{
				"uid":                 uid,
				"indirectly_exposed":  false,
				"state":               IndirectExposureStateUnknown,
				"reason":              "load_balancer_scheme_unknown",
				"entry_point_uid":     lbUID,
				"hop_count":           0,
				"via_uids":            []string{},
				"waf_posture":         WAFPostureUnknown,
				"origin_bypass_risk":  false,
				"exposure_tier":       exposureTierValue(assessment.Tier),
				"open_internet_ports": assessment.OpenInternetPorts,
				"source_fact_id":      t.nodeSourceFactID(uid, []string{t.resourcesByUID[lbUID].factID}),
			})
			continue
		}
		if isInternal {
			rows = append(rows, map[string]any{
				"uid":                 uid,
				"indirectly_exposed":  false,
				"state":               IndirectExposureStateNotExposed,
				"reason":              "internal_load_balancer_only",
				"entry_point_uid":     "",
				"hop_count":           0,
				"via_uids":            []string{},
				"waf_posture":         wafPosture,
				"origin_bypass_risk":  false,
				"exposure_tier":       exposureTierValue(assessment.Tier),
				"open_internet_ports": assessment.OpenInternetPorts,
				"source_fact_id":      t.nodeSourceFactID(uid, nil),
			})
			continue
		}
		if hasRes && isLambdaResource(res) {
			state := IndirectExposureStateNotExposed
			if assessment.Ambiguous {
				state = IndirectExposureStateUnknown
			}
			rows = append(rows, map[string]any{
				"uid":                 uid,
				"indirectly_exposed":  false,
				"state":               state,
				"reason":              assessment.Reason,
				"entry_point_uid":     "",
				"hop_count":           0,
				"via_uids":            []string{},
				"waf_posture":         WAFPostureUnknown,
				"origin_bypass_risk":  false,
				"exposure_tier":       exposureTierValue(assessment.Tier),
				"open_internet_ports": assessment.OpenInternetPorts,
				"source_fact_id":      t.nodeSourceFactID(uid, nil),
			})
		}
	}

	rows = append(rows, t.buildECRImageExposureRows(workloadAssessments)...)
	sort.Slice(rows, func(i, j int) bool {
		ui, _ := rows[i]["uid"].(string)
		uj, _ := rows[j]["uid"].(string)
		return ui < uj
	})
	return rows, targetsEC2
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
