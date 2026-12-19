// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

// Map converts PostureSection into a deterministic JSON-serializable map with
// nested map[string]any sub-sections so both JSON marshaling and map-based
// service-story formatters observe identical canonical keys. Sub-sections
// listed in ReadErrors are omitted instead of reporting zero counts.
func (s PostureSection) Map() map[string]any {
	failed := make(map[string]bool, len(s.ReadErrors))
	for _, name := range s.ReadErrors {
		failed[name] = true
	}
	out := map[string]any{
		"status": s.Status,
	}
	if !failed["dependabot_alerts"] {
		out["dependabot_alerts"] = s.Dependabot.asMap()
	}
	if !failed["code_scanning_alerts"] {
		out["code_scanning_alerts"] = s.CodeScanning.asMap()
	}
	if !failed["secret_scanning_alerts"] {
		out["secret_scanning_alerts"] = s.SecretScanning.asMap()
	}
	if !failed["cve_impact"] {
		out["cve_impact"] = s.CVEImpact.asMap()
	}
	if !failed["package_dependencies"] {
		out["package_dependencies"] = s.PackageSummary.asMap()
	}
	if len(s.ReadErrors) > 0 {
		out["read_errors"] = s.ReadErrors
	}
	return out
}

func (s DependabotPostureSummary) asMap() map[string]any {
	m := map[string]any{
		"total": s.Total,
		"open":  s.Open,
	}
	if len(s.BySeverity) > 0 {
		m["by_severity"] = s.BySeverity
	}
	return m
}

func (s CodeScanningPostureSummary) asMap() map[string]any {
	m := map[string]any{
		"total":     s.Total,
		"open":      s.Open,
		"truncated": s.Truncated,
	}
	if len(s.BySeverity) > 0 {
		m["by_severity"] = s.BySeverity
	}
	if len(s.TopRules) > 0 {
		m["top_rules"] = s.TopRules
	}
	if s.CoverageIncomplete {
		m["coverage_incomplete"] = true
	}
	return m
}

func (s SecretScanningPostureSummary) asMap() map[string]any {
	m := map[string]any{
		"metadata_only": true,
		"total":         s.Total,
		"open":          s.Open,
	}
	if len(s.ByValidity) > 0 {
		m["by_validity"] = s.ByValidity
	}
	if len(s.BySecretType) > 0 {
		m["by_secret_type"] = s.BySecretType
	}
	if s.CoverageIncomplete {
		m["coverage_incomplete"] = true
	}
	return m
}

func (s CVEImpactPostureSummary) asMap() map[string]any {
	m := map[string]any{
		"total_findings":     s.TotalFindings,
		"affected_findings":  s.AffectedFindings,
		"kev_findings":       s.KEVFindings,
		"reachable_findings": s.ReachableFindings,
	}
	if len(s.BySeverity) > 0 {
		m["by_severity"] = s.BySeverity
	}
	return m
}

func (s PackagePostureSummary) asMap() map[string]any {
	m := map[string]any{
		"total_components": s.TotalComponents,
		"truncated":        s.Truncated,
	}
	if len(s.ByEcosystem) > 0 {
		m["by_ecosystem"] = s.ByEcosystem
	}
	if len(s.SamplePackages) > 0 {
		samples := make([]map[string]any, 0, len(s.SamplePackages))
		for _, item := range s.SamplePackages {
			samples = append(samples, item.asMap())
		}
		m["sample_packages"] = samples
	}
	return m
}

func (i PackagePostureItem) asMap() map[string]any {
	m := map[string]any{}
	if i.PURL != "" {
		m["purl"] = i.PURL
	}
	if i.PackageName != "" {
		m["package_name"] = i.PackageName
	}
	if i.Ecosystem != "" {
		m["ecosystem"] = i.Ecosystem
	}
	if i.Version != "" {
		m["version"] = i.Version
	}
	if len(i.Licenses) > 0 {
		m["licenses"] = i.Licenses
	}
	return m
}
