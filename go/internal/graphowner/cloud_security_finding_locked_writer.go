// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graphowner

import (
	"context"
	"fmt"
	"sort"

	secfinding "github.com/eshu-hq/eshu/go/internal/security/finding"
)

const (
	familyGuardDutyDetectorArchived = "guardduty_detector_archived"
	familyCloudSecurityFinding      = "cloud_security_finding"
)

type cloudSecurityFindingTarget interface {
	WriteCloudSecurityFindings(ctx context.Context, rows []secfinding.Row, scopeID, generationID string) error
	RetractSourceRecords(ctx context.Context, scopeIDs, accountIDs []string, sourceService, generationID string, activeUIDs []string) error
	ListScopeSourceServices(ctx context.Context, scopeIDs, accountIDs []string) ([]string, error)
	WriteVulnerabilityPostures(ctx context.Context, rows []secfinding.PostureRow, scopeID, generationID string) error
	RetractVulnerabilityPostures(ctx context.Context, scopeIDs []string, generationID string, activeUIDs []string) error
	WriteTrustedAdvisorChecks(ctx context.Context, rows []secfinding.TrustedAdvisorCheckRow, scopeID, generationID string) error
	RetractTrustedAdvisorChecks(ctx context.Context, scopeIDs []string, generationID string, activeUIDs []string) error
	WriteGuardDutyDetectorArchivedSummaries(ctx context.Context, rows []secfinding.DetectorArchivedSummary) error
}

// CloudSecurityFindingLockedWriter wraps cypherfinding.GraphWriter so
// WriteCloudSecurityFindings and WriteGuardDutyDetectorArchivedSummaries
// serialize under LockOnlyGate's advisory locks while forwarding all other
// finding, posture, and Trusted Advisor graph operations unchanged.
type CloudSecurityFindingLockedWriter struct {
	gate   *LockOnlyGate
	target cloudSecurityFindingTarget
}

// NewCloudSecurityFindingLockedWriter returns a locked wrapper around target.
func NewCloudSecurityFindingLockedWriter(gate *LockOnlyGate, target cloudSecurityFindingTarget) *CloudSecurityFindingLockedWriter {
	return &CloudSecurityFindingLockedWriter{gate: gate, target: target}
}

// WriteCloudSecurityFindings serializes the target's cross-source
// read-modify-write coalescing (#12853 A5) under LockOnlyGate. GraphWriter's
// mutex only serializes one process; two reducer pods writing the same
// finding from different feeds could each read the pre-merge node and lose
// the other's source_services entry. The lock key is the exact row UID:
// GraphWriter.coalesceWithExisting coalesces strictly by row.UID, which
// already canonicalizes region case via ComputeUID and preserves scope
// isolation for non-AWS findings, so keying on any wider or re-derived
// triple would drift from the real conflict unit. Rows are grouped by UID
// and UIDs sorted before locking; LockUIDs itself acquires in ascending
// order, so overlapping batches in opposite order cannot deadlock. A row
// with an empty UID yields an empty lock row and rowUIDs fails the chunk
// loud rather than writing it unlocked.
func (w *CloudSecurityFindingLockedWriter) WriteCloudSecurityFindings(ctx context.Context, rows []secfinding.Row, scopeID, generationID string) error {
	if len(rows) == 0 {
		return nil
	}
	byUID := make(map[string][]secfinding.Row, len(rows))
	for _, row := range rows {
		byUID[row.UID] = append(byUID[row.UID], row)
	}
	uids := make([]string, 0, len(byUID))
	for uid := range byUID {
		uids = append(uids, uid)
	}
	sort.Strings(uids)
	lockRows := make([]map[string]any, 0, len(uids))
	for _, uid := range uids {
		lockRows = append(lockRows, map[string]any{"uid": uid})
	}
	if err := w.gate.WriteLockedRows(ctx, familyCloudSecurityFinding, lockRows, func(ctx context.Context, chunk []map[string]any) error {
		chunkRows := make([]secfinding.Row, 0, len(chunk))
		for _, item := range chunk {
			uid, _ := item["uid"].(string)
			chunkRows = append(chunkRows, byUID[uid]...)
		}
		if err := w.target.WriteCloudSecurityFindings(ctx, chunkRows, scopeID, generationID); err != nil {
			return fmt.Errorf("write cloud security findings chunk: %w", err)
		}
		return nil
	}); err != nil {
		return fmt.Errorf("graphowner: write cloud security findings: %w", err)
	}
	return nil
}

