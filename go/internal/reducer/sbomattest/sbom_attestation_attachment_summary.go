// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package sbomattest

import (
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
)

func sbomAttachmentStatuses() []SBOMAttachmentStatus {
	return []SBOMAttachmentStatus{
		SBOMAttachmentAttachedVerified,
		SBOMAttachmentAttachedUnverified,
		SBOMAttachmentAttachedParseOnly,
		SBOMAttachmentSubjectMismatch,
		SBOMAttachmentAmbiguousSubject,
		SBOMAttachmentUnknownSubject,
		SBOMAttachmentUnparseable,
	}
}

func sbomAttestationAttachmentCounts(
	decisions []SBOMAttestationAttachmentDecision,
) map[SBOMAttachmentStatus]int {
	counts := make(map[SBOMAttachmentStatus]int, len(sbomAttachmentStatuses()))
	for _, decision := range decisions {
		counts[decision.AttachmentStatus]++
	}
	return counts
}

func sbomAttestationAttachmentSummary(
	evaluated int,
	counts map[SBOMAttachmentStatus]int,
	canonicalWrites int,
) string {
	return fmt.Sprintf(
		"sbom attestation attachments evaluated=%d attached_verified=%d attached_unverified=%d attached_parse_only=%d subject_mismatch=%d ambiguous_subject=%d unknown_subject=%d unparseable=%d canonical_writes=%d",
		evaluated,
		counts[SBOMAttachmentAttachedVerified],
		counts[SBOMAttachmentAttachedUnverified],
		counts[SBOMAttachmentAttachedParseOnly],
		counts[SBOMAttachmentSubjectMismatch],
		counts[SBOMAttachmentAmbiguousSubject],
		counts[SBOMAttachmentUnknownSubject],
		counts[SBOMAttachmentUnparseable],
		canonicalWrites,
	)
}

func sbomAttestationAttachmentCanonicalWrites(
	decisions []SBOMAttestationAttachmentDecision,
) int {
	total := 0
	for _, decision := range decisions {
		total += decision.CanonicalWrites
	}
	return total
}

// sbomAttachmentResultSubSignals assembles the Handle result's sub-signals:
// the shared input_invalid counter plus the cross-scope SSM host skip count
// and truncation flag. Both host keys ride every pass the stage ran,
// including their zero values, so a clean pass reads ssm_host_targets_skipped=0
// and ssm_host_targets_truncated=0 while a cut read surfaces as 1 instead of
// failing its subjects closed as unknown_subject with no signal.
func sbomAttachmentResultSubSignals(inputInvalidCount, hostSkipped int, hostTruncated bool) map[string]float64 {
	subSignals := factdecode.InputInvalidSubSignals(inputInvalidCount)
	if subSignals == nil {
		subSignals = map[string]float64{}
	}
	subSignals["ssm_host_targets_skipped"] = float64(hostSkipped)
	if hostTruncated {
		subSignals["ssm_host_targets_truncated"] = 1
	} else {
		subSignals["ssm_host_targets_truncated"] = 0
	}
	return subSignals
}
