// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package combo

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/eol"
)

type evaluatedFactors struct {
	publicExposure     *Factor
	wafGapOrBypass     *Factor
	imdsv1Enabled      *Factor
	broadIAM           *Factor
	unrestrictedEgress *Factor
	eolOrCVESurface    *Factor
	involvedResources  []InvolvedResource
	omittedCollectors  []string
}

// EvaluateHostSignals evaluates bounded graph signals for a single EC2 host
// against deterministic compound host risk rules. Safe or unexposed hosts emit
// zero findings, and nil IMDSv2 posture never triggers imdsv1_enabled.
func EvaluateHostSignals(in HostRiskInput, now time.Time) []Finding {
	if strings.TrimSpace(in.UID) == "" {
		return nil
	}
	eval := collectEvaluatedFactors(in, now)
	if eval.publicExposure == nil {
		return nil
	}

	var out []Finding
	appendFinding := func(ruleID, title string, factors []*Factor) {
		f := buildCompoundFinding(in, ruleID, title, factors, eval.involvedResources, eval.omittedCollectors)
		out = append(out, f)
	}

	allActive := func() []*Factor {
		var list []*Factor
		for _, cand := range []*Factor{
			eval.publicExposure,
			eval.wafGapOrBypass,
			eval.imdsv1Enabled,
			eval.broadIAM,
			eval.unrestrictedEgress,
			eval.eolOrCVESurface,
		} {
			if cand != nil {
				list = append(list, cand)
			}
		}
		return list
	}

	// Rule 1: Internet-exposed + IMDSv1 + Broad IAM
	if eval.imdsv1Enabled != nil && eval.broadIAM != nil {
		appendFinding(RuleInternetExposedIMDSv1BroadIAM, "Internet-exposed host allows IMDSv1 credential theft with broad IAM role", allActive())
	}

	// Rule 2: Internet-exposed + EOL/CVE software + Broad IAM
	if eval.eolOrCVESurface != nil && eval.broadIAM != nil {
		appendFinding(RuleInternetExposedCVEOrEOLBroadIAM, "Internet-exposed host runs EOL runtime or known-vulnerable software with broad IAM privileges", allActive())
	}

	// Rule 3: Internet-exposed + WAF gap/bypass + Unrestricted egress + Broad IAM
	if eval.wafGapOrBypass != nil && eval.unrestrictedEgress != nil && eval.broadIAM != nil {
		appendFinding(RuleInternetExposedWAFGapEgressIAM, "Internet-exposed host without effective L7 WAF allows unrestricted egress and holds broad IAM privileges", allActive())
	}

	// Rule 4: Internet-exposed + IMDSv1 + Unrestricted egress + (WAF gap or EOL/CVE or lateral reach)
	if eval.imdsv1Enabled != nil && eval.unrestrictedEgress != nil &&
		(eval.wafGapOrBypass != nil || eval.eolOrCVESurface != nil || in.LateralReachCount > 0) {
		appendFinding(RuleInternetExposedIMDSv1EgressPivot, "Internet-exposed host combines IMDSv1 exposure with unrestricted egress and weak boundary controls", allActive())
	}

	// Rule 5: Internet-exposed + WAF gap/bypass + EOL/CVE + (Unrestricted egress or lateral reach)
	if eval.wafGapOrBypass != nil && eval.eolOrCVESurface != nil &&
		(eval.unrestrictedEgress != nil || in.LateralReachCount > 0) {
		appendFinding(RuleInternetExposedCVEOrEOLNoWAF, "Internet-exposed host lacks L7 WAF protection and exposes EOL or vulnerable workload with outbound or lateral reach", allActive())
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].RiskScore != out[j].RiskScore {
			return out[i].RiskScore > out[j].RiskScore
		}
		return out[i].RuleID < out[j].RuleID
	})
	return out
}

func collectEvaluatedFactors(in HostRiskInput, now time.Time) evaluatedFactors {
	var res evaluatedFactors
	if len(in.SSMApplications) == 0 && in.SSMPlatform == nil {
		res.omittedCollectors = append(res.omittedCollectors, "ssm")
	}
	if len(in.RepoLinks) == 0 {
		res.omittedCollectors = append(res.omittedCollectors, "code_or_iac")
	}
	sort.Strings(res.omittedCollectors)

	res.publicExposure = evaluatePublicExposure(in)
	if res.publicExposure != nil {
		res.wafGapOrBypass = evaluateWAFGapOrBypass(in)
	}
	res.imdsv1Enabled = evaluateIMDSv1(in)
	res.broadIAM = evaluateBroadIAM(in)
	res.unrestrictedEgress = evaluateUnrestrictedEgress(in)
	res.eolOrCVESurface = evaluateEOLOrCVESurface(in, now)
	res.involvedResources = collectInvolvedResources(in)
	return res
}

