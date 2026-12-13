// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package host

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

func emptyNotObservedResponse(query QueryEcho, scoped bool) Response {
	resp := Response{
		Found: false,
		Query: query,
		IngressEdge: IngressEdgeSection{
			Status:      statusNotObserved,
			EntryPoints: []EntryPoint{},
		},
		HostPostureAndCVEs: HostPostureSection{
			Status:                 statusNotObserved,
			Applications:           []SSMApplication{},
			EOLFindings:            []EOLFinding{},
			Advisories:             []AdvisoryFinding{},
			RunningContainerImages: []RunningContainerImage{},
			ToxicCombinations:      []ToxicFindingRef{},
		},
		IAMBlastRadius: IAMBlastRadiusSection{
			Status:               statusNotObserved,
			Roles:                []ResourceRef{},
			AssumableRoles:       []ResourceRef{},
			EscalationTargets:    []EscalationTarget{},
			BroadWildcardGrants:  []WildcardGrant{},
			EffectivePermissions: []EffectivePermission{},
		},
		VPCLateralReachability: VPCLateralReachabilitySection{
			Status:                  statusNotObserved,
			LateralPeers:            []LateralPeer{},
			UnrestrictedEgressRules: []UnrestrictedEgressRule{},
		},
		CodeAndIaCOwnership: CodeAndIaCOwnershipSection{
			Status:              statusNotObserved,
			TerraformHCLHandles: []TerraformHCLHandle{},
			DeploymentPipelines: []DeploymentPipelineRef{},
			Authoritative: AuthoritativeOwnership{
				Workloads:      []WorkloadOwnership{},
				TerraformState: []TerraformStateOwnership{},
				Repositories:   []RepositoryOwnership{},
			},
			HeuristicTagCandidates: []TagCorrelatedCandidate{},
		},
		ForensicLogLocations: ForensicLogLocationsSection{
			Status: statusNotObserved,
			Sinks:  []LogSink{},
		},
		ActiveSecurityFindings: ActiveSecurityFindingsSection{
			Status:   statusNotObserved,
			Findings: []HostSecurityFinding{},
		},
	}
	if scoped {
		resp.Scoped = true
		resp.WithheldSections = []string{withheldLateralAndCodePeers, withheldUnownedHostSignals}
	}
	attachPage(&resp, 0, query.Offset, query.Limit, false)
	return resp
}

func buildNotObservedOmissions(resp Response) []querycontract.TruthOmission {
	sections := []struct {
		name   string
		status string
	}{
		{"ingress_edge", resp.IngressEdge.Status},
		{"host_posture_and_cves", resp.HostPostureAndCVEs.Status},
		{"iam_blast_radius", resp.IAMBlastRadius.Status},
		{"vpc_lateral_reachability", resp.VPCLateralReachability.Status},
		{"code_and_iac_ownership", resp.CodeAndIaCOwnership.Status},
		{"forensic_log_locations", resp.ForensicLogLocations.Status},
		{"active_security_findings", resp.ActiveSecurityFindings.Status},
	}
	var omissions []querycontract.TruthOmission
	for _, s := range sections {
		if s.status == statusNotObserved {
			if slices.Contains(resp.WithheldSections, s.name) {
				omissions = append(omissions, querycontract.TruthOmission{
					Section: s.name,
					Detail:  "WITHHELD: section withheld from scoped caller due to access-scope grants",
					Total:   0,
				})
				continue
			}
			omissions = append(omissions, querycontract.TruthOmission{
				Section: s.name,
				Detail:  "NOT_OBSERVED: optional collector or domain evidence absent for host",
				Total:   0,
			})
		}
	}
	return omissions
}

func capStringSlice(items []string, maxLen int, truncated *bool) []string {
	if len(items) <= maxLen {
		return items
	}
	*truncated = true
	return items[:maxLen]
}

