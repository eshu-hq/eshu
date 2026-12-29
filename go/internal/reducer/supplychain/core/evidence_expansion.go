// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"fmt"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evidence"
)

// supplyChainImpactExpansionCounts is how many envelopes each expansion stage
// added to one pass's evidence, for the pass's diagnostic sub-signals.
type supplyChainImpactExpansionCounts struct {
	osPackageAdvisory        int
	osPackageAdvisorySkipped int
	scannerAnalysisScope     int
	resolvedDigest           int
	ssmHost                  int
	ssmHostSkipped           int
}

// loadSupplyChainImpactExpansionEvidence runs the four expansion stages after
// the until-stable active-evidence load, in dependency order: OS-package
// advisory targets, the scanner-analysis fact of each scan scope those name,
// the container identities of the digests those resolve, and the peer
// identities of the repositories those cover. Each stage feeds the next.
//
// Every stage is an expansion stage. Once the per-intent evidence budget is
// spent the remaining ones are skipped and the pass is partial (#7154); a
// bounded suppression tail is recorded on truncation without stopping anything.
// timing receives the per-stage durations the handler reports.
func (h SupplyChainImpactHandler) loadSupplyChainImpactExpansionEvidence(
	ctx context.Context,
	envelopes []facts.Envelope,
	budget *evidence.SupplyChainImpactEvidenceBudget,
	truncation *evidence.SupplyChainImpactTruncation,
	timing *evidence.SupplyChainImpactTiming,
) ([]facts.Envelope, supplyChainImpactExpansionCounts, error) {
	var counts supplyChainImpactExpansionCounts

	osPackageStart := len(envelopes)
	phaseStarted := time.Now()
	if !budget.Exhausted() {
		loaded, skipped, err := h.loadSupplyChainImpactOSPackageAdvisoryFacts(ctx, envelopes, budget)
		if err != nil {
			timing.LoadOSPackageAdvisoryDuration = time.Since(phaseStarted)
			return nil, counts, fmt.Errorf("load supply chain impact os package advisory facts: %w", err)
		}
		counts.osPackageAdvisorySkipped = skipped
		envelopes = evidence.AppendUniqueSupplyChainImpactFacts(envelopes, loaded...)
	}
	timing.LoadOSPackageAdvisoryDuration = time.Since(phaseStarted)
	counts.osPackageAdvisory = len(envelopes) - osPackageStart

	scannerStart := len(envelopes)
	var scannerEnvelopes []facts.Envelope
	phaseStarted = time.Now()
	if !budget.Exhausted() {
		var err error
		scannerEnvelopes, err = h.loadSupplyChainImpactScannerAnalysisScopeFacts(ctx, envelopes, budget)
		if err != nil {
			timing.LoadScannerAnalysisScopeDuration = time.Since(phaseStarted)
			return nil, counts, fmt.Errorf("load supply chain impact scanner analysis scope facts: %w", err)
		}
		envelopes = evidence.AppendUniqueSupplyChainImpactFacts(envelopes, scannerEnvelopes...)
	}
	timing.LoadScannerAnalysisScopeDuration = time.Since(phaseStarted)
	counts.scannerAnalysisScope = len(envelopes) - scannerStart

	resolvedStart := len(envelopes)
	var resolvedEnvelopes []facts.Envelope
	phaseStarted = time.Now()
	if !budget.Exhausted() {
		var (
			tail bool
			err  error
		)
		resolvedEnvelopes, tail, err = h.loadSupplyChainImpactResolvedDigestEvidenceFacts(ctx, scannerEnvelopes, budget)
		if err != nil {
			timing.LoadResolvedDigestEvidenceDuration = time.Since(phaseStarted)
			return nil, counts, fmt.Errorf("load supply chain impact resolved digest evidence facts: %w", err)
		}
		envelopes = evidence.AppendUniqueSupplyChainImpactFacts(envelopes, resolvedEnvelopes...)
		truncation.SuppressionTail = truncation.SuppressionTail || tail
	}
	timing.LoadResolvedDigestEvidenceDuration = time.Since(phaseStarted)
	counts.resolvedDigest = len(envelopes) - resolvedStart

	ssmHostStart := len(envelopes)
	phaseStarted = time.Now()
	if !budget.Exhausted() {
		ssmEnvelopes, ssmSkipped, ssmTruncated, err := h.loadSupplyChainImpactSSMHostFactsWithStats(ctx, envelopes, budget)
		if err != nil {
			timing.LoadSSMHostDuration = time.Since(phaseStarted)
			return nil, counts, fmt.Errorf("load supply chain impact SSM host facts: %w", err)
		}
		envelopes = evidence.AppendUniqueSupplyChainImpactFacts(envelopes, ssmEnvelopes...)
		counts.ssmHostSkipped = ssmSkipped
		truncation.Budget = truncation.Budget || ssmTruncated
	}
	timing.LoadSSMHostDuration = time.Since(phaseStarted)
	counts.ssmHost = len(envelopes) - ssmHostStart

	if !budget.Exhausted() {
		peers, tail, err := h.loadSupplyChainImpactPeerIdentityFacts(ctx, resolvedEnvelopes, budget)
		if err != nil {
			return nil, counts, fmt.Errorf("load supply chain impact peer identity facts: %w", err)
		}
		envelopes = evidence.AppendUniqueSupplyChainImpactFacts(envelopes, peers...)
		truncation.SuppressionTail = truncation.SuppressionTail || tail
	}
	truncation.Budget = truncation.Budget || budget.Exhausted()
	return envelopes, counts, nil
}