func evaluatePublicExposure(in HostRiskInput) *Factor {
	directPublic := in.PublicIPAssociated != nil && *in.PublicIPAssociated
	indirectExposed := (in.IndirectlyExposed != nil && *in.IndirectlyExposed) || len(in.ExposureEdges) > 0
	if !directPublic && !indirectExposed {
		return nil
	}
	var evidenceIDs []string
	var modes []string
	if directPublic {
		modes = append(modes, "public_ip")
	}
	for _, e := range in.ExposureEdges {
		if e.ExposureMode != "" {
			modes = append(modes, e.ExposureMode)
		}
		evidenceIDs = append(evidenceIDs, e.SourceFactIDs...)
	}
	if len(modes) == 0 && indirectExposed {
		modes = append(modes, "indirect_exposure")
	}
	modes = nonNilStrings(modes)
	provenance := "indirect_exposure"
	if directPublic && len(in.ExposureEdges) == 0 {
		provenance = "ec2_instance_posture"
	} else if directPublic {
		provenance = "ec2_instance_posture+indirect_exposure"
	}
	return &Factor{
		ID:          FactorPublicExposure,
		Label:       "Public network exposure",
		Weight:      25,
		Summary:     fmt.Sprintf("Host is reachable from the internet (%s)", strings.Join(modes, ", ")),
		EvidenceIDs: nonNilStrings(evidenceIDs),
		Provenance:  provenance,
	}
}

func evaluateWAFGapOrBypass(in HostRiskInput) *Factor {
	var reasons []string
	var evidenceIDs []string
	addWAF := func(posture string, bypass bool, factIDs []string) {
		switch posture {
		case "no_waf":
			reasons = append(reasons, "no_waf")
			evidenceIDs = append(evidenceIDs, factIDs...)
		case "waf_no_l7_rules":
			reasons = append(reasons, "waf_no_l7_rules")
			evidenceIDs = append(evidenceIDs, factIDs...)
		}
		if bypass {
			reasons = append(reasons, "origin_bypass_risk")
			evidenceIDs = append(evidenceIDs, factIDs...)
		}
	}
	for _, edge := range in.ExposureEdges {
		addWAF(edge.WAFPosture, edge.OriginBypassRisk, edge.SourceFactIDs)
	}
	if len(in.ExposureEdges) == 0 {
		bypass := in.IndirectOriginBypassRisk != nil && *in.IndirectOriginBypassRisk
		addWAF(in.IndirectWAFPosture, bypass, nil)
	}
	reasons = nonNilStrings(reasons)
	if len(reasons) == 0 {
		return nil
	}
	return &Factor{
		ID:          FactorWAFGapOrBypass,
		Label:       "Missing L7 WAF or origin bypass risk",
		Weight:      15,
		Summary:     fmt.Sprintf("Public ingress lacks effective L7 WAF enforcement (%s)", strings.Join(reasons, ", ")),
		EvidenceIDs: nonNilStrings(evidenceIDs),
		Provenance:  "indirect_exposure",
	}
}

func evaluateIMDSv1(in HostRiskInput) *Factor {
	if in.IMDSv2Required == nil || *in.IMDSv2Required {
		return nil
	}
	if strings.EqualFold(strings.TrimSpace(in.IMDSHTTPEndpoint), "disabled") {
		return nil
	}
	return &Factor{
		ID:         FactorIMDSv1Enabled,
		Label:      "IMDSv1 enabled (IMDSv2 not required)",
		Weight:     20,
		Summary:    "EC2 metadata service explicitly permits unauthenticated IMDSv1 session-tokenless requests",
		Provenance: "ec2_instance_posture",
	}
}

func evaluateBroadIAM(in HostRiskInput) *Factor {
	if len(in.BroadIAMGrants) == 0 {
		return nil
	}
	var tiers []string
	var evidenceIDs []string
	for _, g := range in.BroadIAMGrants {
		if g.WildcardTier != "" {
			tiers = append(tiers, g.WildcardTier)
		}
		evidenceIDs = append(evidenceIDs, g.SourceFactIDs...)
	}
	tiers = nonNilStrings(tiers)
	if len(tiers) == 0 {
		tiers = []string{"broad_wildcard"}
	}
	return &Factor{
		ID:          FactorBroadIAM,
		Label:       "Broad instance-profile IAM privileges",
		Weight:      25,
		Summary:     fmt.Sprintf("Attached instance profile role grants broad permissions (%s across %d scope(s))", strings.Join(tiers, ", "), len(in.BroadIAMGrants)),
		EvidenceIDs: nonNilStrings(evidenceIDs),
		Provenance:  "iam_broad_grant",
	}
}

