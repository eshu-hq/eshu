// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graphowner

import (
	"context"
	"reflect"
	"testing"

	secfinding "github.com/eshu-hq/eshu/go/internal/security/finding"
)

type stubCloudSecurityFindingTarget struct {
	order         *[]string
	archivedCalls [][]secfinding.DetectorArchivedSummary
}

func (s *stubCloudSecurityFindingTarget) WriteCloudSecurityFindings(_ context.Context, _ []secfinding.Row, _, _ string) error {
	return nil
}

func (s *stubCloudSecurityFindingTarget) RetractSourceRecords(_ context.Context, _, _ []string, _, _ string, _ []string) error {
	return nil
}

func (s *stubCloudSecurityFindingTarget) ListScopeSourceServices(_ context.Context, _, _ []string) ([]string, error) {
	return []string{"guardduty"}, nil
}

func (s *stubCloudSecurityFindingTarget) WriteVulnerabilityPostures(_ context.Context, _ []secfinding.PostureRow, _, _ string) error {
	return nil
}

func (s *stubCloudSecurityFindingTarget) RetractVulnerabilityPostures(_ context.Context, _ []string, _ string, _ []string) error {
	return nil
}

func (s *stubCloudSecurityFindingTarget) WriteTrustedAdvisorChecks(_ context.Context, _ []secfinding.TrustedAdvisorCheckRow, _, _ string) error {
	return nil
}

func (s *stubCloudSecurityFindingTarget) RetractTrustedAdvisorChecks(_ context.Context, _ []string, _ string, _ []string) error {
	return nil
}

func (s *stubCloudSecurityFindingTarget) WriteGuardDutyDetectorArchivedSummaries(_ context.Context, rows []secfinding.DetectorArchivedSummary) error {
	if s.order != nil {
		*s.order = append(*s.order, "write")
	}
	s.archivedCalls = append(s.archivedCalls, rows)
	return nil
}

func TestCloudSecurityFindingLockedWriterSerializesDetectorArchivedWrites(t *testing.T) {
	t.Parallel()

	beginner := &fakeChunkBeginner{}
	store := &fakeLockOnlyStore{}
	var order []string
	gate := &LockOnlyGate{
		database: beginner,
		store:    &orderRecordingLockOnlyStore{inner: store, order: &order},
	}
	target := &stubCloudSecurityFindingTarget{order: &order}
	writer := NewCloudSecurityFindingLockedWriter(gate, target)

	detUID := "aws:123456789012:us-east-1:aws_guardduty_detector:det-1"
	if err := writer.WriteGuardDutyDetectorArchivedSummaries(context.Background(), []secfinding.DetectorArchivedSummary{
		{DetectorUID: detUID, GenerationID: "gen-1", ArchivedFindingCount: 4},
	}); err != nil {
		t.Fatalf("WriteGuardDutyDetectorArchivedSummaries() error = %v", err)
	}
	if !reflect.DeepEqual(order, []string{"lock", "write"}) {
		t.Fatalf("order = %v, want [lock write]", order)
	}
	if len(store.calls) != 1 || !reflect.DeepEqual(store.calls[0], []string{detUID}) {
		t.Fatalf("locked uids = %v, want [[%s]]", store.calls, detUID)
	}
	if len(target.archivedCalls) != 1 || len(target.archivedCalls[0]) != 1 || target.archivedCalls[0][0].ArchivedFindingCount != 4 {
		t.Fatalf("archivedCalls = %+v, want 1 call with count=4", target.archivedCalls)
	}
}
