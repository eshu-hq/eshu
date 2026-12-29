// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reach

import (
	"slices"
	"sort"
	"strings"

	packageidentity "github.com/eshu-hq/eshu/go/internal/contract/pkg/identity"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
)

// GoVulnerabilityReachability names one of the six Go-vulnerability
// reachability levels Eshu publishes per (advisory, module, repository) tuple.
type GoVulnerabilityReachability string

// GoVulnReachabilityModuleOnly defines a supply-chain domain constant in the reach package.
const

// GoVulnReachabilityModuleOnly means Eshu only saw the vulnerable module
// listed in go.mod/go.sum. No import-graph or call-graph evidence is
// available, so the advisory may or may not be reachable from any entry
// point.
GoVulnReachabilityModuleOnly GoVulnerabilityReachability = "module_only"

// GoVulnReachabilityPackageImportReachable defines a supply-chain domain constant in the reach package.
const

// GoVulnReachabilityPackageImportReachable means at least one vulnerable
// package is in the workload's import graph (govulncheck saw a frame with
// a vulnerable package but no concrete symbol).
GoVulnReachabilityPackageImportReachable GoVulnerabilityReachability = "package_import_reachable"

// GoVulnReachabilitySymbolReachable defines a supply-chain domain constant in the reach package.
const

// GoVulnReachabilitySymbolReachable means govulncheck recorded at least
// one full call trace from an entry point into a vulnerable symbol.
GoVulnReachabilitySymbolReachable GoVulnerabilityReachability = "symbol_reachable"

// GoVulnReachabilityNotCalled defines a supply-chain domain constant in the reach package.
const

// GoVulnReachabilityNotCalled means govulncheck observed the vulnerable
// package or symbol but proved that no call path from an entry point
// reaches it.
GoVulnReachabilityNotCalled GoVulnerabilityReachability = "not_called"

// GoVulnReachabilityUnknown defines a supply-chain domain constant in the reach package.
const

// GoVulnReachabilityUnknown means Eshu cannot decide reachability from the
// available evidence (for example, a govulncheck run with imports-only
// analysis or a finding without trace data).
GoVulnReachabilityUnknown GoVulnerabilityReachability = "unknown"

// GoVulnReachabilityAnalysisFailed defines a supply-chain domain constant in the reach package.
const

// GoVulnReachabilityAnalysisFailed means a govulncheck scan that should
// have produced reachability evidence for this finding did not finish:
// the reducer joined at least one unfinished-scan scanner_worker.warning
// for the finding's scope, and the underlying fact state (not_called,
// module_only, or unknown) cannot be trusted. A finished scan's
// reachable verdict (symbol or import level) is never rewritten: the
// fact wins over any joined warning.
GoVulnReachabilityAnalysisFailed GoVulnerabilityReachability = "analysis_failed"

// GoVulnerabilityFinding is the reducer-owned classification for one Go
// vulnerability advisory observed against one workload repository.
//
// The struct preserves the underlying evidence so API/MCP can explain *why*
// Eshu chose a level: the module path, repository anchor, govulncheck-compat
// call trace, deepest symbol, and missing evidence fields.
type GoVulnerabilityFinding struct {
	CveAliases []string
	// OSVID is the Go vulnerability advisory identifier (for example,
	// "GO-2022-0969").
	OSVID string
	// ModulePath is the Go module path (from go.mod) used to match the
	// advisory. Empty when the reducer only has reachability evidence.
	ModulePath string
	// RequiredVersion is the version pinned in go.mod (after replacement,
	// when a `replace` directive applies).
	RequiredVersion string
	// ReplacementPath is the module path after a `replace` directive, when
	// present.
	ReplacementPath string
	// ReplacementVersion is the version after a `replace` directive, when
	// present.
	ReplacementVersion string
	// Indirect is true when the require row was an indirect dependency.
	Indirect bool
	// RepositoryID anchors the finding to the source repository whose go.mod
	// produced the evidence.
	RepositoryID string
	// RelativePath is the path of the go.mod inside the repository.
	RelativePath string
	// PackagePath is the deepest vulnerable Go package from the govulncheck
	// trace, when present.
	PackagePath string
	// Symbol is the deepest vulnerable Go symbol from the govulncheck trace,
	// when present.
	Symbol string
	// CallTrace preserves govulncheck-compatible call-frame evidence in stack
	// order (entry point first, vulnerable symbol last).
	CallTrace []GoVulnerabilityCallFrame
	// ScanLevel is the depth of the govulncheck scan that produced this
	// finding ("module", "package", or "symbol"). Blank when the fact
	// predates the provenance fields.
	ScanLevel string
	// ScanMode is how the scanned code was read ("source" or "binary").
	// Blank when the fact predates the provenance fields.
	ScanMode string
	// ScannerVersion is the govulncheck release that produced this
	// finding. Blank when the fact predates the provenance fields.
	ScannerVersion string
	// TraceCount is the number of call traces the scanner found for this
	// (advisory, module) pair; CallTrace carries only one of them. Nil
	// when the fact predates the provenance fields, distinct from a
	// reported 0.
	TraceCount *int
	// Reachability is the classification produced by this reducer.
	Reachability GoVulnerabilityReachability
	// Reason names the rule that produced the classification, so the API can
	// explain the decision.
	Reason string
	// MissingEvidence lists what would change the classification (for example,
	// "import graph evidence missing").
	MissingEvidence []string
	// EvidenceFactIDs lists the FactIDs that produced this finding (module
	// evidence + reachability evidence).
	EvidenceFactIDs []string
}

