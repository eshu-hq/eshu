// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evidence"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/suppress"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/version"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/writer"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	factload "github.com/eshu-hq/eshu/go/internal/reducer/facts/load"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

func (h SupplyChainImpactHandler) evaluationNow() time.Time {
	if h.Now != nil {
		return h.Now().UTC()
	}
	return time.Now().UTC()
}

// loadActiveSupplyChainImpactFacts's bool return reports whether the
// underlying loader truncated the vulnerability.suppression tail of its own
// pagination for THIS round (#5466 round-7 review P1-B). Callers treat it as
// the suppression-tail signal and nothing more (#7154). The row cap never
// truncates core evidence: the production reader loads every matching
// non-suppression row before it counts the tail (see
// maxSupplyChainImpactActiveEvidenceRowsPerCall). Core evidence can still stop
// early on the retained-payload byte budget (#9781): the loader stops paging
// when budget.payloadBytesRemaining() is spent, and the budget then reports the
// pass partial through the evidence_budget cause rather than through this
// return.
func (h SupplyChainImpactHandler) loadActiveSupplyChainImpactFacts(
	ctx context.Context,
	filter evidence.SupplyChainImpactFactFilter,
	budget *evidence.SupplyChainImpactEvidenceBudget,
) ([]facts.Envelope, bool, error) {
	if filter.Empty() {
		return nil, false, nil
	}
	if statsLoader, ok := h.FactLoader.(evidence.ActiveSupplyChainImpactFactStatsLoader); ok {
		filter.PayloadBytesLimit = budget.PayloadBytesRemaining()
		envelopes, stats, err := statsLoader.ListActiveSupplyChainImpactFactsWithStats(ctx, filter)
		if err != nil {
			return nil, false, factload.ClassifyFactLoadError(err)
		}
		budget.RecordActiveEvidence(stats)
		return envelopes, stats.SuppressionTruncated, nil
	}
	loader, ok := h.FactLoader.(activeSupplyChainImpactFactLoader)
	if !ok {
		return nil, false, nil
	}
	envelopes, suppressionTail, err := loader.ListActiveSupplyChainImpactFacts(ctx, filter)
	if err != nil {
		return nil, false, factload.ClassifyFactLoadError(err)
	}
	return envelopes, suppressionTail, nil
}

const maxSupplyChainImpactActiveEvidenceLoads = 8

// supplyChainImpactFilterChunkSize is how many values of one disjunctive
// filter field (image digests, repository ids) a single active-evidence read
// carries. A filter matches a row when ANY of its values does, so splitting the
// values across reads and unioning the rows returns exactly what one read of
// all of them would; the chunk size only bounds the size of one SQL parameter
// array. It replaces the drop-past-256 cap those stages carried until #7154.
const supplyChainImpactFilterChunkSize = 256

// chunkSupplyChainImpactFilterValues splits values into consecutive chunks of
// at most size, preserving order. It returns no chunks for no values.
func chunkSupplyChainImpactFilterValues(values []string, size int) [][]string {
	var chunks [][]string
	for start := 0; start < len(values); start += size {
		chunks = append(chunks, values[start:min(start+size, len(values))])
	}
	return chunks
}

