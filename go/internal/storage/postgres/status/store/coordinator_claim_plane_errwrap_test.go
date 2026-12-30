// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"

	workflowv1 "github.com/eshu-hq/eshu-sdk/workflowv1"

	"github.com/eshu-hq/eshu/go/internal/status/collector"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

type scriptedErrRows struct {
	nextOnce bool
	scanned  bool
	scanErr  error
	iterErr  error
}

func (r *scriptedErrRows) Next() bool {
	if r.nextOnce && !r.scanned {
		r.scanned = true
		return true
	}
	return false
}

func (r *scriptedErrRows) Scan(_ ...any) error { return r.scanErr }
func (r *scriptedErrRows) Err() error          { return r.iterErr }
func (r *scriptedErrRows) Close() error        { return nil }

type scriptedErrQueryer struct {
	steps []func() (db.Rows, error)
}

func (q *scriptedErrQueryer) QueryContext(_ context.Context, _ string, _ ...any) (db.Rows, error) {
	step := q.steps[0]
	q.steps = q.steps[1:]
	return step()
}

func TestClaimPlaneSnapshotSourceNilGuards(t *testing.T) {
	t.Parallel()
	var nilSource *claimPlaneSnapshotSource
	if _, err := nilSource.get(context.Background()); err == nil {
		t.Fatal("nil source get() = nil error, want required-client error")
	}
	emptySource := &claimPlaneSnapshotSource{}
	if _, err := emptySource.get(context.Background()); err == nil {
		t.Fatal("nil client get() = nil error, want required-client error")
	}
}

func TestClaimPlaneCollectorInstancesSortAndMalformedLog(t *testing.T) {
	logs := logging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler {
		return slog.NewTextHandler(w, &slog.HandlerOptions{Level: slog.LevelDebug})
	})

	// Clean instances emit no malformed-scan_interval debug log and sort by (CollectorKind, InstanceID).
	sorted := claimPlaneCollectorInstances(context.Background(), []workflowv1.CollectorInstance{
		{InstanceID: "jira-1", CollectorKind: "jira", Configuration: `{"scan_interval":"5m"}`},
		{InstanceID: "git-2", CollectorKind: "git", Configuration: `{"scan_interval":"5m"}`},
		{InstanceID: "git-1", CollectorKind: "git", Configuration: `{"scan_interval":"5m"}`},
	})
	if len(sorted) != 3 ||
		sorted[0].CollectorKind != "git" || sorted[0].InstanceID != "git-1" ||
		sorted[1].CollectorKind != "git" || sorted[1].InstanceID != "git-2" ||
		sorted[2].CollectorKind != "jira" || sorted[2].InstanceID != "jira-1" {
		t.Fatalf("sorted instances = %+v, want [git/git-1 git/git-2 jira/jira-1]", sorted)
	}
	if strings.Contains(logs.String(), "malformed_scan_interval_instances") {
		t.Fatalf("unexpected malformed debug log for valid instances: %s", logs.String())
	}

	// Malformed scan_interval emits the debug log naming the instance.
	claimPlaneCollectorInstances(context.Background(), []workflowv1.CollectorInstance{
		{InstanceID: "git-bad", CollectorKind: "git", Configuration: `{"scan_interval":"not-a-duration"}`},
	})
	if !strings.Contains(logs.String(), "malformed_scan_interval_instances=1") || !strings.Contains(logs.String(), "git-bad") {
		t.Fatalf("expected malformed debug log for git-bad, got %q", logs.String())
	}
}

func TestMergeGenerationDeadLettersWrapsErrors(t *testing.T) {
	t.Parallel()
	sentinel := errors.New("sentinel db error")
	okEmpty := func() (db.Rows, error) { return &scriptedErrRows{}, nil }

	cases := []struct {
		name  string
		steps []func() (db.Rows, error)
	}{
		{
			name:  "counts query error",
			steps: []func() (db.Rows, error){func() (db.Rows, error) { return nil, sentinel }},
		},
		{
			name:  "counts scan error",
			steps: []func() (db.Rows, error){func() (db.Rows, error) { return &scriptedErrRows{nextOnce: true, scanErr: sentinel}, nil }},
		},
		{
			name:  "counts rows err",
			steps: []func() (db.Rows, error){func() (db.Rows, error) { return &scriptedErrRows{iterErr: sentinel}, nil }},
		},
		{
			name:  "classes query error",
			steps: []func() (db.Rows, error){okEmpty, func() (db.Rows, error) { return nil, sentinel }},
		},
		{
			name:  "classes scan error",
			steps: []func() (db.Rows, error){okEmpty, func() (db.Rows, error) { return &scriptedErrRows{nextOnce: true, scanErr: sentinel}, nil }},
		},
		{
			name:  "classes rows err",
			steps: []func() (db.Rows, error){okEmpty, func() (db.Rows, error) { return &scriptedErrRows{iterErr: sentinel}, nil }},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var rows []collector.BackpressureSnapshot
			err := mergeGenerationDeadLetters(context.Background(), &scriptedErrQueryer{steps: tc.steps}, &rows, map[string]int{})
			if !errors.Is(err, sentinel) {
				t.Fatalf("mergeGenerationDeadLetters() err = %v, want errors.Is(_, sentinel)", err)
			}
		})
	}
}
