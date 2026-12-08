// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package host

import (
	"encoding/json"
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
			Status:            statusNotObserved,
			Applications:      []SSMApplication{},
			EOLFindings:       []EOLFinding{},
			Advisories:        []AdvisoryFinding{},
			ToxicCombinations: []ToxicFindingRef{},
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
			Status: statusNotObserved,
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
	}
	if scoped {
		resp.Scoped = true
		resp.WithheldSections = []string{withheldLateralAndCodePeers, withheldUnownedHostSignals}
	}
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
	}
	var omissions []querycontract.TruthOmission
	for _, s := range sections {
		if s.status == statusNotObserved {
			omissions = append(omissions, querycontract.TruthOmission{
				Section: s.name,
				Detail:  "NOT_OBSERVED: optional collector or domain evidence absent for host",
				Total:   0,
			})
		}
	}
	return omissions
}

func enforceResponseBudget(resp Response, truth *querycontract.TruthEnvelope) (Response, *querycontract.TruthEnvelope) {
	if truth != nil {
		truth.Omissions = buildNotObservedOmissions(resp)
	}
	for estimatedEnvelopeSize(resp, truth) >= MaxResponseBytes-2048 {
		trimmed := false
		if len(resp.HostPostureAndCVEs.Applications) > 10 {
			resp.HostPostureAndCVEs.Applications = resp.HostPostureAndCVEs.Applications[:len(resp.HostPostureAndCVEs.Applications)/2]
			trimmed = true
		} else if len(resp.IAMBlastRadius.EffectivePermissions) > 10 {
			resp.IAMBlastRadius.EffectivePermissions = resp.IAMBlastRadius.EffectivePermissions[:len(resp.IAMBlastRadius.EffectivePermissions)/2]
			trimmed = true
		} else if len(resp.VPCLateralReachability.LateralPeers) > 10 {
			resp.VPCLateralReachability.LateralPeers = resp.VPCLateralReachability.LateralPeers[:len(resp.VPCLateralReachability.LateralPeers)/2]
			trimmed = true
		} else if len(resp.HostPostureAndCVEs.Advisories) > 10 {
			resp.HostPostureAndCVEs.Advisories = resp.HostPostureAndCVEs.Advisories[:len(resp.HostPostureAndCVEs.Advisories)/2]
			trimmed = true
		} else if len(resp.VPCLateralReachability.UnrestrictedEgressRules) > 10 {
			resp.VPCLateralReachability.UnrestrictedEgressRules = resp.VPCLateralReachability.UnrestrictedEgressRules[:len(resp.VPCLateralReachability.UnrestrictedEgressRules)/2]
			trimmed = true
		}
		if !trimmed {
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
