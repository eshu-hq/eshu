// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import "github.com/eshu-hq/eshu/go/internal/securityfinding"

// ActionSummary aliases the canonical CloudSecurityFinding action summary type.
type ActionSummary = securityfinding.ActionSummary

// ActorSummary aliases the canonical CloudSecurityFinding actor summary type.
type ActorSummary = securityfinding.ActorSummary

// ResourceEdge aliases the canonical CloudSecurityFinding AFFECTS edge row type.
type ResourceEdge = securityfinding.ResourceEdge

// Contribution aliases one per-(scope_id, source_service) finding contribution.
type Contribution = securityfinding.Contribution

// Row aliases the canonical CloudSecurityFinding graph projection row.
type Row = securityfinding.Row

// ContributionKey builds the stable map key isolating each (scope_id, source_service).
func ContributionKey(scopeID, sourceService string) string {
	return securityfinding.ContributionKey(scopeID, sourceService)
}

// SeverityRank maps closed severity_label values to descending sort priority.
func SeverityRank(label string) int {
	return securityfinding.SeverityRank(label)
}

// RowToContribution builds the canonical Contribution entry represented by row.
func RowToContribution(row Row) Contribution {
	return securityfinding.RowToContribution(row)
}

// MergeContributions merges surviving source contributions deterministically.
func MergeContributions(uid string, existing, incoming map[string]Contribution) (Row, error) {
	return securityfinding.MergeContributions(uid, existing, incoming)
}
