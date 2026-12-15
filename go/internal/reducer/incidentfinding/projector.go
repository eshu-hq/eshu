// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incidentfinding

import (
	"context"
	"crypto/rand"
	"fmt"
	"log/slog"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// releaseCleanupTimeout bounds the best-effort claim release on error paths.
const releaseCleanupTimeout = 5 * time.Second

// Projector writes TRIGGERED_BY_FINDING from both arrival orders using the
// TRACKED_BY claim/fence protocol: claim each Incident under a fresh token,
// read candidates only after the claim returns, rebuild each incident's
// full set, and write it under the same claim. A later claim supersedes an
// in-flight write, whose merge and retract then touch nothing, so the last
// claim to read its evidence wins and no edge is lost or resurrected.
type Projector struct {
	Keys        KeyStore
	Findings    FindingIndex
	Writer      Writer
	Instruments *telemetry.Instruments
}

// ReconcileIncidents is the incident-side caller: it replaces the scope
// generation's side-table keys, then projects every incident's full edge
// set against the committed findings. It runs after the incident graph
// phase, so the Incident anchors exist.
func (p *Projector) ReconcileIncidents(ctx context.Context, scopeID, generationID string, incidents []IncidentEvidence) error {
	if p.Keys != nil {
		var rows []KeyRow
		for _, inc := range incidents {
			for _, key := range ExtractKeys(inc) {
				rows = append(rows, KeyRow{FindingKey: key, Incident: inc})
			}
		}
		if err := p.Keys.ReplaceIncidentKeys(ctx, scopeID, generationID, rows); err != nil {
			return fmt.Errorf("replace incident finding keys: %w", err)
		}
	}
	return p.project(ctx, incidents)
}

// ReconcileFindings is the finding-side caller: after the finding nodes
// land, it looks the candidate incidents up in the side table by the
// findings' keys and re-projects each one's full edge set. A finding that
// arrives after its incident therefore still links.
func (p *Projector) ReconcileFindings(ctx context.Context, findings []FindingCandidate) error {
	if p.Keys == nil || len(findings) == 0 {
		return nil
	}
	seen := map[string]struct{}{}
	var keys []string
	for _, f := range findings {
		for _, k := range FindingKeys(f) {
			if _, dup := seen[k]; dup {
				continue
			}
			seen[k] = struct{}{}
			keys = append(keys, k)
		}
	}
	incidents, err := p.Keys.IncidentsForFindingKeys(ctx, keys)
	if err != nil {
		return fmt.Errorf("lookup incidents for finding keys: %w", err)
	}
	return p.project(ctx, incidents)
}

// project claims the incidents, re-reads candidates under the claim, and
// writes each full set. Empty sets are written too, so a re-match that no
// longer links retracts the stale edge.
func (p *Projector) project(ctx context.Context, incidents []IncidentEvidence) error {
	if len(incidents) == 0 {
		return nil
	}
	if p.Writer == nil || p.Findings == nil {
		return fmt.Errorf("incident finding projector requires a writer and a finding index")
	}
	claimSets := make([]IncidentSet, len(incidents))
	for i, inc := range incidents {
		claimSets[i] = IncidentSet{IncidentUID: inc.IncidentUID, ScopeID: inc.ScopeID, GenerationID: inc.GenerationID}
	}
	claim := rand.Text()
	claimed, err := p.Writer.ClaimIncidentFinding(ctx, claimSets, claim)
	if err != nil {
		p.release(ctx, claimSets, claim)
		p.record(ctx, telemetry.SupplyChainGraphOutcomeFailed, 1)
		return fmt.Errorf("claim incident finding bridge: %w", err)
	}
	var fenceRejected int64
	if claimed.Counted {
		if notClaimed := int64(len(incidents) - claimed.Claimed); notClaimed > 0 {
			fenceRejected += notClaimed
		}
		if claimed.Claimed == 0 {
			p.record(ctx, telemetry.SupplyChainGraphOutcomeFenceRejected, fenceRejected)
			stampSpan(ctx, 0, 0, 0, 0, fenceRejected)
			slog.WarnContext(ctx, "incident security finding bridge claim rejected by stale fence",
				slog.String("family", Family),
				slog.String("fence_rejection_reason", "stale_fence"),
				slog.Int("incidents", len(incidents)),
				slog.Int64("fence_rejected", fenceRejected),
			)
			return nil
		}
	}
	sets := make([]IncidentSet, len(incidents))
	var exact, derived, ambiguous, unlinked int64
	for i, inc := range incidents {
		candidates, err := p.Findings.CandidatesForIncident(ctx, inc, ExtractKeys(inc))
		if err != nil {
			p.release(ctx, claimSets, claim)
			return fmt.Errorf("load finding candidates for incident %s: %w", inc.IncidentUID, err)
		}
		edges, amb := Match(inc, candidates)
		sets[i] = IncidentSet{IncidentUID: inc.IncidentUID, ScopeID: inc.ScopeID, GenerationID: inc.GenerationID, Edges: edges}
		switch {
		case amb:
			ambiguous++
		case len(edges) == 0:
			unlinked++
		default:
			for _, e := range edges {
				if e.SourceConfidence == ConfidenceDerived {
					derived++
				} else {
					exact++
				}
			}
		}
	}
	written, err := p.Writer.WriteIncidentFinding(ctx, sets, claim)
	if err != nil {
		p.release(ctx, claimSets, claim)
		p.record(ctx, telemetry.SupplyChainGraphOutcomeFailed, 1)
		return fmt.Errorf("write incident finding bridge: %w", err)
	}
	if claimed.Counted && written.Counted {
		if superseded := int64(claimed.Claimed - written.Released); superseded > 0 {
			fenceRejected += superseded
		}
	}
	var recordedExact, recordedDerived, recordedAmbiguous, recordedUnlinked int64
	if !written.Counted || written.Released > 0 {
		recordedExact, recordedDerived, recordedAmbiguous, recordedUnlinked = exact, derived, ambiguous, unlinked
		p.record(ctx, telemetry.GraphBridgeOutcomeExact, recordedExact)
		p.record(ctx, telemetry.GraphBridgeOutcomeDerived, recordedDerived)
		p.record(ctx, telemetry.SupplyChainGraphOutcomeAmbiguousSkipped, recordedAmbiguous)
		p.record(ctx, telemetry.GraphBridgeOutcomeUnlinked, recordedUnlinked)
	}
	if fenceRejected > 0 {
		p.record(ctx, telemetry.SupplyChainGraphOutcomeFenceRejected, fenceRejected)
		slog.WarnContext(ctx, "incident security finding bridge write rejected by stale fence",
			slog.String("family", Family),
			slog.String("fence_rejection_reason", "stale_fence"),
			slog.Int("incidents", len(incidents)),
			slog.Int64("fence_rejected", fenceRejected),
		)
	}
	stampSpan(ctx, recordedExact, recordedDerived, recordedAmbiguous, recordedUnlinked, fenceRejected)
	slog.InfoContext(ctx, "incident security finding bridge projected",
		slog.String("family", Family),
		slog.Int("incidents", len(incidents)),
		slog.Int64("exact", recordedExact), slog.Int64("derived", recordedDerived),
		slog.Int64("ambiguous_skipped", recordedAmbiguous), slog.Int64("unlinked", recordedUnlinked),
		slog.Int64("fence_rejected", fenceRejected),
	)
	return nil
}

// stampSpan records bounded outcome counts on the caller's span when active.
func stampSpan(ctx context.Context, exact, derived, ambiguous, unlinked, fenceRejected int64) {
	span := trace.SpanFromContext(ctx)
	if !span.IsRecording() {
		return
	}
	span.SetAttributes(
		attribute.Int64("incident_security_finding.exact", exact),
		attribute.Int64("incident_security_finding.derived", derived),
		attribute.Int64("incident_security_finding.ambiguous_skipped", ambiguous),
		attribute.Int64("incident_security_finding.unlinked", unlinked),
		attribute.Int64("incident_security_finding.fence_rejected", fenceRejected),
	)
}

// release clears claim on error paths. The release Cypher checks the stored
// token, so a newer claim is never cleared.
func (p *Projector) release(ctx context.Context, sets []IncidentSet, claim string) {
	releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), releaseCleanupTimeout)
	defer cancel()
	if err := p.Writer.ReleaseIncidentFinding(releaseCtx, sets, claim); err != nil {
		slog.WarnContext(ctx, "best-effort release of incident finding claim failed",
			slog.String("family", Family), slog.Any("error", err))
	}
}

// record adds count to the bridge counter under this family. Zero counts
// stay off the series, matching RecordGraphBridgeWrites.
func (p *Projector) record(ctx context.Context, outcome string, count int64) {
	if p.Instruments == nil {
		return
	}
	p.Instruments.RecordGraphBridgeWrites(ctx, Family, outcome, count)
}
