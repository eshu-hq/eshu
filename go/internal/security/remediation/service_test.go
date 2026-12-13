// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package remediation

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/clock"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
)

type stubSnapshotReader struct {
	dates   []time.Time
	byDate  map[string][]cloudposture.SnapshotRow
	err     error
	dateErr error
}

func (s *stubSnapshotReader) ListByDate(_ context.Context, filter cloudposture.SnapshotFilter) ([]cloudposture.SnapshotRow, error) {
	if s.err != nil {
		return nil, s.err
	}
	rows := s.byDate[filter.SnapshotDate.UTC().Format("2006-01-02")]
	if filter.Offset >= len(rows) {
		return nil, nil
	}
	end := len(rows)
	if filter.Limit > 0 && filter.Offset+filter.Limit < end {
		end = filter.Offset + filter.Limit
	}
	return rows[filter.Offset:end], nil
}

func (s *stubSnapshotReader) ListDates(_ context.Context, _ []string, _ string, _ int) ([]time.Time, error) {
	if s.dateErr != nil {
		return nil, s.dateErr
	}
	return s.dates, nil
}

type stubPostureReader struct {
	rows []cloudposture.PostureRow
	err  error
}

func (s *stubPostureReader) List(_ context.Context, filter cloudposture.PostureFilter) ([]cloudposture.PostureRow, error) {
	if s.err != nil {
		return nil, s.err
	}
	var matched []cloudposture.PostureRow
	for _, r := range s.rows {
		if filter.AccountID != "" && r.AccountID != filter.AccountID {
			continue
		}
		matched = append(matched, r)
	}
	if filter.Offset >= len(matched) {
		return nil, nil
	}
	end := len(matched)
	if filter.Limit > 0 && filter.Offset+filter.Limit < end {
		end = filter.Offset + filter.Limit
	}
	return matched[filter.Offset:end], nil
}

type stubFindingReader struct {
	rows []cloudposture.FindingRow
	err  error
}

func (s *stubFindingReader) List(_ context.Context, filter cloudposture.FindingFilter) ([]cloudposture.FindingRow, error) {
	if s.err != nil {
		return nil, s.err
	}
	var matched []cloudposture.FindingRow
	for _, r := range s.rows {
		if filter.AccountID != "" && r.AccountID != filter.AccountID {
			continue
		}
		matched = append(matched, r)
	}
	if filter.Offset >= len(matched) {
		return nil, nil
	}
	end := len(matched)
	if filter.Limit > 0 && filter.Offset+filter.Limit < end {
		end = filter.Offset + filter.Limit
	}
	return matched[filter.Offset:end], nil
}

type stubAccountReader struct {
	mu          sync.Mutex
	rows        []cloudposture.AccountMetadataRow
	err         error
	lastFilters []cloudposture.AccountMetadataFilter
}

func (s *stubAccountReader) List(_ context.Context, filter cloudposture.AccountMetadataFilter) ([]cloudposture.AccountMetadataRow, error) {
	s.mu.Lock()
	s.lastFilters = append(s.lastFilters, filter)
	s.mu.Unlock()
	if s.err != nil {
		return nil, s.err
	}
	var matched []cloudposture.AccountMetadataRow
	for _, r := range s.rows {
		if filter.AccountID != "" && r.AccountID != filter.AccountID {
			continue
		}
		matched = append(matched, r)
	}
	if filter.Offset >= len(matched) {
		return nil, nil
	}
	end := len(matched)
	if filter.Limit > 0 && filter.Offset+filter.Limit < end {
		end = filter.Offset + filter.Limit
	}
	return matched[filter.Offset:end], nil
}

type stubWorkItemReader struct {
	items []WorkItem
	err   error
}

func (s *stubWorkItemReader) ListWorkItems(_ context.Context, filter WorkItemFilter) ([]WorkItem, error) {
	if s.err != nil {
		return nil, s.err
	}
	if filter.Offset >= len(s.items) {
		return nil, nil
	}
	return s.items[filter.Offset:], nil
}

