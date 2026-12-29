// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reach

import (
	"strings"

	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/version"
)

// WithSupplyChainReachability executes supply-chain reducer logic in the reach package.
func WithSupplyChainReachability(finding scfinding.SupplyChainImpactFinding) scfinding.SupplyChainImpactFinding {
	reachability := supplyChainReachabilityForFinding(finding)
	reachability.ScanLevel = finding.GoScanLevel
	reachability.ScanMode = finding.GoScanMode
	reachability.ScannerVersion = finding.GoScannerVersion
	reachability.TraceCount = finding.GoTraceCount
	finding.Reachability = &reachability
	return finding
}

func supplyChainReachabilityForFinding(finding scfinding.SupplyChainImpactFinding) scfinding.SupplyChainReachability {
	detail := strings.TrimSpace(finding.RuntimeReachability)
	ecosystem := version.NormalizedSupplyChainVersionEcosystem(finding.Ecosystem)
	maturity := supplyChainReachabilityLanguageMaturity(ecosystem)
	if reachability, ok := longTailSupplyChainReachability(finding, ecosystem, maturity, detail); ok {
		return reachability
	}
	switch detail {
	case string(GoVulnReachabilitySymbolReachable):
		return scfinding.SupplyChainReachability{
			State:            scfinding.SupplyChainReachabilityReachable,
			Confidence:       "strong",
			Source:           "govulncheck",
			Evidence:         detail,
			Reason:           "govulncheck recorded a call trace into a vulnerable symbol",
			LanguageMaturity: maturity,
		}
	case string(GoVulnReachabilityPackageImportReachable):
		return scfinding.SupplyChainReachability{
			State:            scfinding.SupplyChainReachabilityReachable,
			Confidence:       "strong",
			Source:           "govulncheck",
			Evidence:         detail,
			Reason:           "govulncheck observed a vulnerable package in the import graph",
			LanguageMaturity: maturity,
			MissingEvidence:  []string{"symbol-level call trace missing"},
		}
	case string(GoVulnReachabilityNotCalled):
		return scfinding.SupplyChainReachability{
			State:            scfinding.SupplyChainReachabilityNotCalled,
			Confidence:       "strong",
			Source:           "govulncheck",
			Evidence:         detail,
			Reason:           "govulncheck proved the vulnerable surface is not called from any entry point",
			LanguageMaturity: maturity,
		}
	case PythonReachabilityParserCall:
		return scfinding.SupplyChainReachability{
			State:            scfinding.SupplyChainReachabilityReachable,
			Confidence:       "partial",
			Source:           "python_parser",
			Evidence:         detail,
			Reason:           "parser evidence proves code calls an imported PyPI package API",
			LanguageMaturity: maturity,
		}
	case PythonReachabilitySCIPCall:
		return scfinding.SupplyChainReachability{
			State:            scfinding.SupplyChainReachabilityReachable,
			Confidence:       "partial",
			Source:           "python_scip",
			Evidence:         detail,
			Reason:           "SCIP evidence proves code calls a PyPI package API",
			LanguageMaturity: maturity,
		}
	case PythonReachabilityParserDecorator:
		return scfinding.SupplyChainReachability{
			State:            scfinding.SupplyChainReachabilityReachable,
			Confidence:       "partial",
			Source:           "python_parser",
			Evidence:         detail,
			Reason:           "parser evidence proves code uses a PyPI package decorator API",
			LanguageMaturity: maturity,
		}
	case PythonReachabilityParserImport:
		return scfinding.SupplyChainReachability{
			State:            scfinding.SupplyChainReachabilityReachable,
			Confidence:       "partial",
			Source:           "python_parser",
			Evidence:         detail,
			Reason:           "parser evidence proves code imports the PyPI package API",
			LanguageMaturity: maturity,
		}
	case "image_sbom", "image_os_package", "deployed_image", "host_sbom":
		return ownedSBOMTargetSupplyChainReachability(detail, maturity)
	case "host_inventory":
		return hostInventorySupplyChainReachability(detail, maturity)
	case scfinding.JsTSPackageAPICallEvidence, scfinding.JsTSPackageAPIImportEvidence, scfinding.JsTSPackageAPIReExportEvidence:
		return scfinding.SupplyChainReachability{
			State:            scfinding.SupplyChainReachabilityReachable,
			Confidence:       "partial",
			Source:           "parser_js_ts",
			Evidence:         detail,
			Reason:           "JavaScript/TypeScript parser evidence proves the package API identity is imported, called, or re-exported",
			LanguageMaturity: maturity,
		}
	case scfinding.JsTSPackageAPISCIPCallEvidence:
		return scfinding.SupplyChainReachability{
			State:            scfinding.SupplyChainReachabilityReachable,
			Confidence:       "partial",
			Source:           "scip_js_ts",
			Evidence:         detail,
			Reason:           "SCIP-backed JavaScript/TypeScript evidence proves the package API identity is referenced",
			LanguageMaturity: maturity,
		}
	case scfinding.JsTSPackageAPIUnknownEvidence:
		return scfinding.SupplyChainReachability{
			State:            scfinding.SupplyChainReachabilityUnknown,
			Confidence:       "unknown",
			Source:           "parser_js_ts",
			Evidence:         detail,
			Reason:           "JavaScript/TypeScript parser or SCIP evidence exists, but no matching package API identity is proven",
			LanguageMaturity: maturity,
			MissingEvidence:  supplyChainReachabilityMissingEvidence(finding, ecosystem),
		}
	case scfinding.JsTSPackageAPIAmbiguousEvidence:
		return scfinding.SupplyChainReachability{
			State:            scfinding.SupplyChainReachabilityUnknown,
			Confidence:       "unknown",
			Source:           "parser_js_ts",
			Evidence:         detail,
			Reason:           "JavaScript/TypeScript parser or SCIP evidence is similar but package API identity is ambiguous",
			LanguageMaturity: maturity,
			MissingEvidence:  supplyChainReachabilityMissingEvidence(finding, ecosystem),
		}
	case scfinding.JsTSPackageAPIMissingEvidence:
		return scfinding.SupplyChainReachability{
			State:            scfinding.SupplyChainReachabilityMissingEvidence,
			Confidence:       "unknown",
			Source:           "parser_js_ts",
			Evidence:         detail,
			Reason:           "JavaScript/TypeScript package reachability is supported, but parser or SCIP package API evidence is missing",
			LanguageMaturity: maturity,
			MissingEvidence:  supplyChainReachabilityMissingEvidence(finding, ecosystem),
		}
	case JvmRuntimeReachabilityPackageAPIReachable:
		return scfinding.SupplyChainReachability{
			State:            scfinding.SupplyChainReachabilityReachable,
			Confidence:       "partial",
			Source:           "jvm_parser_resolver",
			Evidence:         detail,
			Reason:           "Maven or Gradle resolver evidence proved package API identity and parser or SCIP evidence observed that API in source",
			LanguageMaturity: maturity,
			MissingEvidence:  supplyChainReachabilityMissingEvidence(finding, ecosystem),
		}
	case string(GoVulnReachabilityAnalysisFailed):
		return analysisFailedSupplyChainReachability(finding, ecosystem, maturity, detail)
	case "package_manifest", string(GoVulnReachabilityModuleOnly), string(GoVulnReachabilityUnknown), "known_fixed":
		return fallbackSupplyChainReachability(finding, ecosystem, maturity, detail)
	default:
		return fallbackSupplyChainReachability(finding, ecosystem, maturity, detail)
	}
}