// GoVulnerabilityCallFrame is one frame in a preserved govulncheck call
// trace.
type GoVulnerabilityCallFrame struct {
	Module   string
	Version  string
	Package  string
	Function string
	Receiver string
	Position string
}

// ClassifyGoVulnerabilityReachability joins Go module evidence facts and
// govulncheck-compat call-reachability facts into one classified finding per
// (advisory, module, repository) tuple. The function does not look up live
// advisory data; advisory truth comes from existing
// `vulnerability.affected_package` facts and is correlated by module path.
//
// Before emitting, the classifier checks whether the module's effective
// version (the replacement version when a `replace` directive supplied one,
// otherwise the declared `required_version`) is in any source-reported
// affected range. Findings where the advisory's SEMVER ranges or fixed
// versions prove the resolved version is safe are dropped. Findings where
// range data is missing or unparseable are kept with an "advisory
// affected-range evidence missing" note so partial advisory truth stays
// visible instead of silently filtered. Findings with govulncheck evidence
// bypass the version filter because govulncheck already proved the binary
// actually used the vulnerable code.
//
// Classification levels (most-specific wins):
//
//  1. symbol_reachable     — govulncheck recorded a full call trace including
//     the vulnerable function symbol.
//  2. package_import_reachable — govulncheck saw a vulnerable package but no
//     symbol-level frame.
//  3. not_called           — govulncheck observed the vulnerable surface but
//     proved no entry point calls it.
//  4. module_only          — module evidence exists for the vulnerable module
//     but no govulncheck reachability evidence is available.
//  5. unknown              — module evidence is missing or partial.
//  6. analysis_failed      — an unfinished-scan warning joined the finding
//     while its fact state was not_called, module_only, or unknown; the
//     unfinished scan's verdict is untrustworthy. Reachable fact states
//     (symbol or import level) are never rewritten by a joined warning.
func ClassifyGoVulnerabilityReachability(envelopes []facts.Envelope) []GoVulnerabilityFinding {
	findings, _, _ := ClassifyGoVulnerabilityReachabilityWithQuarantine(envelopes)
	return findings
}