type stubTrustedAdvisorReader struct {
	rows []cloudposture.TrustedAdvisorCheckRow
	err  error
}

func (s *stubTrustedAdvisorReader) ListChecks(_ context.Context, filter cloudposture.TrustedAdvisorCheckFilter) ([]cloudposture.TrustedAdvisorCheckRow, error) {
	if s.err != nil {
		return nil, s.err
	}
	var matched []cloudposture.TrustedAdvisorCheckRow
	for _, r := range s.rows {
		if filter.AccountID != "" && r.AccountID != filter.AccountID {
			continue
		}
		matched = append(matched, r)
	}
	if filter.Offset >= len(matched) {
		return nil, nil
	}
	end := len(matched)
	if filter.Limit > 0 && filter.Offset+filter.Limit < end {
		end = filter.Offset + filter.Limit
	}
	return matched[filter.Offset:end], nil
}

type stubRegressionReader struct {
	signals []AMIRegressionSignal
	err     error
}

func (s *stubRegressionReader) ListAMIRegressions(_ context.Context, filter RegressionFilter) ([]AMIRegressionSignal, error) {
	if s.err != nil {
		return nil, s.err
	}
	var matched []AMIRegressionSignal
	for _, r := range s.signals {
		if filter.AccountID != "" && r.AccountID != filter.AccountID {
			continue
		}
		matched = append(matched, r)
	}
	return matched, nil
}

func TestNewProgressServiceValidation(t *testing.T) {
	t.Parallel()

	_, err := NewProgressService(Config{})
	if !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig for empty config, got %v", err)
	}
	_, err = NewProgressService(Config{Snapshots: &stubSnapshotReader{}, Posture: &stubPostureReader{}})
	if !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig when Findings missing, got %v", err)
	}
}

func TestProgressServiceEvaluateEndToEndBoundsLogsAndRaceSafety(t *testing.T) {
	t.Parallel()

	day1 := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	fresh := now.Add(-1 * time.Hour)

	var logBuf bytes.Buffer
	var logMu sync.Mutex
	logger := slog.New(slog.NewJSONHandler(&syncWriter{mu: &logMu, w: &logBuf}, nil))

	svc, err := NewProgressService(Config{
		Snapshots: &stubSnapshotReader{
			dates: []time.Time{day1},
			byDate: map[string][]cloudposture.SnapshotRow{
				"2026-06-01": {
					baseSnap("123456789012", "us-east-1", "AWS_EC2_INSTANCE", "i-active0001", "CVE-2026-0001", "openssl", "fk-1", "CRITICAL", day1),
					baseSnap("123456789012", "us-east-1", "AWS_EC2_INSTANCE", "i-active0001", "CVE-2026-0002", "curl", "fk-2", "HIGH", day1),
					baseSnap("222222222222", "us-east-1", "AWS_EC2_INSTANCE", "i-lapsed0001", "CVE-2026-0003", "glibc", "fk-3", "CRITICAL", day1),
				},
			},
		},
		Posture: &stubPostureReader{
			rows: []cloudposture.PostureRow{
				activePosture("123456789012", "us-east-1", "AWS_EC2_INSTANCE", "i-active0001", "ACTIVE", false, fresh),
				activePosture("222222222222", "us-east-1", "AWS_EC2_INSTANCE", "i-lapsed0001", "INACTIVE", false, fresh),
			},
		},
		Findings: &stubFindingReader{},
		Accounts: &stubAccountReader{
			rows: []cloudposture.AccountMetadataRow{
				{AccountID: "123456789012", Alias: "app-prod-account", Environment: cloudposture.AccountEnvProd},
				{AccountID: "222222222222", Alias: "lapsed-account", Environment: cloudposture.AccountEnvNonProd},
			},
		},
		WorkItems: &stubWorkItemReader{
			items: []WorkItem{
				{WorkItemKey: "SEC-101", Title: "Patch app-prod-account", Status: "Done", Assignee: "alice", UpdatedAt: timePtr(fresh)},
				{WorkItemKey: "SEC-102", Title: "Patch lapsed-account", Status: "Done", Assignee: "bob", UpdatedAt: timePtr(fresh)},
			},
		},
		Regressions: &stubRegressionReader{},
		Clock:       clock.NewSimulated(now),
		Logger:      logger,
	})
	if err != nil {
		t.Fatalf("NewProgressService() error = %v", err)
	}

	// Run concurrently under -race and verify deterministic bounded slices.
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			report, evalErr := svc.Evaluate(context.Background(), ProgressRequest{
				ScopeIDs:   []string{"scope-1"},
				MaxDeltas:  2,
				MaxTickets: 1,
			})
			if evalErr != nil {
				errs <- evalErr
				return
			}
			if report.Totals.PatchedOnActiveCount != 2 || report.Totals.ClosedScanStoppedUnverifiedCount != 1 {
				errs <- errors.New("unexpected diff totals")
				return
			}
			if len(report.Deltas) != 2 || len(report.TicketVerdicts) != 1 || !report.Truncated {
				errs <- errors.New("expected bounded slices and Truncated=true")
				return
			}
			if !report.Truth.BaselineAvailable || !report.Truth.ScanLapseDetected || !report.Truth.WorkItemsEvaluated {
				errs <- errors.New("unexpected TruthMetadata")
				return
			}
		}()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Fatalf("concurrent Evaluate() error = %v", e)
	}

	logMu.Lock()
	logs := logBuf.String()
	logMu.Unlock()
	if !strings.Contains(logs, "remediation.progress.evaluated") {
		t.Fatalf("expected structured slog summary log, got %q", logs)
	}
}