// ownedSBOMTargetSupplyChainReachability reports runtime, image, host, or
// SBOM evidence placing the vulnerable component on an owned target: an
// AMI-baked SBOM anchored to a proven host (host_sbom) carries the same
// weight as a registry-anchored one.
func ownedSBOMTargetSupplyChainReachability(detail, maturity string) scfinding.SupplyChainReachability {
	return scfinding.SupplyChainReachability{
		State:            scfinding.SupplyChainReachabilityReachable,
		Confidence:       "partial",
		Source:           "runtime_or_sbom",
		Evidence:         detail,
		Reason:           "runtime, image, or SBOM evidence places the vulnerable component on an owned target",
		LanguageMaturity: maturity,
	}
}

// hostInventorySupplyChainReachability reports installed-software evidence:
// the SSM host inventory proves the vulnerable package runs on an owned
// EC2 host, so the reachability is decided even though no SBOM, image, or
// manifest names it.
func hostInventorySupplyChainReachability(detail, maturity string) scfinding.SupplyChainReachability {
	return scfinding.SupplyChainReachability{
		State:            scfinding.SupplyChainReachabilityReachable,
		Confidence:       "partial",
		Source:           "host_inventory",
		Evidence:         detail,
		Reason:           "SSM host inventory proves the vulnerable software is installed on an owned EC2 host",
		LanguageMaturity: maturity,
	}
}

// analysisFailedSupplyChainReachability reports an unfinished govulncheck
// scan: the reducer joined a warning for the finding's scope, so the fact
// verdict cannot be trusted and the enrichment reads missing evidence from
// the scanner that should have produced it (#10043). Extracted from
// supplyChainReachabilityForFinding for the funlen cap; the body is
// unchanged from the inlined case.
func analysisFailedSupplyChainReachability(finding scfinding.SupplyChainImpactFinding, ecosystem, maturity, detail string) scfinding.SupplyChainReachability {
	return scfinding.SupplyChainReachability{
		State:            scfinding.SupplyChainReachabilityMissingEvidence,
		Confidence:       "unknown",
		Source:           "govulncheck",
		Evidence:         detail,
		Reason:           "govulncheck scan did not finish, so Eshu cannot classify reachability",
		LanguageMaturity: maturity,
		MissingEvidence:  supplyChainReachabilityMissingEvidence(finding, ecosystem),
	}
}