// ClassifyGoVulnerabilityReachabilityWithQuarantine is the quarantine-aware
// counterpart ClassifyGoVulnerabilityReachability delegates to, and
// buildSupplyChainImpactIndexWithQuarantine calls directly so the reducer
// intent path can report each malformed vulnerability.go_module_evidence or
// vulnerability.go_call_reachability fact as a visible input_invalid
// dead-letter via factdecode.RecordQuarantinedFacts. A non-decode error (a fatal
// condition factdecode.PartitionDecodeFailures did not quarantine) is returned so the
// caller fails the whole intent for durable triage. The classification logic
// itself is unchanged from ClassifyGoVulnerabilityReachability.
func ClassifyGoVulnerabilityReachabilityWithQuarantine(envelopes []facts.Envelope) ([]GoVulnerabilityFinding, []factdecode.QuarantinedFact, error) {
	modules, moduleQuarantined, err := extractGoModuleEvidenceRowsWithQuarantine(envelopes)
	if err != nil {
		return nil, nil, err
	}
	reachability, reachQuarantined, err := extractGovulncheckReachabilityRowsWithQuarantine(envelopes)
	if err != nil {
		return nil, nil, err
	}
	quarantined := append(moduleQuarantined, reachQuarantined...)
	warningsByRepo, warnQuarantined, err := ExtractGoReachabilityWarningsWithQuarantine(envelopes)
	if err != nil {
		return nil, nil, err
	}
	quarantined = append(quarantined, warnQuarantined...)
	advisories := extractGoAffectedPackages(envelopes)

	moduleByRepoModule := GroupGoModuleEvidence(modules)
	reachByRepoOSV := groupGoReachability(reachability)
	advisoryByModule := GroupGoAdvisoryByModule(advisories)
	advisoryRowsByModuleOSV := IndexGoAdvisoryRowsByModuleOSV(advisories)

	findings := make([]GoVulnerabilityFinding, 0)

	for _, moduleRows := range moduleByRepoModule {
		modulePath := moduleRows[0].ModulePath
		repositoryID := moduleRows[0].RepositoryID
		osvIDs := advisoryByModule[packageidentity.LowerASCII(modulePath)]
		if len(osvIDs) == 0 {
			continue
		}
		module := selectGoModuleEvidence(moduleRows)
		for _, osvID := range osvIDs {
			advisoryRows := advisoryRowsByModuleOSV[packageidentity.LowerASCII(modulePath)+"\x00"+osvID]
			applicability := goAdvisoryApplicabilityForModule(advisoryRows, module)
			reachRows := GoReachabilityRowsForModule(reachByRepoOSV[repositoryID+"\x00"+osvID], modulePath)
			if !applicability.applicable && len(reachRows) == 0 {
				if applicability.hasRangeEvidence {
					// Source advisory range data proved the resolved version
					// is outside the affected window. Drop the finding so
					// callers do not see a vulnerability for a safe (often
					// patched-via-replace) Go module.
					continue
				}
				// No usable range data; emit a finding so the missing
				// evidence is visible instead of silently dropped.
			}
			finding := classifyGoVulnerabilityForModuleAdvisory(moduleRows, reachRows, osvID)
			for _, row := range advisoryRows {
				if alias := strings.TrimSpace(row.cveID); alias != "" && alias != osvID {
					finding.CveAliases = append(finding.CveAliases, alias)
				}
			}
			sort.Strings(finding.CveAliases)
			finding.CveAliases = slices.Compact(finding.CveAliases)
			if !applicability.applicable && !applicability.hasRangeEvidence {
				finding.MissingEvidence = append(finding.MissingEvidence, "advisory affected-range evidence missing")
				sort.Strings(finding.MissingEvidence)
			}
			// An unfinished go_reachability scan rewrites an untrustworthy
			// verdict to analysis_failed (#10043): the scan produced no
			// reachability fact for the finding's scope, so a not_called,
			// module_only, or unknown verdict cannot be trusted. A
			// finished scan's reachable verdict (symbol or import level)
			// wins untouched: the fact stands and the warning stays out
			// of MissingEvidence. A warning with a blank relative_path
			// covers the repository; a warning naming a go.mod joins only
			// the findings whose module evidence rows include that file
			// (#10029 R2, #11002).
			if finding.RepositoryID != "" {
				if warnings := warningsByRepo[finding.RepositoryID]; len(warnings) > 0 {
					joined := make([]string, 0, len(warnings))
					for _, warning := range warnings {
						// Blank (absent or whitespace-only) paths are
						// repository scope; anything else must byte-match
						// one of the finding's go.mod rows (#11002).
						if strings.TrimSpace(warning.relativePath) != "" && !goModuleEvidenceRowsIncludeRelativePath(moduleRows, warning.relativePath) {
							continue
						}
						joined = append(joined, warning.message)
					}
					if len(joined) > 0 {
						switch finding.Reachability {
						case GoVulnReachabilitySymbolReachable, GoVulnReachabilityPackageImportReachable:
							// A finished scan proved reachability: the fact
							// wins, so the warning neither flips the
							// verdict nor names missing evidence.
						case GoVulnReachabilityNotCalled, GoVulnReachabilityModuleOnly, GoVulnReachabilityUnknown:
							finding.Reachability = GoVulnReachabilityAnalysisFailed
							finding.Reason = "govulncheck scan did not finish, so Eshu cannot classify reachability"
							finding.MissingEvidence = append(finding.MissingEvidence, payloadcore.UniqueSortedStrings(joined)...)
							finding.MissingEvidence = append(finding.MissingEvidence, "govulncheck call-graph evidence missing")
							finding.MissingEvidence = payloadcore.UniqueSortedStrings(finding.MissingEvidence)
							sort.Strings(finding.MissingEvidence)
						default:
							// Any other verdict keeps its fact state: only the
							// three known untrustworthy states flip to
							// analysis_failed. Listed so the switch stays
							// exhaustive over GoVulnerabilityReachability.
						}
					}
				}
			}
			findings = append(findings, finding)
		}
	}

	sort.SliceStable(findings, func(i, j int) bool {
		if findings[i].RepositoryID != findings[j].RepositoryID {
			return findings[i].RepositoryID < findings[j].RepositoryID
		}
		if findings[i].OSVID != findings[j].OSVID {
			return findings[i].OSVID < findings[j].OSVID
		}
		return findings[i].ModulePath < findings[j].ModulePath
	})
	return findings, quarantined, nil
}