func capNestedSlices(resp *Response) bool {
	truncated := false
	for i := range resp.IngressEdge.EntryPoints {
		resp.IngressEdge.EntryPoints[i].ViaUIDs = capStringSlice(resp.IngressEdge.EntryPoints[i].ViaUIDs, 20, &truncated)
		resp.IngressEdge.EntryPoints[i].SourceFactIDs = capStringSlice(resp.IngressEdge.EntryPoints[i].SourceFactIDs, 15, &truncated)
	}
	for i := range resp.HostPostureAndCVEs.Advisories {
		resp.HostPostureAndCVEs.Advisories[i].CVEIDs = capStringSlice(resp.HostPostureAndCVEs.Advisories[i].CVEIDs, 20, &truncated)
		resp.HostPostureAndCVEs.Advisories[i].AdvisoryIDs = capStringSlice(resp.HostPostureAndCVEs.Advisories[i].AdvisoryIDs, 20, &truncated)
	}
	for i := range resp.HostPostureAndCVEs.ToxicCombinations {
		resp.HostPostureAndCVEs.ToxicCombinations[i].OmittedCollectors = capStringSlice(resp.HostPostureAndCVEs.ToxicCombinations[i].OmittedCollectors, 15, &truncated)
	}
	for i := range resp.IAMBlastRadius.EscalationTargets {
		resp.IAMBlastRadius.EscalationTargets[i].Primitives = capStringSlice(resp.IAMBlastRadius.EscalationTargets[i].Primitives, 25, &truncated)
	}
	for i := range resp.IAMBlastRadius.BroadWildcardGrants {
		resp.IAMBlastRadius.BroadWildcardGrants[i].Actions = capStringSlice(resp.IAMBlastRadius.BroadWildcardGrants[i].Actions, 25, &truncated)
	}
	for i := range resp.IAMBlastRadius.EffectivePermissions {
		resp.IAMBlastRadius.EffectivePermissions[i].Actions = capStringSlice(resp.IAMBlastRadius.EffectivePermissions[i].Actions, 25, &truncated)
		resp.IAMBlastRadius.EffectivePermissions[i].GrantSources = capStringSlice(resp.IAMBlastRadius.EffectivePermissions[i].GrantSources, 15, &truncated)
	}
	for i := range resp.VPCLateralReachability.LateralPeers {
		resp.VPCLateralReachability.LateralPeers[i].Protocols = capStringSlice(resp.VPCLateralReachability.LateralPeers[i].Protocols, 15, &truncated)
		resp.VPCLateralReachability.LateralPeers[i].PortRanges = capStringSlice(resp.VPCLateralReachability.LateralPeers[i].PortRanges, 15, &truncated)
	}
	for i := range resp.CodeAndIaCOwnership.HeuristicTagCandidates {
		resp.CodeAndIaCOwnership.HeuristicTagCandidates[i].MatchedTagKeys = capStringSlice(resp.CodeAndIaCOwnership.HeuristicTagCandidates[i].MatchedTagKeys, 15, &truncated)
	}
	for i := range resp.ForensicLogLocations.Sinks {
		resp.ForensicLogLocations.Sinks[i].LogSourceTypes = capStringSlice(resp.ForensicLogLocations.Sinks[i].LogSourceTypes, 15, &truncated)
	}
	for i := range resp.HostPostureAndCVEs.RunningContainerImages {
		if len(resp.HostPostureAndCVEs.RunningContainerImages[i].CVEs) > maxPerImageCVELimit {
			resp.HostPostureAndCVEs.RunningContainerImages[i].CVEs = resp.HostPostureAndCVEs.RunningContainerImages[i].CVEs[:maxPerImageCVELimit]
			truncated = true
		}
	}
	for i := range resp.ActiveSecurityFindings.Findings {
		resp.ActiveSecurityFindings.Findings[i].SourceServices = capStringSlice(resp.ActiveSecurityFindings.Findings[i].SourceServices, 16, &truncated)
	}
	return truncated
}