// loadSupplyChainImpactResolvedDigestEvidenceFacts re-runs the active-evidence
// reader (loadActiveSupplyChainImpactFacts) seeded with the image digests
// scannerAnalysisEnvelopes just resolved, so reducer_container_image_identity
// (and any other active-evidence kind the same digest branch of
// listActiveSupplyChainImpactFactsQuery matches) gets loaded for an
// os_package finding whose SubjectDigest only becomes known at the
// scanner-analysis-scope stage immediately above.
//
// This closes a phase-ordering gap (issue #5464): the ORIGINAL active-evidence
// stage (loadActiveSupplyChainImpactFactsUntilStable, called earlier in
// loadSupplyChainImpactEvidence) runs BEFORE any os_package's scanned digest
// exists, because that digest is only resolved by
// loadSupplyChainImpactScannerAnalysisScopeFacts — which itself must run
// AFTER loadSupplyChainImpactOSPackageAdvisoryFacts, since it keys its
// scan-scope lookup off the os_package envelopes that stage adds. So the
// digest could never reach the original active-evidence filter,
// reducer_container_image_identity for a pure OS-package finding was never
// loaded, finding.RepositoryID stayed empty, and every downstream
// repository-keyed join (matchingSupplyChainWorkloads/DeploymentLanes/Services
// in runtime.go) early-returned nil for that finding. This
// stage is purely ADDITIVE — it does not reorder or replace the earlier
// stage, which still resolves whatever digests, package IDs, or CVE IDs were
// already known at that point.
//
// This is a single pass over the digests, not a loop: unlike
// loadActiveSupplyChainImpactFactsUntilStable, a loaded
// reducer_container_image_identity fact contributes no filter value
// supplyChainImpactFilter derives back into SubjectDigests/PackageIDs/etc (its
// own case only feeds RepositoryIDs/ImageRefs from fields already known), so a
// second round would never discover anything new from it. The digests are read
// in chunks of supplyChainImpactFilterChunkSize; the first chunk carries the
// rest of the filter (image refs), later chunks carry digests only so the same
// refs are not read again (#7154).
//
// The bool return is the suppression-tail signal of the underlying reads.
func (h SupplyChainImpactHandler) loadSupplyChainImpactResolvedDigestEvidenceFacts(
	ctx context.Context,
	scannerAnalysisEnvelopes []facts.Envelope,
	budget *evidence.SupplyChainImpactEvidenceBudget,
) ([]facts.Envelope, bool, error) {
	filter := evidence.SupplyChainImpactFilter(scannerAnalysisEnvelopes)
	if len(filter.SubjectDigests) == 0 {
		return nil, false, nil
	}
	var loaded []facts.Envelope
	suppressionTail := false
	for i, digests := range chunkSupplyChainImpactFilterValues(filter.SubjectDigests, supplyChainImpactFilterChunkSize) {
		chunkFilter := evidence.SupplyChainImpactFactFilter{SubjectDigests: digests}
		if i == 0 {
			chunkFilter = filter
			chunkFilter.SubjectDigests = digests
		}
		chunk, chunkTail, err := h.loadActiveSupplyChainImpactFacts(ctx, chunkFilter, budget)
		if err != nil {
			return nil, false, err
		}
		suppressionTail = suppressionTail || chunkTail
		before := len(loaded)
		loaded = evidence.AppendUniqueSupplyChainImpactFacts(loaded, chunk...)
		if !budget.Charge(len(loaded) - before) {
			break
		}
	}
	return loaded, suppressionTail, nil
}

// loadSupplyChainImpactPeerIdentityFacts performs the additional
// active-evidence load by RepositoryIDs extracted from
// resolvedDigestEnvelopes, so the reconciliation loop in
// classifySupplyChainImpactPackage has peer identities (same source
// repository, different digest) to compare against. Without this stage,
// index.images contains only identities whose digest matches the scanner's
// digest — the reconciliation always finds no peer and is a silent no-op
// (issue #5468). A container_image_identity fact's filter contribution
// (supplyChainImpactFilter) feeds RepositoryIDs and ImageRefs — NOT
// SubjectDigests — so this pass cannot recurse. The repository ids are read in
// chunks of supplyChainImpactFilterChunkSize rather than dropped past a cap
// (#7154).
//
// The bool return is the suppression-tail signal of the underlying reads.
func (h SupplyChainImpactHandler) loadSupplyChainImpactPeerIdentityFacts(
	ctx context.Context,
	resolvedDigestEnvelopes []facts.Envelope,
	budget *evidence.SupplyChainImpactEvidenceBudget,
) ([]facts.Envelope, bool, error) {
	filter := evidence.SupplyChainImpactFilter(resolvedDigestEnvelopes)
	if len(filter.RepositoryIDs) == 0 {
		return nil, false, nil
	}
	var loaded []facts.Envelope
	suppressionTail := false
	for i, repositoryIDs := range chunkSupplyChainImpactFilterValues(filter.RepositoryIDs, supplyChainImpactFilterChunkSize) {
		// SubjectDigests stay cleared: they only name the scanner's digest, and
		// the whole point of this stage is to load identities for the SAME
		// repository with DIFFERENT digests.
		chunkFilter := evidence.SupplyChainImpactFactFilter{RepositoryIDs: repositoryIDs}
		if i == 0 {
			chunkFilter = filter
			chunkFilter.RepositoryIDs = repositoryIDs
			chunkFilter.SubjectDigests = nil
		}
		chunk, chunkTail, err := h.loadActiveSupplyChainImpactFacts(ctx, chunkFilter, budget)
		if err != nil {
			return nil, false, err
		}
		suppressionTail = suppressionTail || chunkTail
		before := len(loaded)
		loaded = evidence.AppendUniqueSupplyChainImpactFacts(loaded, chunk...)
		if !budget.Charge(len(loaded) - before) {
			break
		}
	}
	return loaded, suppressionTail, nil
}