func evaluateUnrestrictedEgress(in HostRiskInput) *Factor {
	if len(in.UnrestrictedEgress) == 0 {
		return nil
	}
	var cidrs []string
	var evidenceIDs []string
	for _, r := range in.UnrestrictedEgress {
		if r.CIDR != "" {
			cidrs = append(cidrs, r.CIDR)
		}
		if r.SourceFactID != "" {
			evidenceIDs = append(evidenceIDs, r.SourceFactID)
		}
	}
	cidrs = nonNilStrings(cidrs)
	return &Factor{
		ID:          FactorUnrestrictedEgress,
		Label:       "Unrestricted internet egress",
		Weight:      10,
		Summary:     fmt.Sprintf("Security group allows outbound internet traffic (%s)", strings.Join(cidrs, ", ")),
		EvidenceIDs: nonNilStrings(evidenceIDs),
		Provenance:  "security_group_egress",
	}
}

func evaluateEOLOrCVESurface(in HostRiskInput, now time.Time) *Factor {
	var hits []string
	var evidenceIDs []string
	var sources []string

	for _, ag := range in.AdvisoryGroups {
		if len(ag.CVEIDs) == 0 && len(ag.AdvisoryIDs) == 0 {
			continue
		}
		sources = append(sources, "advisory_group")
		for _, cve := range ag.CVEIDs {
			hits = append(hits, cve)
			evidenceIDs = append(evidenceIDs, cve)
		}
		for _, adv := range ag.AdvisoryIDs {
			hits = append(hits, adv)
			evidenceIDs = append(evidenceIDs, adv)
		}
	}
	if in.SSMPlatform != nil && in.SSMPlatform.PlatformName != "" && in.SSMPlatform.PlatformVersion != "" {
		if isVersionEOL(in.SSMPlatform.PlatformName, "", in.SSMPlatform.PlatformVersion, nil, nil, now) {
			sources = append(sources, "ssm_eol")
			hits = append(hits, "EOL "+strings.TrimSpace(in.SSMPlatform.PlatformName+" "+in.SSMPlatform.PlatformVersion))
			if in.SSMPlatform.SourceFactID != "" {
				evidenceIDs = append(evidenceIDs, in.SSMPlatform.SourceFactID)
			}
		}
	}
	for _, app := range in.SSMApplications {
		if strings.TrimSpace(app.Name) == "" || strings.TrimSpace(app.Version) == "" {
			continue
		}
		if isVersionEOL(normalizeSSMProduct(app.Name), "", app.Version, nil, nil, now) {
			sources = append(sources, "ssm_eol")
			hits = append(hits, "EOL "+strings.TrimSpace(app.Name+" "+app.Version))
			if app.SourceFactID != "" {
				evidenceIDs = append(evidenceIDs, app.SourceFactID)
			}
		}
	}
	for _, rd := range in.RuntimeDeclarations {
		if isVersionEOL(rd.Runtime, rd.Distribution, rd.RawSpec, rd.VersionMajor, rd.VersionMinor, now) {
			sources = append(sources, "eol")
			label := strings.TrimSpace(rd.Runtime)
			if rd.RawSpec != "" {
				label += " " + rd.RawSpec
			} else if rd.VersionMajor != nil {
				label += fmt.Sprintf(" %d", *rd.VersionMajor)
			}
			hits = append(hits, "EOL "+strings.TrimSpace(label))
		}
	}
	hits = nonNilStrings(hits)
	if len(hits) == 0 {
		return nil
	}
	sources = nonNilStrings(sources)
	return &Factor{
		ID:          FactorEOLExploitSurface,
		Label:       "Known CVE or end-of-life runtime surface",
		Weight:      15,
		Summary:     fmt.Sprintf("Linked code/runtime carries vulnerable or EOL surface (%s)", strings.Join(hits, ", ")),
		EvidenceIDs: nonNilStrings(evidenceIDs),
		Provenance:  strings.Join(sources, "+"),
	}
}

func normalizeSSMProduct(name string) string {
	lower := strings.ToLower(strings.TrimSpace(name))
	switch {
	case lower == "python3" || strings.HasPrefix(lower, "python3."):
		return "python"
	case strings.HasPrefix(lower, "nodejs"):
		return "nodejs"
	case lower == "golang":
		return "go"
	default:
		return lower
	}
}