func trimLongestSectionSlice(resp *Response) bool {
	type sliceSlot struct {
		len  func() int
		trim func()
	}
	makeSlot := func() []sliceSlot {
		return []sliceSlot{
			{func() int { return len(resp.HostPostureAndCVEs.Applications) }, func() { resp.HostPostureAndCVEs.Applications = halveOrDrop(resp.HostPostureAndCVEs.Applications) }},
			{func() int { return len(resp.IAMBlastRadius.EffectivePermissions) }, func() {
				resp.IAMBlastRadius.EffectivePermissions = halveOrDrop(resp.IAMBlastRadius.EffectivePermissions)
			}},
			{func() int { return len(resp.VPCLateralReachability.LateralPeers) }, func() {
				resp.VPCLateralReachability.LateralPeers = halveOrDrop(resp.VPCLateralReachability.LateralPeers)
			}},
			{func() int { return len(resp.HostPostureAndCVEs.Advisories) }, func() { resp.HostPostureAndCVEs.Advisories = halveOrDrop(resp.HostPostureAndCVEs.Advisories) }},
			{func() int { return len(resp.VPCLateralReachability.UnrestrictedEgressRules) }, func() {
				resp.VPCLateralReachability.UnrestrictedEgressRules = halveOrDrop(resp.VPCLateralReachability.UnrestrictedEgressRules)
			}},
			{func() int { return len(resp.IAMBlastRadius.BroadWildcardGrants) }, func() { resp.IAMBlastRadius.BroadWildcardGrants = halveOrDrop(resp.IAMBlastRadius.BroadWildcardGrants) }},
			{func() int { return len(resp.IAMBlastRadius.EscalationTargets) }, func() { resp.IAMBlastRadius.EscalationTargets = halveOrDrop(resp.IAMBlastRadius.EscalationTargets) }},
			{func() int { return len(resp.IngressEdge.EntryPoints) }, func() { resp.IngressEdge.EntryPoints = halveOrDrop(resp.IngressEdge.EntryPoints) }},
			{func() int { return len(resp.HostPostureAndCVEs.ToxicCombinations) }, func() {
				resp.HostPostureAndCVEs.ToxicCombinations = halveOrDrop(resp.HostPostureAndCVEs.ToxicCombinations)
			}},
			{func() int { return len(resp.HostPostureAndCVEs.RunningContainerImages) }, func() {
				resp.HostPostureAndCVEs.RunningContainerImages = halveOrDrop(resp.HostPostureAndCVEs.RunningContainerImages)
			}},
			{func() int { return len(resp.CodeAndIaCOwnership.TerraformHCLHandles) }, func() {
				resp.CodeAndIaCOwnership.TerraformHCLHandles = halveOrDrop(resp.CodeAndIaCOwnership.TerraformHCLHandles)
			}},
			{func() int { return len(resp.CodeAndIaCOwnership.DeploymentPipelines) }, func() {
				resp.CodeAndIaCOwnership.DeploymentPipelines = halveOrDrop(resp.CodeAndIaCOwnership.DeploymentPipelines)
			}},
			{func() int { return len(resp.CodeAndIaCOwnership.Authoritative.Workloads) }, func() {
				resp.CodeAndIaCOwnership.Authoritative.Workloads = halveOrDrop(resp.CodeAndIaCOwnership.Authoritative.Workloads)
			}},
			{func() int { return len(resp.CodeAndIaCOwnership.Authoritative.TerraformState) }, func() {
				resp.CodeAndIaCOwnership.Authoritative.TerraformState = halveOrDrop(resp.CodeAndIaCOwnership.Authoritative.TerraformState)
			}},
			{func() int { return len(resp.CodeAndIaCOwnership.Authoritative.Repositories) }, func() {
				resp.CodeAndIaCOwnership.Authoritative.Repositories = halveOrDrop(resp.CodeAndIaCOwnership.Authoritative.Repositories)
			}},
			{func() int { return len(resp.CodeAndIaCOwnership.HeuristicTagCandidates) }, func() {
				resp.CodeAndIaCOwnership.HeuristicTagCandidates = halveOrDrop(resp.CodeAndIaCOwnership.HeuristicTagCandidates)
			}},
			{func() int { return len(resp.ForensicLogLocations.Sinks) }, func() { resp.ForensicLogLocations.Sinks = halveOrDrop(resp.ForensicLogLocations.Sinks) }},
			{func() int { return len(resp.ActiveSecurityFindings.Findings) }, func() {
				resp.ActiveSecurityFindings.Findings = halveOrDrop(resp.ActiveSecurityFindings.Findings)
			}},
			{func() int { return len(resp.HostPostureAndCVEs.EOLFindings) }, func() { resp.HostPostureAndCVEs.EOLFindings = halveOrDrop(resp.HostPostureAndCVEs.EOLFindings) }},
			{func() int { return len(resp.IAMBlastRadius.Roles) }, func() { resp.IAMBlastRadius.Roles = halveOrDrop(resp.IAMBlastRadius.Roles) }},
			{func() int { return len(resp.IAMBlastRadius.AssumableRoles) }, func() { resp.IAMBlastRadius.AssumableRoles = halveOrDrop(resp.IAMBlastRadius.AssumableRoles) }},
		}
	}
	slots := makeSlot()
	bestIdx := -1
	bestLen := 0
	for i := range slots {
		if n := slots[i].len(); n > bestLen {
			bestLen = n
			bestIdx = i
		}
	}
	if bestIdx < 0 {
		return false
	}
	slots[bestIdx].trim()
	return true
}