func TestProgressServiceSectionAndByAccountBounds(t *testing.T) {
	t.Parallel()

	day1 := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	fresh := now.Add(-1 * time.Hour)

	svc, err := NewProgressService(Config{
		Snapshots: &stubSnapshotReader{
			dates: []time.Time{day1},
			byDate: map[string][]cloudposture.SnapshotRow{
				"2026-06-01": {
					baseSnap("111111111111", "us-east-1", "AWS_EC2_INSTANCE", "i-1", "CVE-2026-0001", "pkg", "fk-1", "CRITICAL", day1),
					baseSnap("222222222222", "us-east-1", "AWS_EC2_INSTANCE", "i-2", "CVE-2026-0002", "pkg", "fk-2", "HIGH", day1),
					baseSnap("333333333333", "us-east-1", "AWS_EC2_INSTANCE", "i-3", "CVE-2026-0003", "pkg", "fk-3", "MEDIUM", day1),
				},
			},
		},
		Posture: &stubPostureReader{
			rows: []cloudposture.PostureRow{
				activePosture("111111111111", "us-east-1", "AWS_EC2_INSTANCE", "i-1", "ACTIVE", false, fresh),
				activePosture("222222222222", "us-east-1", "AWS_EC2_INSTANCE", "i-2", "ACTIVE", false, fresh),
				activePosture("333333333333", "us-east-1", "AWS_EC2_INSTANCE", "i-3", "ACTIVE", false, fresh),
			},
		},
		Findings: &stubFindingReader{},
		WorkItems: &stubWorkItemReader{
			items: []WorkItem{
				{WorkItemKey: "SEC-1", Title: "Patch 111111111111", Status: "Done", Assignee: "a", UpdatedAt: timePtr(fresh)},
				{WorkItemKey: "SEC-2", Title: "Patch 222222222222", Status: "Done", Assignee: "b", UpdatedAt: timePtr(fresh)},
			},
		},
		Clock: clock.NewSimulated(now),
	})
	if err != nil {
		t.Fatalf("NewProgressService: %v", err)
	}

	rep, err := svc.Evaluate(context.Background(), ProgressRequest{
		MaxAccounts: 2,
		MaxDeltas:   10,
		MaxTickets:  10,
	})
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if len(rep.ByAccount) != 2 || rep.TotalByAccount != 3 || !rep.Truncated {
		t.Fatalf("by_account bounding failed: len=%d total=%d truncated=%v", len(rep.ByAccount), rep.TotalByAccount, rep.Truncated)
	}

	secRep, err := svc.Evaluate(context.Background(), ProgressRequest{
		Section:    "deltas",
		MaxDeltas:  2,
		MaxTickets: 10,
		Offset:     1,
	})
	if err != nil {
		t.Fatalf("Evaluate(section=deltas): %v", err)
	}
	if len(secRep.Deltas) != 2 || len(secRep.TicketVerdicts) != 0 || len(secRep.ByAccount) != 0 {
		t.Fatalf("section=deltas should slice only deltas: deltas=%d tickets=%d accounts=%d", len(secRep.Deltas), len(secRep.TicketVerdicts), len(secRep.ByAccount))
	}
}

