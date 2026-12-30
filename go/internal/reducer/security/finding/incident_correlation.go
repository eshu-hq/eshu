// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"context"
	"fmt"
	"time"

	bridge "github.com/eshu-hq/eshu/go/internal/reducer/incident/finding"
	secfinding "github.com/eshu-hq/eshu/go/internal/security/finding"
)

// IncidentCorrelation re-resolves
// (:Incident)-[:TRIGGERED_BY_FINDING]->(:CloudSecurityFinding) for the
// incidents that name one of the findings just written (#12857).
// *bridge.Projector (reducer/incidentfinding) implements it.
type IncidentCorrelation interface {
	ReconcileFindings(ctx context.Context, findings []bridge.FindingCandidate) error
}

// reconcileIncidentCorrelation converts the written rows to bridge
// candidates and re-projects their incidents. Only GuardDuty and Security
// Hub rows can page through PagerDuty today, so other sources are skipped
// before any lookup runs.
func (h Handler) reconcileIncidentCorrelation(ctx context.Context, rows []secfinding.Row, scopeID string) error {
	if h.IncidentCorrelation == nil {
		return nil
	}
	var candidates []bridge.FindingCandidate
	for _, row := range rows {
		if row.SourceService != "guardduty" && row.SourceService != "securityhub" {
			continue
		}
		candidates = append(candidates, bridge.FindingCandidate{
			FindingUID:  row.UID,
			FindingID:   row.FindingID,
			FindingARN:  derefString(row.FindingARN),
			AccountID:   row.AccountID,
			FindingType: row.FindingType,
			ScopeID:     scopeID,
			FirstSeenAt: parseFindingTime(derefString(row.FirstSeenAt)),
			LastSeenAt:  parseFindingTime(derefString(row.LastSeenAt)),
		})
	}
	if len(candidates) == 0 {
		return nil
	}
	if err := h.IncidentCorrelation.ReconcileFindings(ctx, candidates); err != nil {
		return fmt.Errorf("reconcile finding incident correlation: %w", err)
	}
	return nil
}

// derefString reads an optional string field.
func derefString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// parseFindingTime parses an RFC3339 finding timestamp; anything else
// stays zero, which the derived matcher treats as outside the window.
func parseFindingTime(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}
	}
	return t
}
