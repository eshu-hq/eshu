// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import secfinding "github.com/eshu-hq/eshu/go/internal/security/finding"

// ActionSummary aliases the canonical CloudSecurityFinding action summary type.
type ActionSummary = secfinding.ActionSummary

// ActorSummary aliases the canonical CloudSecurityFinding actor summary type.
type ActorSummary = secfinding.ActorSummary

// ResourceEdge aliases the canonical CloudSecurityFinding AFFECTS edge row type.
type ResourceEdge = secfinding.ResourceEdge

// ImageEdge aliases the canonical verified ContainerImage AFFECTS edge row type.
type ImageEdge = secfinding.ImageEdge

// Contribution aliases one per-(scope_id, source_service) finding contribution.
type Contribution = secfinding.Contribution

// Row aliases the canonical CloudSecurityFinding graph projection row.
type Row = secfinding.Row

// PostureRow aliases the canonical ResourceVulnerabilityPosture graph projection row.
type PostureRow = secfinding.PostureRow

// DetectorArchivedCount aliases one GuardDuty detector archived count pair.
type DetectorArchivedCount = secfinding.DetectorArchivedCount

// DetectorArchivedSummary aliases one GuardDuty detector archived summary update.
type DetectorArchivedSummary = secfinding.DetectorArchivedSummary

// TrustedAdvisorCheckRow aliases the canonical TrustedAdvisorCheck graph projection row.
type TrustedAdvisorCheckRow = secfinding.TrustedAdvisorCheckRow

// ContributionKey builds the stable map key isolating each (scope_id, source_service).
func ContributionKey(scopeID, sourceService string) string {
	return secfinding.ContributionKey(scopeID, sourceService)
}

// RowToContribution builds the canonical Contribution entry represented by row.
func RowToContribution(row Row) Contribution {
	return secfinding.RowToContribution(row)
}

// MergeContributions merges surviving source contributions deterministically.
func MergeContributions(uid string, existing, incoming map[string]Contribution) (Row, error) {
	return secfinding.MergeContributions(uid, existing, incoming)
}

// PreferredContributorForResource returns the highest-priority contributor asserting resourceUID.
func PreferredContributorForResource(contribs map[string]Contribution, resourceUID string) (Contribution, bool) {
	return secfinding.PreferredContributorForResource(contribs, resourceUID)
}

// PreferredContributorForImage returns the highest-priority contributor asserting imageDigest.
func PreferredContributorForImage(contribs map[string]Contribution, imageDigest, imageUID string) (Contribution, bool) {
	return secfinding.PreferredContributorForImage(contribs, imageDigest, imageUID)
}