// IndexGoAdvisoryRowsByModuleOSV executes supply-chain reducer logic in the reach package.
func IndexGoAdvisoryRowsByModuleOSV(rows []GoAffectedPackageRow) map[string][]GoAffectedPackageRow {
	out := make(map[string][]GoAffectedPackageRow, len(rows))
	for _, row := range rows {
		key := packageidentity.LowerASCII(row.ModulePath) + "\x00" + row.OsvID
		out[key] = append(out[key], row)
	}
	return out
}

func classifyGoVulnerabilityForModuleAdvisory(
	modules []GoModuleEvidenceRow,
	reaches []GoReachabilityRow,
	osvID string,
) GoVulnerabilityFinding {
	finding := GoVulnerabilityFinding{OSVID: osvID}
	if len(modules) > 0 {
		module := selectGoModuleEvidence(modules)
		finding.ModulePath = module.ModulePath
		finding.RequiredVersion = module.requiredVersion
		finding.ReplacementPath = module.replacementPath
		finding.ReplacementVersion = module.replacementVersion
		finding.Indirect = module.indirect
		finding.RepositoryID = module.RepositoryID
		finding.RelativePath = module.relativePath
		finding.EvidenceFactIDs = append(finding.EvidenceFactIDs, module.factID)
	}
	if len(reaches) > 0 {
		best := selectGoReachability(reaches)
		finding.PackagePath = best.deepestPackage
		finding.Symbol = best.deepestSymbol
		finding.CallTrace = best.trace
		finding.ScanLevel = best.scanLevel
		finding.ScanMode = best.scanMode
		finding.ScannerVersion = best.scannerVersion
		finding.TraceCount = best.traceCount
		finding.EvidenceFactIDs = append(finding.EvidenceFactIDs, best.factID)
		if finding.ModulePath == "" {
			finding.ModulePath = best.DeepestModule
		}
		switch best.level {
		case "symbol":
			finding.Reachability = GoVulnReachabilitySymbolReachable
			finding.Reason = "govulncheck recorded a call trace into a vulnerable symbol"
		case "import":
			finding.Reachability = GoVulnReachabilityPackageImportReachable
			finding.Reason = "govulncheck observed a vulnerable package in the import graph"
		case "not_called":
			finding.Reachability = GoVulnReachabilityNotCalled
			finding.Reason = "govulncheck proved the vulnerable surface is not called from any entry point"
		case "module":
			finding.Reachability = GoVulnReachabilityModuleOnly
			finding.Reason = "govulncheck matched only the vulnerable module, not an import or call"
		default:
			finding.Reachability = GoVulnReachabilityUnknown
			finding.Reason = "govulncheck recorded a finding but Eshu cannot classify reachability"
		}
		if finding.Reachability == GoVulnReachabilityPackageImportReachable {
			finding.MissingEvidence = append(finding.MissingEvidence, "symbol-level call trace missing")
		}
		if finding.Reachability == GoVulnReachabilityModuleOnly {
			finding.MissingEvidence = append(finding.MissingEvidence, "import-graph evidence missing")
		}
		sort.Strings(finding.MissingEvidence)
		finding.EvidenceFactIDs = payloadcore.UniqueSortedStrings(finding.EvidenceFactIDs)
		return finding
	}
	if finding.ModulePath != "" {
		finding.Reachability = GoVulnReachabilityModuleOnly
		finding.Reason = "vulnerable module declared in go.mod; no govulncheck evidence loaded"
		finding.MissingEvidence = []string{"govulncheck call-graph evidence missing"}
		finding.EvidenceFactIDs = payloadcore.UniqueSortedStrings(finding.EvidenceFactIDs)
		return finding
	}
	finding.Reachability = GoVulnReachabilityUnknown
	finding.Reason = "no Go module or govulncheck evidence joined for this advisory"
	finding.MissingEvidence = []string{
		"go.mod module evidence missing",
		"govulncheck call-graph evidence missing",
	}
	return finding
}

// goAdvisoryApplicability is the per-(advisory, module) decision the
// classifier reaches before emitting a finding. It mirrors what the existing
// supply-chain impact reducer does for non-Go ecosystems: a safe (post-fix)
// version is dropped, an ambiguous match keeps a finding visible with
// missing-evidence notes, and an exact range match emits with full evidence.
type goAdvisoryApplicability struct {
	// applicable is true when the module's effective version is in at least
	// one source-reported affected range, or when no usable range data was
	// available and the reducer cannot decide.
	applicable bool
	// hasRangeEvidence is true when at least one affected_range carried
	// usable SEMVER events. When false, the reducer keeps the finding under
	// "unknown" applicability rather than silently filtering it.
	hasRangeEvidence bool
}