// RetractSourceRecords forwards finding retractions unchanged.
func (w *CloudSecurityFindingLockedWriter) RetractSourceRecords(ctx context.Context, scopeIDs, accountIDs []string, sourceService, generationID string, activeUIDs []string) error {
	if err := w.target.RetractSourceRecords(ctx, scopeIDs, accountIDs, sourceService, generationID, activeUIDs); err != nil {
		return fmt.Errorf("graphowner: retract cloud security findings: %w", err)
	}
	return nil
}

// ListScopeSourceServices forwards scope source discovery unchanged.
func (w *CloudSecurityFindingLockedWriter) ListScopeSourceServices(ctx context.Context, scopeIDs, accountIDs []string) ([]string, error) {
	services, err := w.target.ListScopeSourceServices(ctx, scopeIDs, accountIDs)
	if err != nil {
		return nil, fmt.Errorf("graphowner: list scope source services: %w", err)
	}
	return services, nil
}

// WriteVulnerabilityPostures forwards vulnerability posture writes unchanged.
func (w *CloudSecurityFindingLockedWriter) WriteVulnerabilityPostures(ctx context.Context, rows []secfinding.PostureRow, scopeID, generationID string) error {
	if err := w.target.WriteVulnerabilityPostures(ctx, rows, scopeID, generationID); err != nil {
		return fmt.Errorf("graphowner: write vulnerability postures: %w", err)
	}
	return nil
}

// RetractVulnerabilityPostures forwards vulnerability posture retractions unchanged.
func (w *CloudSecurityFindingLockedWriter) RetractVulnerabilityPostures(ctx context.Context, scopeIDs []string, generationID string, activeUIDs []string) error {
	if err := w.target.RetractVulnerabilityPostures(ctx, scopeIDs, generationID, activeUIDs); err != nil {
		return fmt.Errorf("graphowner: retract vulnerability postures: %w", err)
	}
	return nil
}

// WriteTrustedAdvisorChecks forwards Trusted Advisor check writes unchanged.
func (w *CloudSecurityFindingLockedWriter) WriteTrustedAdvisorChecks(ctx context.Context, rows []secfinding.TrustedAdvisorCheckRow, scopeID, generationID string) error {
	if err := w.target.WriteTrustedAdvisorChecks(ctx, rows, scopeID, generationID); err != nil {
		return fmt.Errorf("graphowner: write trusted advisor checks: %w", err)
	}
	return nil
}

// RetractTrustedAdvisorChecks forwards Trusted Advisor check retractions unchanged.
func (w *CloudSecurityFindingLockedWriter) RetractTrustedAdvisorChecks(ctx context.Context, scopeIDs []string, generationID string, activeUIDs []string) error {
	if err := w.target.RetractTrustedAdvisorChecks(ctx, scopeIDs, generationID, activeUIDs); err != nil {
		return fmt.Errorf("graphowner: retract trusted advisor checks: %w", err)
	}
	return nil
}

// WriteGuardDutyDetectorArchivedSummaries serializes detector :CloudResource
// archived-count mutations under LockOnlyGate's per-uid advisory locks. When
// multiple rows share a UID in one batch, it deterministically selects the
// newest (fencing_token, observed_at, generation_id) summary before writing.
func (w *CloudSecurityFindingLockedWriter) WriteGuardDutyDetectorArchivedSummaries(ctx context.Context, rows []secfinding.DetectorArchivedSummary) error {
	deduped := secfinding.DeduplicateDetectorArchivedSummaries(rows)
	if len(deduped) == 0 {
		return nil
	}
	lockRows := make([]map[string]any, 0, len(deduped))
	byUID := make(map[string]secfinding.DetectorArchivedSummary, len(deduped))
	for _, row := range deduped {
		lockRows = append(lockRows, map[string]any{"uid": row.DetectorUID})
		byUID[row.DetectorUID] = row
	}
	return w.gate.WriteLockedRows(ctx, familyGuardDutyDetectorArchived, lockRows, func(ctx context.Context, chunk []map[string]any) error {
		chunkSummaries := make([]secfinding.DetectorArchivedSummary, 0, len(chunk))
		for _, item := range chunk {
			uid, _ := item["uid"].(string)
			if summary, ok := byUID[uid]; ok {
				chunkSummaries = append(chunkSummaries, summary)
			}
		}
		return w.target.WriteGuardDutyDetectorArchivedSummaries(ctx, chunkSummaries)
	})
}