// emitHandlePostWriteCounters emits the per-pass counters after the writer
// commit: findings, severity decisions, retractions, truncation, and
// headroom. Split out of Handle to keep that function under the package's
// function-length limit.
func (h SupplyChainImpactHandler) emitHandlePostWriteCounters(
	ctx context.Context,
	intent reducercontract.Intent,
	findings []scfinding.SupplyChainImpactFinding,
	counts map[scfinding.SupplyChainImpactStatus]int,
	suppressionCounts map[scfinding.SupplyChainSuppressionState]int,
	remediationCounts map[supplyChainRemediationKey]int,
	loaded evidence.SupplyChainImpactLoadedEvidence,
	retracted int,
) {
	h.emitCounters(ctx, findings, counts, suppressionCounts, remediationCounts)
	h.emitSeverityDecisions(ctx, findings)
	h.emitRetraction(ctx, intent, retracted)
	h.emitEvidenceTruncation(ctx, intent, loaded, len(findings))
	h.recordEvidenceHeadroom(intent, loaded)
}

func (h SupplyChainImpactHandler) emitCounters(
	ctx context.Context,
	findings []scfinding.SupplyChainImpactFinding,
	counts map[scfinding.SupplyChainImpactStatus]int,
	suppressionCounts map[scfinding.SupplyChainSuppressionState]int,
	remediationCounts map[supplyChainRemediationKey]int,
) {
	if h.Instruments == nil {
		return
	}
	for _, status := range scfinding.SupplyChainImpactStatuses() {
		if counts[status] == 0 {
			continue
		}
		h.Instruments.SupplyChainImpactFindings.Add(ctx, int64(counts[status]), metric.WithAttributes(
			telemetry.AttrDomain(string(reducercontract.DomainSupplyChainImpact)),
			telemetry.AttrOutcome(string(status)),
		))
	}
	if h.Instruments.SupplyChainSuppressionDecisions != nil {
		for _, state := range suppress.SupplyChainSuppressionStates() {
			if suppressionCounts[state] == 0 {
				continue
			}
			h.Instruments.SupplyChainSuppressionDecisions.Add(ctx, int64(suppressionCounts[state]), metric.WithAttributes(
				telemetry.AttrDomain(string(reducercontract.DomainSupplyChainImpact)),
				telemetry.AttrOutcome(string(state)),
			))
		}
	}
	if h.Instruments.SupplyChainRemediationDecisions != nil {
		for key, count := range remediationCounts {
			if count == 0 {
				continue
			}
			h.Instruments.SupplyChainRemediationDecisions.Add(ctx, int64(count), metric.WithAttributes(
				telemetry.AttrDomain(string(reducercontract.DomainSupplyChainImpact)),
				telemetry.AttrOutcome(key.confidence),
				telemetry.AttrReason(key.reason),
			))
		}
	}
	// How winning suppressions named their findings (#10409 D1): direct
	// cve/advisory naming vs advisory-group member (alias) naming.
	if h.Instruments.SupplyChainImpactSuppressionIdentityMatched != nil {
		for key, count := range suppress.SupplyChainSuppressionMatchedCounts(findings) {
			h.Instruments.SupplyChainImpactSuppressionIdentityMatched.Add(ctx, int64(count), metric.WithAttributes(
				telemetry.AttrDomain(string(reducercontract.DomainSupplyChainImpact)),
				attribute.String("matched_field", key.Field),
				attribute.String("matched_via", key.Via),
			))
		}
	}
}

// supplyChainRemediationKey bounds the remediation counter cardinality to
// the closed product of (confidence, reason) labels.
type supplyChainRemediationKey struct {
	confidence string
	reason     string
}

func supplyChainRemediationCounts(findings []scfinding.SupplyChainImpactFinding) map[supplyChainRemediationKey]int {
	out := make(map[supplyChainRemediationKey]int)
	for _, finding := range findings {
		confidence := strings.TrimSpace(finding.Remediation.Confidence)
		reason := strings.TrimSpace(finding.Remediation.Reason)
		if confidence == "" && reason == "" {
			continue
		}
		if confidence == "" {
			confidence = version.SupplyChainRemediationConfidenceUnknown
		}
		out[supplyChainRemediationKey{confidence: confidence, reason: reason}]++
	}
	return out
}

// emitRetraction records the superseded findings one pass tombstoned (#6831):
// the eshu_dp_supply_chain_impact_findings_retracted_total counter plus one
// structured log line naming the (scope, generation), so an operator can see
// which finding sets are being rewritten without querying fact_records.
// Nothing is emitted for a pass that retracted nothing. A pass with partial
// evidence never retracts, so it is visible through the existing
// active_evidence_truncated evidence-summary marker and sub-signal instead.
func (h SupplyChainImpactHandler) emitRetraction(
	ctx context.Context,
	intent reducercontract.Intent,
	retracted int,
) {
	if retracted == 0 {
		return
	}
	if h.Instruments != nil && h.Instruments.SupplyChainImpactFindingsRetracted != nil {
		h.Instruments.SupplyChainImpactFindingsRetracted.Add(ctx, int64(retracted), metric.WithAttributes(
			telemetry.AttrDomain(string(reducercontract.DomainSupplyChainImpact)),
		))
	}
	if h.Logger != nil {
		h.Logger.InfoContext(ctx, "supply chain impact superseded findings retracted",
			slog.String("domain", string(reducercontract.DomainSupplyChainImpact)),
			slog.String("scope_id", intent.ScopeID),
			slog.String("generation_id", intent.GenerationID),
			slog.String("intent_id", intent.IntentID),
			slog.Int("findings_retracted", retracted),
		)
	}
}

