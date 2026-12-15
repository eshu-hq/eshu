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

// candidateLimit bounds one incident's candidate read. The exact tier needs
// at most one row per key; the derived tier only needs to know whether the
// pool holds one candidate or more, so a small bound is enough and keeps an
// ambiguous flood from widening the read.
const candidateLimit = 8

// GraphQueryRunner executes read-only graph queries for Index. It mirrors
// the finding reducer's local runner contract.
type GraphQueryRunner interface {
	Run(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error)
}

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
	add := func(rows []map[string]any) {
		for _, row := range rows {
			c := decodeCandidate(row)
			if c.FindingUID == "" {
				continue
			}
			if _, dup := seen[c.FindingUID]; dup {
				continue
			}
			seen[c.FindingUID] = struct{}{}
			out = append(out, c)
		}
	}
	if len(exactKeys) > 0 {
		rows, err := ix.Runner.Run(ctx, ExactCandidatesCypher, map[string]any{"keys": exactKeys, "limit": candidateLimit})
		if err != nil {
			return nil, fmt.Errorf("read exact finding candidates: %w", err)
		}
		add(rows)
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
		add(rows)
	}
	return out, nil
}

// decodeCandidate maps one graph row onto a FindingCandidate. Seen times
// arrive as RFC3339 strings; an unparseable value stays zero, which the
// matcher treats as outside the derived window.
func decodeCandidate(row map[string]any) bridge.FindingCandidate {
	return bridge.FindingCandidate{
		FindingUID:  stringValue(row["uid"]),
		FindingID:   stringValue(row["finding_id"]),
		FindingARN:  stringValue(row["finding_arn"]),
		AccountID:   stringValue(row["account_id"]),
		FindingType: stringValue(row["finding_type"]),
		ScopeID:     stringValue(row["scope_id"]),
		FirstSeenAt: parseTime(stringValue(row["first_seen_at"])),
		LastSeenAt:  parseTime(stringValue(row["last_seen_at"])),
		IsSample:    boolValue(row["is_sample"]),
	}
}

// stringValue reads a string cell, tolerating a missing or mistyped value.
func stringValue(v any) string {
	s, _ := v.(string)
	return s
}

// boolValue reads a bool cell, tolerating a missing or mistyped value.
func boolValue(v any) bool {
	b, _ := v.(bool)
	return b
}

// parseTime parses an RFC3339 timestamp; anything else stays zero.
func parseTime(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}
	}
	return t
}