func TestProgressServiceEvaluateErrorWrapping(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("db connection reset")
	svc, err := NewProgressService(Config{
		Snapshots: &stubSnapshotReader{err: sentinel},
		Posture:   &stubPostureReader{},
		Findings:  &stubFindingReader{},
	})
	if err != nil {
		t.Fatalf("NewProgressService() error = %v", err)
	}

	_, err = svc.Evaluate(context.Background(), ProgressRequest{
		BaselineDate: time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC),
	})
	if !errors.Is(err, ErrStoreRead) || !errors.Is(err, sentinel) {
		t.Fatalf("expected error wrapping ErrStoreRead and sentinel, got %v", err)
	}

	_, err = svc.Evaluate(context.Background(), ProgressRequest{
		BaselineDate: time.Date(2026, 6, 15, 0, 0, 0, 0, time.UTC),
		CurrentDate:  time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC),
	})
	if !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("expected ErrInvalidRequest when CurrentDate < BaselineDate, got %v", err)
	}

	_, err = svc.Evaluate(context.Background(), ProgressRequest{BaselineWindowDays: -5})
	if !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("expected ErrInvalidRequest when BaselineWindowDays < 0, got %v", err)
	}
}

func TestProgressServiceEvaluateNoBaselineSnapshotModeAndOptionalReaders(t *testing.T) {
	t.Parallel()

	day1 := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	day2 := time.Date(2026, 6, 8, 0, 0, 0, 0, time.UTC)

	// 1. No baseline dates available -> BaselineAvailable=false, live findings treated as newly_introduced
	noBaseSvc, err := NewProgressService(Config{
		Snapshots:      &stubSnapshotReader{},
		Posture:        &stubPostureReader{},
		Findings:       &stubFindingReader{rows: []cloudposture.FindingRow{activeFinding("123456789012", "us-east-1", "AWS_EC2_INSTANCE", "i-0a00000000000001", "CVE-2026-0001", "openssl", "fk-1", "HIGH", day2)}},
		TrustedAdvisor: &stubTrustedAdvisorReader{rows: []cloudposture.TrustedAdvisorCheckRow{{AccountID: "123456789012", CheckID: "ta-chk-1", Status: "OK"}}},
		Clock:          clock.NewSimulated(day2),
	})
	if err != nil {
		t.Fatalf("NewProgressService() error = %v", err)
	}
	rep, err := noBaseSvc.Evaluate(context.Background(), ProgressRequest{})
	if err != nil {
		t.Fatalf("Evaluate() error = %v", err)
	}
	if rep.Truth.BaselineAvailable || rep.Totals.NewlyIntroducedCount != 1 || !rep.Truth.TrustedAdvisorEvaluated {
		t.Fatalf("unexpected no-baseline report: totals=%+v truth=%+v", rep.Totals, rep.Truth)
	}

	// 2. Snapshot-vs-snapshot mode when CurrentDate is provided
	snapSvc, err := NewProgressService(Config{
		Snapshots: &stubSnapshotReader{
			byDate: map[string][]cloudposture.SnapshotRow{
				"2026-06-01": {baseSnap("123456789012", "us-east-1", "AWS_EC2_INSTANCE", "i-0a00000000000001", "CVE-2026-0001", "openssl", "fk-1", "CRITICAL", day1)},
				"2026-06-08": {{
					ScopeID: "scope-1", SnapshotDate: day2, Provider: "aws", SourceService: "inspector2",
					AccountID: "123456789012", Region: "us-east-1", ResourceType: "AWS_EC2_INSTANCE", ResourceID: "i-0a00000000000001",
					ScanStatus: "ACTIVE", ResourceActive: true, LastScannedAt: timePtr(day2.Add(2 * time.Hour)),
				}},
			},
		},
		Posture:  &stubPostureReader{},
		Findings: &stubFindingReader{},
		Clock:    clock.NewSimulated(day2.Add(6 * time.Hour)),
	})
	if err != nil {
		t.Fatalf("NewProgressService() error = %v", err)
	}
	snapRep, err := snapSvc.Evaluate(context.Background(), ProgressRequest{
		BaselineDate: day1,
		CurrentDate:  day2,
	})
	if err != nil {
		t.Fatalf("Evaluate(snapshot mode) error = %v", err)
	}
	if snapRep.Truth.CurrentMode != "snapshot" || snapRep.Totals.PatchedOnActiveCount != 1 || snapRep.CurrentDate == nil {
		t.Fatalf("unexpected snapshot-mode report: totals=%+v truth=%+v", snapRep.Totals, snapRep.Truth)
	}

	// 3. Optional reader error propagation wraps ErrStoreRead
	sentinel := errors.New("upstream timeout")
	for name, cfg := range map[string]Config{
		"posture":         {Snapshots: &stubSnapshotReader{}, Posture: &stubPostureReader{err: sentinel}, Findings: &stubFindingReader{}},
		"findings":        {Snapshots: &stubSnapshotReader{}, Posture: &stubPostureReader{}, Findings: &stubFindingReader{err: sentinel}},
		"accounts":        {Snapshots: &stubSnapshotReader{}, Posture: &stubPostureReader{}, Findings: &stubFindingReader{}, Accounts: &stubAccountReader{err: sentinel}},
		"trusted_advisor": {Snapshots: &stubSnapshotReader{}, Posture: &stubPostureReader{}, Findings: &stubFindingReader{}, TrustedAdvisor: &stubTrustedAdvisorReader{err: sentinel}},
		"work_items":      {Snapshots: &stubSnapshotReader{}, Posture: &stubPostureReader{}, Findings: &stubFindingReader{}, WorkItems: &stubWorkItemReader{err: sentinel}},
		"regressions":     {Snapshots: &stubSnapshotReader{}, Posture: &stubPostureReader{}, Findings: &stubFindingReader{}, Regressions: &stubRegressionReader{err: sentinel}},
	} {
		errSvc, err := NewProgressService(cfg)
		if err != nil {
			t.Fatalf("%s NewProgressService() error = %v", name, err)
		}
		if _, err := errSvc.Evaluate(context.Background(), ProgressRequest{}); !errors.Is(err, ErrStoreRead) || !errors.Is(err, sentinel) {
			t.Fatalf("%s Evaluate() error = %v, want ErrStoreRead wrapping sentinel", name, err)
		}
	}
}

type syncWriter struct {
	mu *sync.Mutex
	w  *bytes.Buffer
}

func (sw *syncWriter) Write(p []byte) (int, error) {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	return sw.w.Write(p)
}