func halveOrDrop[T any](items []T) []T {
	n := len(items)
	if n > 1 {
		return items[:n/2]
	}
	return items[:0]
}

func scopedFetchLimit(limit int) int {
	if limit*5 > scopedSectionFetchCap {
		return limit * 5
	}
	return scopedSectionFetchCap
}

func sectionFetchLimit(scoped bool, limit int) int {
	if scoped {
		return scopedFetchLimit(limit)
	}
	return limit + 1
}

func trimToLimit[T any](items []T, limit int) ([]T, bool) {
	if limit <= 0 || len(items) <= limit {
		return items, false
	}
	return items[:limit], true
}

func enforceResponseBudget(resp Response, truth *querycontract.TruthEnvelope) (Response, *querycontract.TruthEnvelope) {
	if truth != nil {
		truth.Omissions = buildNotObservedOmissions(resp)
	}
	if capNestedSlices(&resp) && truth != nil {
		truth.Truncated = true
	}
	for estimatedEnvelopeSize(resp, truth) >= MaxResponseBytes-2048 {
		if !trimLongestSectionSlice(&resp) {
			break
		}
		if truth != nil {
			truth.Truncated = true
		}
	}
	return resp, truth
}

func estimatedEnvelopeSize(resp Response, truth *querycontract.TruthEnvelope) int {
	b, err := json.Marshal(querycontract.ResponseEnvelope{Data: resp, Truth: truth})
	if err != nil {
		return 0
	}
	return len(b)
}

func strVal(raw any) string {
	s, ok := raw.(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(s)
}

func boolVal(raw any) bool {
	b, ok := raw.(bool)
	return ok && b
}

func optBoolVal(raw any) *bool {
	b, ok := raw.(bool)
	if !ok {
		return nil
	}
	return &b
}

func intVal(raw any) int {
	switch v := raw.(type) {
	case int:
		return v
	case int64:
		return int(v)
	case int32:
		return int(v)
	case float64:
		return int(v)
	case float32:
		return int(v)
	default:
		return 0
	}
}

func optIntVal(raw any) *int {
	switch v := raw.(type) {
	case int:
		val := v
		return &val
	case int64:
		val := int(v)
		return &val
	case int32:
		val := int(v)
		return &val
	case float64:
		val := int(v)
		return &val
	default:
		return nil
	}
}

func floatVal(raw any) float64 {
	switch v := raw.(type) {
	case float64:
		return v
	case float32:
		return float64(v)
	case int64:
		return float64(v)
	case int:
		return float64(v)
	default:
		return 0
	}
}

func strSliceVal(raw any) []string {
	switch items := raw.(type) {
	case []string:
		return dedupStrings(items)
	case []any:
		out := make([]string, 0, len(items))
		for _, item := range items {
			if s, ok := item.(string); ok {
				s = strings.TrimSpace(s)
				if s != "" {
					out = append(out, s)
				}
			}
		}
		return out
	default:
		return []string{}
	}
}

func dedupStrings(items []string) []string {
	if len(items) == 0 {
		return []string{}
	}
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, s := range items {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if _, dup := seen[s]; dup {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}

func truncateString(s string, maxLen int) string {
	if maxLen <= 0 || len(s) <= maxLen {
		return s
	}
	if maxLen <= 3 {
		return s[:maxLen]
	}
	return strings.TrimSpace(s[:maxLen-3]) + "..."
}
