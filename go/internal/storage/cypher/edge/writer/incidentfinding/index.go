// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incidentfinding

import (
	"context"
	"fmt"
	"strings"
	"time"

	bridge "github.com/eshu-hq/eshu/go/internal/reducer/incidentfinding"
)

// candidateLimit bounds one derived-tier candidate read and sets the floor
// for exact-tier reads. The exact tier scales its LIMIT to at least
// len(exactKeys) so incidents grouping more than candidateLimit findings never
// silently drop exact matches; the derived tier only needs to know whether the
// pool holds one candidate or more, so a small bound keeps an ambiguous flood
// from widening the read.
const candidateLimit = 8

// GraphQueryRunner executes read-only graph queries for Index. It aliases
// the bridge package's runner contract.
type GraphQueryRunner = bridge.GraphQueryRunner

// Index reads committed :CloudSecurityFinding candidates for the bridge. It
// implements bridge.FindingIndex.
type Index struct {
	Runner GraphQueryRunner
}

// CandidatesForIncident returns the exact-key hits plus, when the incident
// carries derived keys, the bounded same-account, same-type pool near the
// incident time. Results are deduped by finding uid.
func (ix Index) CandidatesForIncident(ctx context.Context, inc bridge.IncidentEvidence, keys []string) ([]bridge.FindingCandidate, error) {
	if ix.Runner == nil {
		return nil, fmt.Errorf("incident finding index runner is required")
	}
	var exactKeys, derivedKeys []string
	for _, k := range keys {
		if strings.HasPrefix(k, "account_type:") {
			derivedKeys = append(derivedKeys, k)
		} else {
			exactKeys = append(exactKeys, k)
		}
	}
	seen := map[string]struct{}{}
	var out []bridge.FindingCandidate
	if len(exactKeys) > 0 {
		rows, err := ix.Runner.Run(ctx, ExactCandidatesCypher, map[string]any{"keys": exactKeys, "limit": max(candidateLimit, len(exactKeys))})
		if err != nil {
			return nil, fmt.Errorf("read exact finding candidates: %w", err)
		}
		out = appendIncidentFindingCandidates(out, seen, rows)
		if len(out) > 0 {
			return out, nil
		}
	}
	if inc.CreatedAt.IsZero() {
		return out, nil
	}
	for _, dk := range derivedKeys {
		rest, found := strings.CutPrefix(dk, "account_type:")
		account, findingType, cut := strings.Cut(rest, ":")
		if !found || !cut || account == "" || findingType == "" {
			continue
		}
		rows, err := ix.Runner.Run(ctx, DerivedCandidatesCypher, map[string]any{
			"account_id": account, "finding_type": findingType,
			"window_start": inc.CreatedAt.Add(-bridge.DerivedWindow).UTC().Format(time.RFC3339),
			"window_end":   inc.CreatedAt.Add(bridge.DerivedWindow).UTC().Format(time.RFC3339),
			"limit":        candidateLimit,
		})
		if err != nil {
			return nil, fmt.Errorf("read derived finding candidates: %w", err)
		}
		out = appendIncidentFindingCandidates(out, seen, rows)
	}
	return out, nil
}

func appendIncidentFindingCandidates(out []bridge.FindingCandidate, seen map[string]struct{}, rows []map[string]any) []bridge.FindingCandidate {
	for _, row := range rows {
		c := decodeIncidentFindingCandidate(row)
		if c.FindingUID == "" {
			continue
		}
		if _, dup := seen[c.FindingUID]; dup {
			continue
		}
		seen[c.FindingUID] = struct{}{}
		out = append(out, c)
	}
	return out
}

// decodeIncidentFindingCandidate maps one graph row onto a FindingCandidate. Seen times
// arrive as RFC3339 strings; an unparseable value stays zero, which the
// matcher treats as outside the derived window.
func decodeIncidentFindingCandidate(row map[string]any) bridge.FindingCandidate {
	return bridge.FindingCandidate{
		FindingUID:  incidentFindingStringValue(row["uid"]),
		FindingID:   incidentFindingStringValue(row["finding_id"]),
		FindingARN:  incidentFindingStringValue(row["finding_arn"]),
		AccountID:   incidentFindingStringValue(row["account_id"]),
		FindingType: incidentFindingStringValue(row["finding_type"]),
		ScopeID:     incidentFindingStringValue(row["scope_id"]),
		FirstSeenAt: parseIncidentFindingTime(incidentFindingStringValue(row["first_seen_at"])),
		LastSeenAt:  parseIncidentFindingTime(incidentFindingStringValue(row["last_seen_at"])),
		IsSample:    incidentFindingBoolValue(row["is_sample"]),
	}
}

// incidentFindingStringValue reads a string cell, tolerating a missing or mistyped value.
func incidentFindingStringValue(v any) string {
	s, _ := v.(string)
	return s
}

// incidentFindingBoolValue reads a bool cell, tolerating a missing or mistyped value.
func incidentFindingBoolValue(v any) bool {
	b, _ := v.(bool)
	return b
}

// parseIncidentFindingTime parses an RFC3339 timestamp; anything else stays zero.
func parseIncidentFindingTime(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}
	}
	return t
}
