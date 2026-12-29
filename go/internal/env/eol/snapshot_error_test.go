// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package eol

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func TestSnapshotCacheLoadFailureSurfacesReasonAndLogsOnce(t *testing.T) {
	t.Parallel()

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelError}))
	loadCalls := 0
	sentinelErr := errors.New("corrupt embedded snapshot fixture")
	cache := &snapshotCache{
		load: func() (Snapshot, error) {
			loadCalls++
			return Snapshot{}, sentinelErr
		},
		logger: logger,
	}

	first := cache.get()
	second := cache.get()

	if loadCalls != 1 {
		t.Fatalf("loader calls = %d, want 1", loadCalls)
	}
	if !errors.Is(first.Err(), sentinelErr) || !errors.Is(second.Err(), sentinelErr) {
		t.Fatalf("Snapshot.Err() = (%v, %v), want %v", first.Err(), second.Err(), sentinelErr)
	}

	logOutput := logBuf.String()
	if count := strings.Count(logOutput, "embedded eol snapshot failed to load"); count != 1 {
		t.Fatalf("logged %d error records, want 1; log=%s", count, logOutput)
	}
	if !strings.Contains(logOutput, sentinelErr.Error()) {
		t.Fatalf("error log %q does not contain cause %q", logOutput, sentinelErr.Error())
	}

	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	answers := []struct {
		name string
		ans  Answer
	}{
		{name: "Resolve_runtime", ans: Resolve(first, "nodejs", 20, 0, false, now)},
		{name: "Resolve_java", ans: Resolve(first, "java", 17, 0, false, now)},
		{name: "ResolveVersion", ans: ResolveVersion(first, "tomcat", "8.5.99", now)},
		{name: "resolveFramework", ans: resolveFrameworkWithSnapshot(first, "tomcat", "8.5.99", now)},
		{name: "resolveMavenCoordinate", ans: resolveMavenCoordinateWithSnapshot(first, "org.apache.tomcat", "tomcat-catalina", "8.5.99", now)},
		{name: "resolveProduct", ans: resolveProductWithSnapshot(first, "corretto", "corretto", "17", now)},
	}
	for _, tc := range answers {
		if tc.ans.Status != StatusUnknown {
			t.Errorf("%s status = %q, want %q", tc.name, tc.ans.Status, StatusUnknown)
		}
		if tc.ans.MaintenanceStatus != MaintenanceUnknown {
			t.Errorf("%s maintenance_status = %q, want %q", tc.name, tc.ans.MaintenanceStatus, MaintenanceUnknown)
		}
		if !tc.ans.Stale {
			t.Errorf("%s stale = false, want true", tc.name)
		}
		if !strings.Contains(tc.ans.Reason, "embedded eol snapshot unavailable:") || !strings.Contains(tc.ans.Reason, sentinelErr.Error()) {
			t.Errorf("%s reason = %q, want embedded eol snapshot unavailable + cause", tc.name, tc.ans.Reason)
		}
	}
}

func TestDefaultSnapshotUsesSharedCache(t *testing.T) {
	t.Parallel()

	first := defaultSnapshot()
	second := DefaultSnapshot()

	if first.Err() != nil || second.Err() != nil {
		t.Fatalf("defaultSnapshot()/DefaultSnapshot() errors = (%v, %v), want nil", first.Err(), second.Err())
	}
	if first.Date == "" || first.Date != second.Date {
		t.Fatalf("snapshot dates = (%q, %q), want non-empty matching date", first.Date, second.Date)
	}
	if len(first.Products) == 0 || first.catalog == nil {
		t.Fatalf("defaultSnapshot() returned empty products=%d or nil catalog=%v", len(first.Products), first.catalog == nil)
	}
	if defaultSnapshotCache.val.Date != first.Date {
		t.Fatalf("defaultSnapshotCache.val.Date = %q, want %q", defaultSnapshotCache.val.Date, first.Date)
	}

	nilLoggerErr := errors.New("nil logger fallback sentinel")
	nilLoggerCache := &snapshotCache{
		load: func() (Snapshot, error) {
			return Snapshot{}, nilLoggerErr
		},
	}
	if gotErr := nilLoggerCache.get().Err(); !errors.Is(gotErr, nilLoggerErr) {
		t.Fatalf("nil-logger cache Err() = %v, want %v", gotErr, nilLoggerErr)
	}
}