// emitEvidenceTruncation records a pass whose bounded evidence load stopped
// short for a cause that can hide a live finding (#7154): the
// eshu_dp_supply_chain_impact_evidence_truncated_total counter per cause plus
// one WARN line naming the scope and generation, so an operator can find the
// scope that keeps its stale findings. Nothing is emitted for a complete pass
// or for a suppression-tail-only truncation, which does not stop retraction.
func (h SupplyChainImpactHandler) emitEvidenceTruncation(
	ctx context.Context,
	intent reducercontract.Intent,
	loaded evidence.SupplyChainImpactLoadedEvidence,
	findings int,
) {
	causes := loaded.Truncation.Causes()
	if len(causes) == 0 {
		return
	}
	for _, cause := range causes {
		if h.Instruments != nil && h.Instruments.SupplyChainImpactEvidenceTruncated != nil {
			h.Instruments.SupplyChainImpactEvidenceTruncated.Add(ctx, 1, metric.WithAttributes(
				telemetry.AttrDomain(string(reducercontract.DomainSupplyChainImpact)),
				telemetry.AttrReason(cause),
			))
		}
		if h.Logger != nil {
			h.Logger.WarnContext(ctx, "supply chain impact evidence truncated; findings not retracted",
				slog.String("domain", string(reducercontract.DomainSupplyChainImpact)),
				slog.String("scope_id", intent.ScopeID),
				slog.String("generation_id", intent.GenerationID),
				slog.String("intent_id", intent.IntentID),
				slog.String("cause", cause),
				slog.Int("evidence_envelopes", loaded.LoadedEnvelopeCount()),
				slog.Int("expansion_envelopes", loaded.ExpansionEnvelopes),
				// An evidence_budget cause is spent by envelopes or by bytes: compare
				// each charge with its limit to tell which (#9781).
				slog.Int("budget_envelopes", loaded.BudgetEnvelopes),
				slog.Int("budget_envelopes_limit", h.evidenceBudgetLimit()),
				slog.Int64("budget_payload_bytes", loaded.BudgetPayloadBytes),
				slog.Int64("budget_payload_bytes_limit", h.evidencePayloadBytesLimit()),
				slog.Int("findings", findings),
			)
		}
		// The frontier line follows the WARN line it explains (#11156).
		if cause == evidence.SupplyChainImpactTruncationRounds {
			h.emitRoundsCutFrontier(ctx, intent, loaded)
		}
	}
}

// emitWriteSuperseded records a pass the writer rejected because a fresher pass
// was already admitted for the same (scope, generation) (#7142): the
// eshu_dp_supply_chain_impact_write_superseded_total counter plus one WARN line
// naming the scope, generation and token. The pass returns the retryable
// superseded error and the queue re-runs it with a fresher token, so a steady
// rate under continuous ingest is normal churn; a scope that stays superseded
// points at two workers repeatedly overtaking each other, or at a sequence that
// lags the admitted watermark (a restore or manual reset). Any other error is
// ignored here.
func (h SupplyChainImpactHandler) emitWriteSuperseded(
	ctx context.Context,
	intent reducercontract.Intent,
	fencingToken int64,
	err error,
) {
	var superseded writer.SupplyChainImpactWriteSupersededError
	if !errors.As(err, &superseded) {
		return
	}
	if h.Instruments != nil && h.Instruments.SupplyChainImpactWriteSuperseded != nil {
		h.Instruments.SupplyChainImpactWriteSuperseded.Add(ctx, 1, metric.WithAttributes(
			telemetry.AttrDomain(string(reducercontract.DomainSupplyChainImpact)),
		))
	}
	if h.Logger != nil {
		h.Logger.WarnContext(ctx, "supply chain impact write superseded",
			slog.String("domain", string(reducercontract.DomainSupplyChainImpact)),
			slog.String("scope_id", intent.ScopeID),
			slog.String("generation_id", intent.GenerationID),
			slog.String("intent_id", intent.IntentID),
			slog.Int64(telemetry.LogKeyFencingToken, fencingToken),
		)
	}
}