func isVersionEOL(product, dist, rawSpec string, majPtr, minPtr *int64, now time.Time) bool {
	if eol.ResolveProduct(product, dist, rawSpec, now).Status == eol.StatusEOL {
		return true
	}
	if spec, ok := eol.NormalizeJava(product, dist, rawSpec); ok {
		rt := product
		if spec.Vendor != "" {
			rt = spec.Vendor
		}
		if eol.ResolveDefault(rt, spec.Major, 0, false, now).Status == eol.StatusEOL {
			return true
		}
		if spec.Vendor != "" && eol.ResolveJavaEOL(spec.Vendor, spec.Major, now).Status == eol.StatusEOL {
			return true
		}
	}
	major, minor, hasMinor := 0, 0, false
	if majPtr != nil && *majPtr > 0 {
		major = int(*majPtr)
		if minPtr != nil && *minPtr >= 0 {
			minor, hasMinor = int(*minPtr), true
		}
	} else {
		var ok bool
		if major, minor, hasMinor, ok = parseMajorMinorSpec(rawSpec); !ok {
			return false
		}
	}
	return eol.ResolveDefault(product, major, minor, hasMinor, now).Status == eol.StatusEOL ||
		eol.ResolveFrameworkEOL(product, major, minor, hasMinor, now).Status == eol.StatusEOL
}

func parseMajorMinorSpec(raw string) (major, minor int, hasMinor, ok bool) {
	cleaned := strings.TrimSpace(strings.TrimLeft(raw, "vV=^~>< "))
	if cleaned == "" {
		return 0, 0, false, false
	}
	parts := strings.Split(cleaned, ".")
	majStr := parts[0]
	if idx := strings.IndexAny(majStr, "-+xX* "); idx >= 0 {
		majStr = majStr[:idx]
	}
	maj, err := strconv.Atoi(majStr)
	if err != nil || maj <= 0 {
		return 0, 0, false, false
	}
	if len(parts) > 1 {
		minStr := parts[1]
		if idx := strings.IndexAny(minStr, "-+xX* "); idx >= 0 {
			minStr = minStr[:idx]
		}
		if minStr != "" {
			if mn, err := strconv.Atoi(minStr); err == nil && mn >= 0 {
				return maj, mn, true, true
			}
		}
	}
	return maj, 0, false, true
}

func collectInvolvedResources(in HostRiskInput) []InvolvedResource {
	seen := make(map[string]struct{})
	var out []InvolvedResource
	add := func(uid, role string) {
		uid = strings.TrimSpace(uid)
		if uid == "" {
			return
		}
		key := role + "\x00" + uid
		if _, dup := seen[key]; dup {
			return
		}
		seen[key] = struct{}{}
		out = append(out, InvolvedResource{ResourceUID: uid, Role: role})
	}
	add(in.UID, "target_host")
	if in.IndirectEntryPointUID != "" {
		add(in.IndirectEntryPointUID, "entry_point")
	}
	for _, edge := range in.ExposureEdges {
		add(edge.EntryPointUID, "entry_point")
	}
	for _, grant := range in.BroadIAMGrants {
		add(grant.RoleUID, "iam_role")
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Role != out[j].Role {
			return out[i].Role < out[j].Role
		}
		return out[i].ResourceUID < out[j].ResourceUID
	})
	return out
}

func buildCompoundFinding(in HostRiskInput, ruleID, title string, active []*Factor, involved []InvolvedResource, omitted []string) Finding {
	factors := make([]Factor, 0, len(active))
	var ev []string
	score := 0
	for _, f := range active {
		cp := *f
		factors = append(factors, cp)
		score += f.Weight
		ev = append(ev, f.EvidenceIDs...)
	}
	ev = append(ev, in.LateralEvidenceIDs...)
	if score > 100 {
		score = 100
	}
	sort.Slice(factors, func(i, j int) bool {
		if factors[i].Weight != factors[j].Weight {
			return factors[i].Weight > factors[j].Weight
		}
		return factors[i].ID < factors[j].ID
	})
	sev := SeverityMedium
	if score >= 80 {
		sev = SeverityCritical
	} else if score >= 60 {
		sev = SeverityHigh
	}
	return Finding{
		UID:               FindingUID(in.ScopeID, ruleID, in.UID),
		RuleID:            ruleID,
		Title:             title,
		Severity:          sev,
		RiskScore:         score,
		Factors:           factors,
		EvidenceIDs:       nonNilStrings(ev),
		OmittedCollectors: nonNilStrings(omitted),
		HostUID:           in.UID,
		HostARN:           in.ARN,
		HostResourceID:    in.ResourceID,
		HostName:          in.Name,
		AccountID:         in.AccountID,
		Region:            in.Region,
		Environment:       in.Environment,
		InvolvedResources: involved,
	}
}