// fallbackSupplyChainReachability resolves dependency-only evidence
// (package manifest, module-only/unknown Go reachability, known-fixed) and
// any detail no earlier case of supplyChainReachabilityForFinding claims.
// Pure code motion for the funlen cap; conditions, order, and bodies are
// unchanged.
func fallbackSupplyChainReachability(finding scfinding.SupplyChainImpactFinding, ecosystem, maturity, detail string) scfinding.SupplyChainReachability {
	if detail == "package_manifest" || detail == string(GoVulnReachabilityModuleOnly) || detail == string(GoVulnReachabilityUnknown) || detail == "known_fixed" {
		if ecosystem == "pypi" {
			return pythonUnknownSupplyChainReachability(finding, detail, maturity)
		}
		return scfinding.SupplyChainReachability{
			State:            scfinding.SupplyChainReachabilityUnknown,
			Confidence:       "unknown",
			Source:           supplyChainReachabilitySourceForUnknown(ecosystem, detail),
			Evidence:         detail,
			Reason:           "dependency evidence exists, but call or runtime reachability is not proven",
			LanguageMaturity: maturity,
			MissingEvidence:  supplyChainReachabilityMissingEvidence(finding, ecosystem),
		}
	}
	if ecosystem == "gomod" {
		return scfinding.SupplyChainReachability{
			State:            scfinding.SupplyChainReachabilityMissingEvidence,
			Confidence:       "unknown",
			Source:           "govulncheck",
			Reason:           "Go vulnerability reachability is implemented, but govulncheck evidence is missing",
			LanguageMaturity: maturity,
			MissingEvidence:  supplyChainReachabilityMissingEvidence(finding, ecosystem),
		}
	}
	return scfinding.SupplyChainReachability{
		State:            scfinding.SupplyChainReachabilityUnavailable,
		Confidence:       "none",
		Source:           "not_available",
		Reason:           "no implemented vulnerability reachability analyzer is available for this ecosystem",
		LanguageMaturity: maturity,
	}
}

type longTailReachabilitySpec struct {
	source         string
	evidence       string
	reason         string
	missingReasons []string
}

func longTailSupplyChainReachability(
	finding scfinding.SupplyChainImpactFinding,
	ecosystem string,
	maturity string,
	detail string,
) (scfinding.SupplyChainReachability, bool) {
	if detail != "package_manifest" {
		return scfinding.SupplyChainReachability{}, false
	}
	spec, ok := longTailReachabilitySpecForEcosystem(ecosystem)
	if !ok {
		return scfinding.SupplyChainReachability{}, false
	}
	missing := payloadcore.UniqueSortedStrings(append(
		append([]string(nil), finding.MissingEvidence...),
		spec.missingReasons...,
	))
	if longTailReachabilityHasMissingEvidence(finding.MissingEvidence) {
		return scfinding.SupplyChainReachability{
			State:            scfinding.SupplyChainReachabilityMissingEvidence,
			Confidence:       "unknown",
			Source:           spec.source,
			Evidence:         spec.evidence,
			Reason:           "ecosystem package evidence exists, but unresolved project or resolver evidence prevents reachability classification",
			LanguageMaturity: maturity,
			MissingEvidence:  missing,
		}, true
	}
	if !longTailReachabilityHasPackageEvidence(finding) {
		return scfinding.SupplyChainReachability{
			State:            scfinding.SupplyChainReachabilityUnknown,
			Confidence:       "unknown",
			Source:           spec.source,
			Evidence:         "package_manifest",
			Reason:           "dependency evidence exists, but ecosystem package usage evidence is not strong enough for reachability",
			LanguageMaturity: maturity,
			MissingEvidence:  missing,
		}, true
	}
	return scfinding.SupplyChainReachability{
		State:            scfinding.SupplyChainReachabilityReachable,
		Confidence:       "partial",
		Source:           spec.source,
		Evidence:         spec.evidence,
		Reason:           spec.reason,
		LanguageMaturity: maturity,
		MissingEvidence:  missing,
	}, true
}

