// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package service

import (
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/doctruth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// This file hosts the pure supply-chain image-reference helpers behind the
// service story (Issue #6060, lane B B4). They moved here from the query
// root (service_story_supply_chain.go), whose *Handler evidence
// method must stay in package entity: Go requires methods to live with their
// receiver type. The staying enricher and the service-story seam keep
// working through the exported homes. Bodies are unchanged modulo package
// qualifiers and the export renames below.

// StorySupplyChainImagePackage returns the image package the supply
// chain enricher attached to the workload context, if any. Pinned by the
// staying service-story seam (service_story_seam.go) and the code-to-runtime
// trace path in this package.
func StorySupplyChainImagePackage(workloadContext map[string]any) map[string]any {
	return querycontract.MapValue(querycontract.MapValue(workloadContext, "supply_chain_evidence"), "image_package")
}

// StoryMatchedImageRef extracts a container image reference from a
// deployment-evidence row when the row's kind marks it as image-shaped.
// Pinned by the staying deployment-image collector
// (service_story_supply_chain.go) and the code-to-runtime trace path in
// this package.
func StoryMatchedImageRef(row map[string]any) string {
	value := strings.TrimSpace(querycontract.StringVal(row, "matched_value"))
	if value == "" {
		return ""
	}
	kind := strings.ToLower(strings.Join([]string{
		querycontract.StringVal(row, "evidence_kind"),
		querycontract.StringVal(row, "artifact_family"),
		querycontract.StringVal(row, "extractor"),
	}, " "))
	if strings.Contains(kind, "image") || strings.Contains(kind, "oci") {
		return value
	}
	if ref := serviceStoryExplicitImageRef(value); ref != "" {
		return ref
	}
	if strings.Contains(kind, "helm") {
		return serviceStoryRegistryImageRepository(value)
	}
	return ""
}

func serviceStoryExplicitImageRef(raw string) string {
	ref := doctruth.NormalizeContainerImageRefClaim(raw)
	if ref == "" {
		return ""
	}
	repository := ref
	if digestIndex := strings.Index(repository, "@sha256:"); digestIndex >= 0 {
		repository = repository[:digestIndex]
	} else if tagIndex := strings.LastIndex(repository, ":"); tagIndex >= 0 {
		repository = repository[:tagIndex]
	}
	if !strings.Contains(repository, "/") && !strings.Contains(repository, ".") {
		return ""
	}
	return ref
}

func serviceStoryRegistryImageRepository(raw string) string {
	repository := strings.Trim(strings.TrimSpace(raw), `"'`)
	if repository == "" ||
		strings.ContainsAny(repository, " \t\n\r${}") ||
		strings.Contains(repository, "://") ||
		strings.Contains(repository, "@") {
		return ""
	}
	if tagIndex := strings.LastIndex(repository, ":"); tagIndex >= 0 {
		if tagIndex > strings.LastIndex(repository, "/") {
			return ""
		}
	}
	parts := strings.Split(repository, "/")
	if len(parts) < 2 {
		return ""
	}
	registry := parts[0]
	if !strings.Contains(registry, ".") && !strings.Contains(registry, ":") && !strings.EqualFold(registry, "localhost") {
		return ""
	}
	for _, part := range parts {
		if part == "" || part == "." || part == ".." || strings.HasSuffix(part, ".yaml") || strings.HasSuffix(part, ".yml") {
			return ""
		}
	}
	return repository
}

func storySupplyChainPostureSummary(posture map[string]any) string {
	failed := map[string]bool{}
	for _, name := range querycontract.StringSliceVal(posture, "read_errors") {
		failed[name] = true
	}
	parts := make([]string, 0, 5)
	if dep := querycontract.MapValue(posture, "dependabot_alerts"); len(dep) > 0 && !failed["dependabot_alerts"] {
		parts = append(parts, fmt.Sprintf("%d dependabot alert(s) (%d open)", querycontract.IntVal(dep, "total"), querycontract.IntVal(dep, "open")))
	} else if failed["dependabot_alerts"] {
		parts = append(parts, "dependabot alerts unavailable")
	}
	if code := querycontract.MapValue(posture, "code_scanning_alerts"); len(code) > 0 && !failed["code_scanning_alerts"] {
		parts = append(parts, fmt.Sprintf("%d code scanning alert(s) (%d open)", querycontract.IntVal(code, "total"), querycontract.IntVal(code, "open")))
	} else if failed["code_scanning_alerts"] {
		parts = append(parts, "code scanning alerts unavailable")
	}
	if secret := querycontract.MapValue(posture, "secret_scanning_alerts"); len(secret) > 0 && !failed["secret_scanning_alerts"] {
		parts = append(parts, fmt.Sprintf("%d secret scanning alert(s) (%d open, metadata-only)", querycontract.IntVal(secret, "total"), querycontract.IntVal(secret, "open")))
	} else if failed["secret_scanning_alerts"] {
		parts = append(parts, "secret scanning alerts unavailable")
	}
	if cve := querycontract.MapValue(posture, "cve_impact"); len(cve) > 0 && !failed["cve_impact"] {
		parts = append(parts, fmt.Sprintf("%d CVE finding(s) (%d KEV, %d reachable)", querycontract.IntVal(cve, "total_findings"), querycontract.IntVal(cve, "kev_findings"), querycontract.IntVal(cve, "reachable_findings")))
	} else if failed["cve_impact"] {
		parts = append(parts, "CVE impact unavailable")
	}
	if pkgs := querycontract.MapValue(posture, "package_dependencies"); len(pkgs) > 0 && !failed["package_dependencies"] {
		parts = append(parts, fmt.Sprintf("%d SBOM component(s)", querycontract.IntVal(pkgs, "total_components")))
	} else if failed["package_dependencies"] {
		parts = append(parts, "SBOM components unavailable")
	}
	if len(parts) == 0 {
		if querycontract.StringVal(posture, "status") == "read_failed" {
			return "supply-chain posture unavailable"
		}
		return "no supply-chain posture signals available"
	}
	return strings.Join(parts, ", ")
}
