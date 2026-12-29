// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reach

import (
	"strings"

	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/advisory"

	vulnerabilityv1 "github.com/eshu-hq/eshu-sdk/factschema/vulnerability/v1"
	packageidentity "github.com/eshu-hq/eshu/go/internal/contract/pkg/identity"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

// GoModuleEvidenceRow defines a supply-chain domain type in the reach package.
type GoModuleEvidenceRow struct {
	factID             string
	RepositoryID       string
	relativePath       string
	ModulePath         string
	requiredVersion    string
	replacementPath    string
	replacementVersion string
	indirect           bool
	lineNumber         int
}

// GoReachabilityRow defines a supply-chain domain type in the reach package.
type GoReachabilityRow struct {
	factID         string
	repositoryID   string
	osvID          string
	DeepestModule  string
	deepestPackage string
	deepestSymbol  string
	level          string
	trace          []GoVulnerabilityCallFrame
	// scanLevel, scanMode, scannerVersion, and traceCount are the scan
	// provenance the govulncheck emitter recorded for this
	// (advisory, module) pair (#10028). They ride the row so the
	// classifier can preserve them on the finding and the explain
	// payload can report which scan produced the verdict.
	scanLevel      string
	scanMode       string
	scannerVersion string
	traceCount     *int
}

// goReachabilityWarningAnalyzer names the scanner_worker.warning producer
// whose failures join Go findings. The warning kind is shared with image
// analyzers; only go_reachability warnings speak for govulncheck verdicts.
const goReachabilityWarningAnalyzer = "go_reachability"

// goReachabilityWarningCompletedStatus names the analysis_status of a
// finished scan. Such a warning reports that nothing was left unscanned, so
// it is not missing evidence and joins no finding.
const goReachabilityWarningCompletedStatus = "completed"

// GoAffectedPackageRow defines a supply-chain domain type in the reach package.
type GoAffectedPackageRow struct {
	cveID            string
	OsvID            string
	ModulePath       string
	affectedRanges   []supplychainmodel.AffectedRange
	affectedVersions []string
	fixedVersions    []string
}

// extractGoModuleEvidenceRowsWithQuarantine decodes each
// vulnerability.go_module_evidence fact through the contracts seam. A fact
// missing a required identity field (repository_id, relative_path,
// module_path) is routed through factdecode.PartitionDecodeFailures into the returned
// quarantine list rather than silently excluded with no operator signal; any
// OTHER decode error is returned fatally.
func extractGoModuleEvidenceRowsWithQuarantine(envelopes []facts.Envelope) ([]GoModuleEvidenceRow, []factdecode.QuarantinedFact, error) {
	out := make([]GoModuleEvidenceRow, 0)
	var quarantined []factdecode.QuarantinedFact
	for _, envelope := range envelopes {
		if envelope.FactKind != chain.VulnerabilityGoModuleEvidenceFactKind || envelope.IsTombstone {
			continue
		}
		evidence, err := schemadecode.DecodeVulnerabilityGoModuleEvidence(envelope)
		if err != nil {
			q, isQuarantine, fatal := factdecode.PartitionDecodeFailures(envelope, err)
			if fatal != nil {
				return nil, nil, fatal
			}
			if isQuarantine {
				quarantined = append(quarantined, q)
			}
			continue
		}
		out = append(out, GoModuleEvidenceRow{
			factID:             envelope.FactID,
			RepositoryID:       evidence.RepositoryID,
			relativePath:       evidence.RelativePath,
			ModulePath:         evidence.ModulePath,
			requiredVersion:    payloadcore.DerefString(evidence.RequiredVersion),
			replacementPath:    payloadcore.DerefString(evidence.ReplacementPath),
			replacementVersion: payloadcore.DerefString(evidence.ReplacementVersion),
			indirect:           payloadcore.DerefBool(evidence.Indirect),
			lineNumber:         int(derefInt32(evidence.LineNumber)),
		})
	}
	return out, quarantined, nil
}

// extractGovulncheckReachabilityRowsWithQuarantine decodes each
// vulnerability.go_call_reachability fact through the contracts seam. A fact
// missing a required identity field (repository_id, osv_id) is routed
// through factdecode.PartitionDecodeFailures into the returned quarantine list rather
// than silently excluded with no operator signal; any OTHER decode error is
// returned fatally.
func extractGovulncheckReachabilityRowsWithQuarantine(envelopes []facts.Envelope) ([]GoReachabilityRow, []factdecode.QuarantinedFact, error) {
	out := make([]GoReachabilityRow, 0)
	var quarantined []factdecode.QuarantinedFact
	for _, envelope := range envelopes {
		if envelope.FactKind != chain.VulnerabilityGoCallReachabilityFactKind || envelope.IsTombstone {
			continue
		}
		finding, err := schemadecode.DecodeVulnerabilityGoCallReachability(envelope)
		if err != nil {
			q, isQuarantine, fatal := factdecode.PartitionDecodeFailures(envelope, err)
			if fatal != nil {
				return nil, nil, fatal
			}
			if isQuarantine {
				quarantined = append(quarantined, q)
			}
			continue
		}
		out = append(out, GoReachabilityRow{
			factID:         envelope.FactID,
			repositoryID:   finding.RepositoryID,
			osvID:          finding.OSVID,
			DeepestModule:  payloadcore.DerefString(finding.DeepestModule),
			deepestPackage: payloadcore.DerefString(finding.DeepestPackage),
			deepestSymbol:  payloadcore.DerefString(finding.DeepestSymbol),
			level:          payloadcore.DerefString(finding.ReachabilityLevel),
			trace:          goVulnerabilityCallFramesFromTyped(finding.Trace),
			scanLevel:      payloadcore.DerefString(finding.ScanLevel),
			scanMode:       payloadcore.DerefString(finding.ScanMode),
			scannerVersion: payloadcore.DerefString(finding.ScannerVersion),
			traceCount:     finding.TraceCount,
		})
	}
	return out, quarantined, nil
}

// GoReachabilityWarning is one unfinished go_reachability scan's
// missing-evidence entry: the failure-class message plus the go.mod scope the
// warning names. An empty relativePath is repository scope (a blank or absent
// warning relative_path covers the whole repository); a non-empty one names
// the failing go.mod file, byte-equal to the relative_path on that file's
// go_module_evidence rows (#11002).
type GoReachabilityWarning struct {
	message      string
	relativePath string
}

// ExtractGoReachabilityWarningsWithQuarantine indexes unfinished
// go_reachability scans by repository: each scanner_worker.warning carrying a
// repository_id and a non-completed analysis_status contributes one
// "govulncheck scan <reason>" row naming the failure class that stopped the
// scan, scoped to the warning's relative_path (repository scope when blank or
// absent). A warning that names no repository (a pre-contract emitter) joins
// nothing, a finished scan reports no gap, and another analyzer's warnings
// speak for that analyzer, not for govulncheck. A warning missing a required
// identity field is routed through factdecode.PartitionDecodeFailures into
// the returned quarantine list rather than silently excluded; any OTHER
// decode error is returned fatally.
func ExtractGoReachabilityWarningsWithQuarantine(envelopes []facts.Envelope) (map[string][]GoReachabilityWarning, []factdecode.QuarantinedFact, error) {
	out := make(map[string][]GoReachabilityWarning)
	seen := make(map[string]struct{})
	var quarantined []factdecode.QuarantinedFact
	for _, envelope := range envelopes {
		if envelope.FactKind != facts.ScannerWorkerWarningFactKind || envelope.IsTombstone {
			continue
		}
		warning, err := schemadecode.DecodeScannerWorkerWarning(envelope)
		if err != nil {
			q, isQuarantine, fatal := factdecode.PartitionDecodeFailures(envelope, err)
			if fatal != nil {
				return nil, nil, fatal
			}
			if isQuarantine {
				quarantined = append(quarantined, q)
			}
			continue
		}
		if warning.Analyzer != goReachabilityWarningAnalyzer {
			continue
		}
		repositoryID := strings.TrimSpace(payloadcore.DerefString(warning.RepositoryID))
		if repositoryID == "" {
			continue
		}
		if strings.TrimSpace(warning.AnalysisStatus) == goReachabilityWarningCompletedStatus {
			continue
		}
		reason := strings.TrimSpace(warning.Reason)
		if reason == "" {
			continue
		}
		// The match key stays raw: repository scope iff the path is absent or
		// whitespace-only, otherwise byte-equal against the evidence rows
		// (#11002). Trimming happens only in the blank check, never in the
		// match.
		relativePath := payloadcore.DerefString(warning.RelativePath)
		dedupKey := repositoryID + "\x00" + reason + "\x00" + relativePath
		if _, ok := seen[dedupKey]; ok {
			continue
		}
		seen[dedupKey] = struct{}{}
		message := "govulncheck scan " + reason
		if strings.TrimSpace(relativePath) != "" {
			message += " at " + relativePath
		}
		out[repositoryID] = append(out[repositoryID], GoReachabilityWarning{
			message:      message,
			relativePath: relativePath,
		})
	}
	return out, quarantined, nil
}

// goModuleEvidenceRowsIncludeRelativePath reports whether any of the module
// evidence rows behind a finding names the warned go.mod path. A finding
// groups every go.mod that requires the dependency, so a warning for one of
// those files joins the finding even when the finding reports another file;
// a warning for a file none of the rows names joins nothing (#11002).
func goModuleEvidenceRowsIncludeRelativePath(rows []GoModuleEvidenceRow, relativePath string) bool {
	for _, row := range rows {
		if row.relativePath == relativePath {
			return true
		}
	}
	return false
}

// goVulnerabilityCallFramesFromTyped converts the typed
// vulnerabilityv1.CallFrame slice into the reducer's internal
// GoVulnerabilityCallFrame rows.
func goVulnerabilityCallFramesFromTyped(frames []vulnerabilityv1.CallFrame) []GoVulnerabilityCallFrame {
	if len(frames) == 0 {
		return nil
	}
	out := make([]GoVulnerabilityCallFrame, 0, len(frames))
	for _, frame := range frames {
		out = append(out, GoVulnerabilityCallFrame{
			Module:   payloadcore.DerefString(frame.Module),
			Version:  payloadcore.DerefString(frame.Version),
			Package:  payloadcore.DerefString(frame.Package),
			Function: payloadcore.DerefString(frame.Function),
			Receiver: payloadcore.DerefString(frame.Receiver),
			Position: payloadcore.DerefString(frame.Position),
		})
	}
	return out
}

// extractGoAffectedPackages projects the Go-ecosystem subset of
// vulnerability.affected_package facts into goAffectedPackageRow values. It
// decodes through the same typed contracts seam the primary
// buildSupplyChainImpactIndexWithQuarantine loop uses for this kind, but does
// NOT quarantine on decode error here: that loop is the single authoritative
// place a vulnerability.affected_package fact is quarantined and counted, so
// this second, Go-specific projection silently skips a fact that fails decode
// (mirroring its own pre-existing skip-on-blank-package-name/osvID tolerance)
// rather than double-reporting the same malformed fact as two separate
// quarantines.
//
// The typed AffectedPackage struct carries no dedicated ModulePath field: the
// wire payload's Go module identity always rides in package_name (the OSV/
// GHSA/go.mod collectors never populate a separate module_path key on this
// kind — that key exists only on vulnerability.go_module_evidence), so
// PackageName is the sole source, matching the pre-typing
// payloadcore.FirstNonBlank(module_path, package_name) fallback's real-world behavior.
func extractGoAffectedPackages(envelopes []facts.Envelope) []GoAffectedPackageRow {
	out := make([]GoAffectedPackageRow, 0)
	for _, envelope := range envelopes {
		if envelope.FactKind != chain.VulnerabilityAffectedPackageFactKind || envelope.IsTombstone {
			continue
		}
		pkg, err := schemadecode.DecodeVulnerabilityAffectedPackage(envelope)
		if err != nil {
			continue
		}
		ecosystem := packageidentity.LowerASCII(payloadcore.DerefString(pkg.Ecosystem))
		if ecosystem != "go" && ecosystem != "go-module" && ecosystem != "golang" && ecosystem != "gomod" {
			continue
		}
		modulePath := payloadcore.DerefString(pkg.PackageName)
		osvID := payloadcore.FirstNonBlank(pkg.AdvisoryID, payloadcore.DerefString(pkg.CVEID))
		if modulePath == "" || osvID == "" {
			continue
		}
		out = append(out, GoAffectedPackageRow{
			cveID:            payloadcore.DerefString(pkg.CVEID),
			OsvID:            osvID,
			ModulePath:       modulePath,
			affectedRanges:   advisory.SupplyChainAffectedRangesFromTyped(pkg.AffectedRanges),
			affectedVersions: pkg.AffectedVersions,
			fixedVersions:    pkg.FixedVersions,
		})
	}
	return out
}

// derefInt32 returns the pointed-to int32, or 0 for a nil pointer. The
// vulnerability.go_module_evidence typed decode carries LineNumber as
// *int32 so an absent line anchor stays distinct from an observed 0, mirroring
// the pre-typing supplyChainInt's own default-to-zero behavior for callers
// that only need the value, not the presence.
func derefInt32(value *int32) int32 {
	if value == nil {
		return 0
	}
	return *value
}
