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
// when the stage dropped malformed rows. A zero skip count stays absent so
// a clean pass reads the same as before the stage existed.
func sbomAttachmentResultSubSignals(inputInvalidCount, hostSkipped int) map[string]float64 {
	subSignals := factdecode.InputInvalidSubSignals(inputInvalidCount)
	if hostSkipped > 0 {
		if subSignals == nil {
			subSignals = map[string]float64{}
		}
		subSignals["ssm_host_targets_skipped"] = float64(hostSkipped)
	}
	return subSignals
}