func longTailReachabilitySpecForEcosystem(ecosystem string) (longTailReachabilitySpec, bool) {
	switch ecosystem {
	case "composer":
		return longTailReachabilitySpec{
			source:   "composer",
			evidence: "composer_dependency_path",
			reason:   "Composer dependency evidence proves the vulnerable package is installed or declared for the repository; PHP API calls are not proven",
			missingReasons: []string{
				"php autoload and dynamic dispatch evidence missing",
				"php parser/scip package API call evidence missing",
			},
		}, true
	case "rubygems":
		return longTailReachabilitySpec{
			source:   "bundler",
			evidence: "bundler_dependency_path",
			reason:   "Bundler dependency evidence proves the vulnerable gem is installed or declared for the repository; Ruby API calls are not proven",
			missingReasons: []string{
				"ruby metaprogramming and autoload evidence missing",
				"ruby parser/scip package API call evidence missing",
			},
		}, true
	case "cargo":
		return longTailReachabilitySpec{
			source:   "cargo",
			evidence: "cargo_dependency_path",
			reason:   "Cargo dependency evidence proves the vulnerable crate is installed or declared for the repository; Rust API calls are not proven",
			missingReasons: []string{
				"rust macro and cfg reachability evidence missing",
				"rust parser/scip package API call evidence missing",
			},
		}, true
	case "nuget":
		return longTailReachabilitySpec{
			source:   "nuget",
			evidence: "nuget_dependency_path",
			reason:   "NuGet dependency evidence proves the vulnerable package is installed or declared for the repository; .NET API calls are not proven",
			missingReasons: []string{
				".net reflection dependency-injection and generated-code evidence missing",
				".net parser/scip package API call evidence missing",
			},
		}, true
	default:
		return longTailReachabilitySpec{}, false
	}
}

func longTailReachabilityHasPackageEvidence(finding scfinding.SupplyChainImpactFinding) bool {
	return len(finding.DependencyPath) > 0 || finding.DirectDependency != nil ||
		strings.TrimSpace(finding.ObservedVersion) != "" || strings.TrimSpace(finding.RequestedRange) != ""
}

func longTailReachabilityHasMissingEvidence(values []string) bool {
	for _, value := range values {
		normalized := strings.ToLower(strings.TrimSpace(value))
		if strings.Contains(normalized, "unresolved") ||
			strings.Contains(normalized, "ambiguous") ||
			strings.Contains(normalized, "project-reference") ||
			strings.Contains(normalized, "msbuild") {
			return true
		}
	}
	return false
}

func pythonUnknownSupplyChainReachability(
	finding scfinding.SupplyChainImpactFinding,
	detail string,
	maturity string,
) scfinding.SupplyChainReachability {
	missing := supplyChainReachabilityMissingEvidence(finding, "pypi")
	state := scfinding.SupplyChainReachabilityMissingEvidence
	reason := "Python parser or SCIP reachability evidence is missing for the PyPI package"
	if hasPythonAmbiguousReachabilityEvidence(missing) {
		state = scfinding.SupplyChainReachabilityUnknown
		reason = "Python parser evidence is ambiguous because dynamic imports, plugin loading, or package API identity gaps remain"
	}
	return scfinding.SupplyChainReachability{
		State:            state,
		Confidence:       "unknown",
		Source:           "python_parser",
		Evidence:         detail,
		Reason:           reason,
		LanguageMaturity: maturity,
		MissingEvidence:  missing,
	}
}

func hasPythonAmbiguousReachabilityEvidence(values []string) bool {
	for _, value := range values {
		value = strings.ToLower(strings.TrimSpace(value))
		if strings.Contains(value, "dynamic import") ||
			strings.Contains(value, "plugin loading") ||
			strings.Contains(value, "api identity") {
			return true
		}
	}
	return false
}

func supplyChainReachabilitySourceForUnknown(ecosystem string, detail string) string {
	if ecosystem == "gomod" {
		return "govulncheck"
	}
	if ecosystem == "pypi" {
		return "python_parser"
	}
	if detail == "package_manifest" {
		return "parser"
	}
	return "evidence_gap"
}

func supplyChainReachabilityMissingEvidence(
	finding scfinding.SupplyChainImpactFinding,
	ecosystem string,
) []string {
	missing := payloadcore.UniqueSortedStrings(finding.MissingEvidence)
	if ecosystem == "gomod" && !hasGovulncheckMissingEvidence(missing) {
		missing = append(missing, "govulncheck call-graph evidence missing")
	}
	return payloadcore.UniqueSortedStrings(missing)
}

func hasGovulncheckMissingEvidence(values []string) bool {
	for _, value := range values {
		if strings.Contains(strings.ToLower(value), "govulncheck") {
			return true
		}
	}
	return false
}

func supplyChainReachabilityLanguageMaturity(ecosystem string) string {
	switch ecosystem {
	case "gomod":
		return "implemented"
	case "npm", "pypi", "maven", "gradle", "composer", "rubygems", "cargo", "nuget":
		return "partial"
	case "pub", "hex", "swift":
		return "unsupported"
	default:
		return "unavailable"
	}
}
