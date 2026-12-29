// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence

import (
	"context"
	"log/slog"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/advisory"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/writer"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"

	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// SupplyChainImpactTiming records success-path phase timings for the
// supply_chain_impact reducer domain. These wrappers measure existing work only:
// they do not alter fact loading, matching, durable writes, or counter emission.
type SupplyChainImpactTiming struct {
	LoadScopeFactsDuration             time.Duration
	LoadRepositoryFactsDuration        time.Duration
	LoadManifestDependenciesDuration   time.Duration
	LoadActiveEvidenceDuration         time.Duration
	LoadOSPackageAdvisoryDuration      time.Duration
	LoadScannerAnalysisScopeDuration   time.Duration
	LoadResolvedDigestEvidenceDuration time.Duration
	LoadSSMHostDuration                time.Duration
	LoadPythonReachabilityDuration     time.Duration
	LoadJVMReachabilityDuration        time.Duration
	loadGoReachabilityDuration         time.Duration
	LoadAuthorizedTargetsDuration      time.Duration
	SecurityAlertScopingDuration       time.Duration
	BuildFindingsDuration              time.Duration
	EvaluateSuppressionsDuration       time.Duration
	WriteFindingsDuration              time.Duration
	EmitCountersDuration               time.Duration
	TotalDuration                      time.Duration
}

// SupplyChainImpactActiveEvidenceScopeResolution defines a supply-chain domain constant in the evidence package.
const

// SupplyChainImpactActiveEvidenceScopeResolution labels the statement
// that resolves repository IDs to active scope IDs.
SupplyChainImpactActiveEvidenceScopeResolution = "scope_resolution"

// SupplyChainImpactActiveEvidencePayloadPage defines a supply-chain domain constant in the evidence package.
const

// SupplyChainImpactActiveEvidencePayloadPage labels one primary-key
// payload page.
SupplyChainImpactActiveEvidencePayloadPage = "payload_page"

// SupplyChainImpactActiveEvidenceIdentity defines a supply-chain domain constant in the evidence package.
const

// SupplyChainImpactActiveEvidenceIdentity labels one canonical identity
// stream page.
SupplyChainImpactActiveEvidenceIdentity = "identity"

// SupplyChainImpactActiveEvidenceFileFold defines a supply-chain domain constant in the evidence package.
const

// SupplyChainImpactActiveEvidenceFileFold labels one parser file payload
// page folded into a FileReachabilityFold instead of returned (#9781).
SupplyChainImpactActiveEvidenceFileFold = "file_fold"

// SupplyChainImpactActiveEvidenceBranchStat is one statement of one
// active-evidence load: its label, the rows it returned, and its wall time.
type SupplyChainImpactActiveEvidenceBranchStat struct {
	Branch   string
	Rows     int
	Duration time.Duration
	// PayloadBytes is the raw payload bytes the statement read (payload_page,
	// identity, file_fold); zero for statements that return only IDs (#9781).
	PayloadBytes int64
}

// SupplyChainImpactActiveEvidenceLoadStats accounts for one
// ListActiveSupplyChainImpactFacts call: every statement it issued, how many
// fact IDs it resolved, how many payload pages it fetched, how many rows the
// foreign-key guard returned, and whether the suppression tail was truncated.
type SupplyChainImpactActiveEvidenceLoadStats struct {
	Branches        []SupplyChainImpactActiveEvidenceBranchStat
	ResolvedFactIDs int
	PayloadPages    int
	GuardRows       int
	// GuardKinds lists, sorted and distinct, the kinds of the guard rows.
	GuardKinds           []string
	SuppressionTruncated bool
	// FoldedFiles is how many parser file envelopes the load folded into the
	// filter's FileFold instead of returning (#9781).
	FoldedFiles int
	// FoldedPayloadBytes is the raw JSON bytes of those files. They are decoded
	// one row at a time and dropped, so they are never charged to the budget.
	FoldedPayloadBytes int64
	// RetainedPayloadBytes is the raw JSON bytes of the envelopes the load
	// returned. The pass keeps them decoded, so the byte budget charges them.
	RetainedPayloadBytes int64
}

// ActiveSupplyChainImpactFactStatsLoader is the optional loader surface that
// reports per-statement accounting; loaders without it still work through
// activeSupplyChainImpactFactLoader.
type ActiveSupplyChainImpactFactStatsLoader interface {
	ListActiveSupplyChainImpactFactsWithStats(context.Context, SupplyChainImpactFactFilter) ([]facts.Envelope, SupplyChainImpactActiveEvidenceLoadStats, error)
}

// SupplyChainImpactActiveEvidenceTally sums the active-evidence load
// accounting across every ListActiveSupplyChainImpactFacts call of one pass
// (the until-stable rounds and the chunked digest and peer-identity loads).
type SupplyChainImpactActiveEvidenceTally struct {
	loads           int
	resolvedFactIDs int
	payloadPages    int
	guardRows       int
	truncatedLoads  int
	// filesFolded, payloadBytesFolded and payloadBytesRetained sum the #9781
	// payload accounting: files reduced by a fold, and the raw JSON bytes the
	// pass dropped versus kept.
	filesFolded          int
	payloadBytesFolded   int64
	payloadBytesRetained int64
	branchRows           map[string]int
	branchDurations      map[string]time.Duration
	// branchStatements counts the statements each branch issued. A chunked branch
	// reports one stat per statement (#9994).
	branchStatements map[string]int
}

// add folds one load's statement accounting into the tally.
func (t *SupplyChainImpactActiveEvidenceTally) add(stats SupplyChainImpactActiveEvidenceLoadStats) {
	if t.branchRows == nil {
		t.branchRows = map[string]int{}
		t.branchDurations = map[string]time.Duration{}
		t.branchStatements = map[string]int{}
	}
	t.loads++
	t.resolvedFactIDs += stats.ResolvedFactIDs
	t.payloadPages += stats.PayloadPages
	t.guardRows += stats.GuardRows
	t.filesFolded += stats.FoldedFiles
	t.payloadBytesFolded += stats.FoldedPayloadBytes
	t.payloadBytesRetained += stats.RetainedPayloadBytes
	if stats.SuppressionTruncated {
		t.truncatedLoads++
	}
	for _, branch := range stats.Branches {
		t.branchRows[branch.Branch] += branch.Rows
		t.branchDurations[branch.Branch] += branch.Duration
		t.branchStatements[branch.Branch]++
	}
}

// MergeInto adds the tally to the "reducer execution succeeded" sub-signals
// and sub-durations: per-branch rows, seconds and statement counts under the
// closed branch label set, plus the resolved ID, payload page, guard row, and truncated
// load counts. Labels appear only for statements the pass issued.
func (t SupplyChainImpactActiveEvidenceTally) MergeInto(signals, durations map[string]float64) {
	if t.loads == 0 {
		return
	}
	signals["active_evidence_loads"] = float64(t.loads)
	signals["active_evidence_resolved_fact_ids"] = float64(t.resolvedFactIDs)
	signals["active_evidence_payload_pages"] = float64(t.payloadPages)
	signals["active_evidence_guard_rows"] = float64(t.guardRows)
	signals["active_evidence_truncated_loads"] = float64(t.truncatedLoads)
	signals["active_evidence_files_folded"] = float64(t.filesFolded)
	signals["active_evidence_payload_bytes_folded"] = float64(t.payloadBytesFolded)
	signals["active_evidence_payload_bytes_retained"] = float64(t.payloadBytesRetained)
	for branch, rows := range t.branchRows {
		signals["active_evidence_branch_"+branch+"_rows"] = float64(rows)
		signals["active_evidence_branch_"+branch+"_statements"] = float64(t.branchStatements[branch])
		durations["active_evidence_branch_"+branch] = t.branchDurations[branch].Seconds()
	}
}

// SupplyChainImpactSubDurations executes supply-chain reducer logic in the evidence package.
func SupplyChainImpactSubDurations(t SupplyChainImpactTiming) map[string]float64 {
	return map[string]float64{
		"load_scope_facts":              t.LoadScopeFactsDuration.Seconds(),
		"load_repository_facts":         t.LoadRepositoryFactsDuration.Seconds(),
		"load_manifest_dependencies":    t.LoadManifestDependenciesDuration.Seconds(),
		"load_active_evidence":          t.LoadActiveEvidenceDuration.Seconds(),
		"load_os_package_advisory":      t.LoadOSPackageAdvisoryDuration.Seconds(),
		"load_scanner_analysis_scope":   t.LoadScannerAnalysisScopeDuration.Seconds(),
		"load_resolved_digest_evidence": t.LoadResolvedDigestEvidenceDuration.Seconds(),
		"load_ssm_host":                 t.LoadSSMHostDuration.Seconds(),
		"load_python_reachability":      t.LoadPythonReachabilityDuration.Seconds(),
		"load_jvm_reachability":         t.LoadJVMReachabilityDuration.Seconds(),
		"load_go_reachability":          t.loadGoReachabilityDuration.Seconds(),
		"load_authorized_targets":       t.LoadAuthorizedTargetsDuration.Seconds(),
		"security_alert_scoping":        t.SecurityAlertScopingDuration.Seconds(),
		"build_findings":                t.BuildFindingsDuration.Seconds(),
		"evaluate_suppressions":         t.EvaluateSuppressionsDuration.Seconds(),
		"write_findings":                t.WriteFindingsDuration.Seconds(),
		"emit_counters":                 t.EmitCountersDuration.Seconds(),
		"total":                         t.TotalDuration.Seconds(),
	}
}

// SupplyChainImpactDiagnosticSignals executes supply-chain reducer logic in the evidence package.
func SupplyChainImpactDiagnosticSignals(
	scopeFacts int,
	repositoryFacts int,
	manifestDependencyFacts int,
	activeEvidenceFacts int,
	osPackageAdvisoryFacts int,
	osPackageAdvisoryTargetsSkipped int,
	scannerAnalysisScopeFacts int,
	resolvedDigestEvidenceFacts int,
	ssmHostFacts int,
	ssmHostTargetsSkipped int,
	pythonReachabilityFacts int,
	jvmReachabilityFacts int,
	goReachabilityFacts int,
	postScopeFacts int,
	securityAlertScopingApplied bool,
	securityAlertScopedOutFacts int,
	findings int,
	activeEvidenceTruncated bool,
	writtenRows int,
) map[string]float64 {
	inputReady := scopeFacts+
		repositoryFacts+
		manifestDependencyFacts+
		activeEvidenceFacts+
		osPackageAdvisoryFacts+
		scannerAnalysisScopeFacts+
		resolvedDigestEvidenceFacts+
		ssmHostFacts+
		pythonReachabilityFacts+
		jvmReachabilityFacts+
		goReachabilityFacts > 0
	signals := reducercontract.MaterializationDiagnosticSignals(inputReady, writtenRows)
	signals["scope_facts"] = float64(scopeFacts)
	signals["repository_facts"] = float64(repositoryFacts)
	signals["manifest_dependency_facts"] = float64(manifestDependencyFacts)
	signals["active_evidence_facts"] = float64(activeEvidenceFacts)
	signals["os_package_advisory_facts"] = float64(osPackageAdvisoryFacts)
	signals["os_package_advisory_targets_skipped"] = float64(osPackageAdvisoryTargetsSkipped)
	signals["scanner_analysis_scope_facts"] = float64(scannerAnalysisScopeFacts)
	signals["resolved_digest_evidence_facts"] = float64(resolvedDigestEvidenceFacts)
	signals["ssm_host_facts"] = float64(ssmHostFacts)
	signals["ssm_host_targets_skipped"] = float64(ssmHostTargetsSkipped)
	signals["python_reachability_facts"] = float64(pythonReachabilityFacts)
	signals["jvm_reachability_facts"] = float64(jvmReachabilityFacts)
	signals["go_reachability_facts"] = float64(goReachabilityFacts)
	signals["post_scope_facts"] = float64(postScopeFacts)
	signals["security_alert_scoping_applied"] = writer.BoolSignal(securityAlertScopingApplied)
	signals["security_alert_scoped_out_facts"] = float64(securityAlertScopedOutFacts)
	signals["findings"] = float64(findings)
	signals["active_evidence_truncated"] = writer.BoolSignal(activeEvidenceTruncated)
	return signals
}

// AnchorProbe6702Digest defines a supply-chain domain constant in the evidence package.
const

// anchorProbe6702Digest is the pinned subject digest of the CVE-2026-00010
// OS-package finding the golden corpus asserts the repository anchor on.
// anchorProbe6702CVE selects the finding; anchorProbe6702Repository is the
// deploying repository the consensus winner must resolve to.

AnchorProbe6702Digest = "sha256:abcdef1234567890abcdef1234567890abcdef1234567890abcdef1234567890"

// AnchorProbe6702CVE defines a supply-chain domain constant in the evidence package.
const AnchorProbe6702CVE = "CVE-2026-00010"

// AnchorProbe6702Repository defines a supply-chain domain constant in the evidence package.
const AnchorProbe6702Repository = "repository:r_217415d9"

// AnchorProbe6702Class names the per-pass outcome the #6702 instrumented
// probe distinguishes. H1a/H1b are the two documented consumer-load residual
// windows from (#5709); H2 is
// writer variance (every identity row ambiguous). Healthy and the armed-but-
// silent case are recorded so a passing gate run is evidence too, not just
// reds.
type AnchorProbe6702Class string

// AnchorProbe6702NotApplicable defines a supply-chain domain constant in the evidence package.
const AnchorProbe6702NotApplicable AnchorProbe6702Class = "not_applicable"

// AnchorProbe6702Healthy defines a supply-chain domain constant in the evidence package.
const AnchorProbe6702Healthy AnchorProbe6702Class = "healthy"

// AnchorProbe6702H1bNoFloor defines a supply-chain domain constant in the evidence package.
const AnchorProbe6702H1bNoFloor AnchorProbe6702Class = "h1b_no_floor"

// AnchorProbe6702H1aBatchDisarm defines a supply-chain domain constant in the evidence package.
const AnchorProbe6702H1aBatchDisarm AnchorProbe6702Class = "h1a_batch_disarm"

// AnchorProbe6702H2AllTierC defines a supply-chain domain constant in the evidence package.
const AnchorProbe6702H2AllTierC AnchorProbe6702Class = "h2_all_tier_c"

// AnchorProbe6702EvidenceAbsent defines a supply-chain domain constant in the evidence package.
const AnchorProbe6702EvidenceAbsent AnchorProbe6702Class = "evidence_absent_armed"

// AnchorProbe6702WrongWinner defines a supply-chain domain constant in the evidence package.
const AnchorProbe6702WrongWinner AnchorProbe6702Class = "wrong_winner"

// AnchorProbe6702UnexpectedTier defines a supply-chain domain constant in the evidence package.
const AnchorProbe6702UnexpectedTier AnchorProbe6702Class = "unexpected_tier"

// AnchorProbe6702Result is the bounded per-pass capture for the pinned
// digest: identity row count by anchor tier, the consensus winner, and the
// finding's own anchor. It carries no envelopes, only counts and the small
// bounded strings the log line needs.
type AnchorProbe6702Result struct {
	DigestPresent     bool
	IdentityRows      int
	TierA             int
	TierB             int
	TierC             int
	WinnerFound       bool
	WinnerTier        int
	WinnerRepository  string
	FindingPresent    bool
	FindingRepository string
	findingDigest     string
}

// ProbeSupplyChainAnchor6702 captures the #6702 probe inputs for one pass.
// It is pure: no logging, no deferral decision, safe to call from tests and
// both production call sites (commit and deferral paths).
func ProbeSupplyChainAnchor6702(envelopes []facts.Envelope, findings []scfinding.SupplyChainImpactFinding) AnchorProbe6702Result {
	var result AnchorProbe6702Result
	result.WinnerTier = -1
	for _, envelope := range envelopes {
		if envelope.FactKind != reducercontract.ContainerImageIdentityFactKind {
			continue
		}
		row := advisory.SupplyChainImageIdentityFromEnvelope(envelope)
		if row.Digest != AnchorProbe6702Digest {
			continue
		}
		result.DigestPresent = true
		result.IdentityRows++
		switch advisory.SupplyChainImageIdentityAnchorTier(row) {
		case 0:
			result.TierA++
		case 1:
			result.TierB++
		default:
			result.TierC++
		}
	}
	// The consensus fold is skipped when no pinned-digest row is present:
	// ordinary generations then pay one kind-filter scan and no second
	// consensus pass (Handle already computes one while building findings).
	if result.DigestPresent {
		if winners := advisory.BestSupplyChainImageIdentitiesByDigest(envelopes); winners != nil {
			if winner, ok := winners[AnchorProbe6702Digest]; ok {
				result.WinnerFound = true
				result.WinnerTier = advisory.SupplyChainImageIdentityAnchorTier(winner)
				result.WinnerRepository = advisory.SingleSupplyChainImageSourceRepositoryID(winner)
			}
		}
	}
	for _, finding := range findings {
		if finding.CVEID != AnchorProbe6702CVE {
			continue
		}
		result.FindingPresent = true
		result.FindingRepository = finding.RepositoryID
		result.findingDigest = finding.SubjectDigest
		break
	}
	return result
}

// ClassifyAnchorProbe6702 maps one probe capture to its outcome class.
// floorArmed reports whether the #5709 floor could have deferred this pass
// (producer-reachable initial filter on a wired seam); batchProducerHits is
// the batch-wide cross-scope producer delta the floor decided on. The finding
// anchor decides when present; on the deferral path (no findings yet) the
// consensus winner stands in.
func ClassifyAnchorProbe6702(result AnchorProbe6702Result, floorArmed bool, batchProducerHits int) AnchorProbe6702Class {
	if !result.FindingPresent && !result.DigestPresent {
		return AnchorProbe6702NotApplicable
	}
	anchor := result.WinnerRepository
	if result.FindingPresent {
		anchor = result.FindingRepository
	}
	if anchor == AnchorProbe6702Repository {
		return AnchorProbe6702Healthy
	}
	if anchor != "" {
		return AnchorProbe6702WrongWinner
	}
	if result.IdentityRows == 0 {
		if !floorArmed {
			return AnchorProbe6702H1bNoFloor
		}
		if batchProducerHits > 0 {
			return AnchorProbe6702H1aBatchDisarm
		}
		return AnchorProbe6702EvidenceAbsent
	}
	if result.TierC == result.IdentityRows {
		return AnchorProbe6702H2AllTierC
	}
	return AnchorProbe6702UnexpectedTier
}

// CrossScopeProducerDelta6702 sums the per-producer cross-scope delta the
// #5709 floor decides on into the single batch-wide number the H1a
// discriminator needs: a committing pass with zero pinned-digest rows but a
// positive batch delta had its floor disarmed by another finding's evidence.
func CrossScopeProducerDelta6702(
	before map[reducercontract.Domain]int,
	envelopes []facts.Envelope,
) int {
	resolved := CountSupplyChainImpactCrossScopeProducerFacts(envelopes)
	delta := 0
	for producer, count := range resolved {
		delta += count - before[producer]
	}
	return delta
}

// EmitAnchorProbe6702 writes the bounded #6702 probe line when this pass
// touched the pinned digest or finding. It is a no-op when neither is
// present or the logger is nil, so ordinary generations pay one scan and no
// log volume. Keys are fixed low-cardinality strings; only repository IDs
// from the closed corpus set and the pinned digest appear as values.
func EmitAnchorProbe6702(
	ctx context.Context,
	logger *slog.Logger,
	intent reducercontract.Intent,
	floorArmed bool,
	batchProducerHits int,
	deferred bool,
	envelopes []facts.Envelope,
	findings []scfinding.SupplyChainImpactFinding,
) {
	if logger == nil {
		return
	}
	result := ProbeSupplyChainAnchor6702(envelopes, findings)
	if !result.FindingPresent && !result.DigestPresent {
		return
	}
	class := ClassifyAnchorProbe6702(result, floorArmed, batchProducerHits)
	logger.InfoContext(ctx, "supply_chain_anchor_probe_6702",
		log.Domain(string(intent.Domain)),
		log.ScopeID(intent.ScopeID),
		log.GenerationID(intent.GenerationID),
		slog.String("probe_class", string(class)),
		slog.String("digest", AnchorProbe6702Digest),
		slog.String("cve_id", AnchorProbe6702CVE),
		slog.Bool("floor_armed", floorArmed),
		slog.Int("batch_producer_hits", batchProducerHits),
		slog.Bool("deferred", deferred),
		slog.Int("identity_rows", result.IdentityRows),
		slog.Int("tier_a", result.TierA),
		slog.Int("tier_b", result.TierB),
		slog.Int("tier_c", result.TierC),
		slog.Bool("winner_found", result.WinnerFound),
		slog.Int("winner_tier", result.WinnerTier),
		slog.String("winner_repository", result.WinnerRepository),
		slog.Bool("finding_present", result.FindingPresent),
		slog.String("finding_repository", result.FindingRepository),
		slog.String("finding_digest", result.findingDigest),
	)
}
