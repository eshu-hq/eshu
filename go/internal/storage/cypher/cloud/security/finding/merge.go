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

// Contribution aliases one per-(scope_id, source_service) finding contribution.
type Contribution = secfinding.Contribution

// Row aliases the canonical CloudSecurityFinding graph projection row.
type Row = secfinding.Row

// ContributionKey builds the stable map key isolating each (scope_id, source_service).
func ContributionKey(scopeID, sourceService string) string {
	return secfinding.ContributionKey(scopeID, sourceService)
}

// SeverityRank maps closed severity_label values to descending sort priority.
func SeverityRank(label string) int {
	return secfinding.SeverityRank(label)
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
