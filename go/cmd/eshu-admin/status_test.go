// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	statuspkg "github.com/eshu-hq/eshu/go/internal/status"
	"github.com/eshu-hq/eshu/go/internal/status/generation"
	"github.com/eshu-hq/eshu/go/internal/status/shared"
	statusstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/status/store"
)

func TestRenderStatusOutputsTextFromSharedStatusReport(t *testing.T) {
	t.Parallel()

	stdout := &bytes.Buffer{}
	reader := &fakeStatusReader{
		snapshot: statuspkg.RawSnapshot{
			AsOf: time.Date(2026, 4, 12, 16, 0, 0, 0, time.UTC),
			ScopeActivity: statuspkg.ScopeActivitySnapshot{
				Active:  4,
				Changed: 2,
			},
			GenerationCounts: []shared.NamedCount{
				{Name: "active", Count: 1},
				{Name: "completed", Count: 2},
				{Name: "superseded", Count: 1},
			},
			GenerationTransitions: []generation.TransitionSnapshot{
				{
					ScopeID:       "scope-1",
					GenerationID:  "generation-b",
					Status:        "active",
					TriggerKind:   "snapshot",
					ObservedAt:    time.Date(2026, 4, 12, 15, 45, 0, 0, time.UTC),
					ActivatedAt:   time.Date(2026, 4, 12, 15, 46, 0, 0, time.UTC),
					FreshnessHint: "fresh snapshot",
				},
			},
			Queue: statuspkg.QueueSnapshot{
				Outstanding:          2,
				InFlight:             1,
				OldestOutstandingAge: 45 * time.Second,
			},
		},
	}

	err := renderStatus(
		context.Background(),
		"text",
		stdout,
		reader,
		func() time.Time {
			return time.Date(2026, 4, 12, 12, 0, 0, 0, time.FixedZone("EDT", -4*60*60))
		},
	)
	if err != nil {
		t.Fatalf("renderStatus() error = %v, want nil", err)
	}
	if !reader.asOf.Equal(time.Date(2026, 4, 12, 16, 0, 0, 0, time.UTC)) {
		t.Fatalf("renderStatus() reader asOf = %v, want UTC timestamp", reader.asOf)
	}
	if got := stdout.String(); !strings.Contains(got, "Health: progressing") {
		t.Fatalf("renderStatus() stdout = %q, want health summary", got)
	}
	if got := stdout.String(); !strings.Contains(got, "Scope activity: active=4 changed=2") {
		t.Fatalf("renderStatus() stdout = %q, want scope activity summary", got)
	}
	if got := stdout.String(); !strings.Contains(got, "Scope activity: active=4 changed=2 unchanged=2") {
		t.Fatalf("renderStatus() stdout = %q, want unchanged scope summary", got)
	}
	if got := stdout.String(); !strings.Contains(got, "Generation history: active=1 pending=0 completed=2 superseded=1 failed=0 other=0") {
		t.Fatalf("renderStatus() stdout = %q, want generation history summary", got)
	}
	if got := stdout.String(); !strings.Contains(got, "Generation transitions:") {
		t.Fatalf("renderStatus() stdout = %q, want generation transitions summary", got)
	}
	if got := stdout.String(); !strings.Contains(got, "Flow:") {
		t.Fatalf("renderStatus() stdout = %q, want flow summary", got)
	}
}

func TestRenderStatusOutputsJSONFromSharedStatusReport(t *testing.T) {
	t.Parallel()

	stdout := &bytes.Buffer{}
	reader := &fakeStatusReader{
		snapshot: statuspkg.RawSnapshot{
			AsOf: time.Date(2026, 4, 12, 16, 0, 0, 0, time.UTC),
			ScopeActivity: statuspkg.ScopeActivitySnapshot{
				Active:  4,
				Changed: 1,
			},
			GenerationCounts: []shared.NamedCount{
				{Name: "active", Count: 2},
				{Name: "pending", Count: 1},
				{Name: "completed", Count: 3},
				{Name: "superseded", Count: 1},
				{Name: "failed", Count: 1},
			},
			GenerationTransitions: []generation.TransitionSnapshot{
				{
					ScopeID:                   "scope-2",
					GenerationID:              "generation-c",
					Status:                    "superseded",
					TriggerKind:               "snapshot",
					ObservedAt:                time.Date(2026, 4, 12, 15, 30, 0, 0, time.UTC),
					SupersededAt:              time.Date(2026, 4, 12, 15, 40, 0, 0, time.UTC),
					CurrentActiveGenerationID: "generation-d",
				},
			},
		},
	}

	err := renderStatus(
		context.Background(),
		"json",
		stdout,
		reader,
		func() time.Time {
			return time.Date(2026, 4, 12, 16, 0, 0, 0, time.UTC)
		},
	)
	if err != nil {
		t.Fatalf("renderStatus() error = %v, want nil", err)
	}
	if got := stdout.String(); !strings.Contains(got, "\"health\"") {
		t.Fatalf("renderStatus() stdout = %q, want json payload", got)
	}
	if got := stdout.String(); !strings.Contains(got, "\"scope_activity\"") {
		t.Fatalf("renderStatus() stdout = %q, want scope activity payload", got)
	}
	if got := stdout.String(); !strings.Contains(got, "\"generation_history\"") {
		t.Fatalf("renderStatus() stdout = %q, want generation history payload", got)
	}
	if got := stdout.String(); !strings.Contains(got, "\"generation_transitions\"") {
		t.Fatalf("renderStatus() stdout = %q, want generation transitions payload", got)
	}
	if got := stdout.String(); !strings.Contains(got, "\"flow\"") {
		t.Fatalf("renderStatus() stdout = %q, want flow payload", got)
	}
}

func TestRenderStatusRejectsUnsupportedFormat(t *testing.T) {
	t.Parallel()

	err := renderStatus(
		context.Background(),
		"yaml",
		&bytes.Buffer{},
		&fakeStatusReader{},
		func() time.Time {
			return time.Date(2026, 4, 12, 16, 0, 0, 0, time.UTC)
		},
	)
	if err == nil || !strings.Contains(err.Error(), "unsupported format \"yaml\"") {
		t.Fatalf("renderStatus() error = %v, want unsupported format error", err)
	}
}

func TestRenderStatusPropagatesReaderErrors(t *testing.T) {
	t.Parallel()

	stdout := &bytes.Buffer{}
	wantErr := errors.New("boom")

	err := renderStatus(
		context.Background(),
		"text",
		stdout,
		&fakeStatusReader{err: wantErr},
		func() time.Time {
			return time.Date(2026, 4, 12, 16, 0, 0, 0, time.UTC)
		},
	)
	if !errors.Is(err, wantErr) {
		t.Fatalf("renderStatus() error = %v, want wrapped %v", err, wantErr)
	}
}

func TestRunStatusReturnsPostgresConfigErrorWhenDSNMissing(t *testing.T) {
	t.Parallel()

	err := runStatus(
		context.Background(),
		"text",
		&bytes.Buffer{},
		func(string) string { return "" },
	)
	if err == nil {
		t.Fatal("runStatus() error = nil, want non-nil")
	}
}

func TestNewAdminStatusStoreValidatesClaimPlaneEnv(t *testing.T) {
	t.Parallel()

	if st := newAdminStatusStore(statusstore.SQLQueryer{}, func(string) string { return "" }); st.StartupError() != nil {
		t.Fatalf("unset StartupError = %v, want nil", st.StartupError())
	}
	if st := newAdminStatusStore(statusstore.SQLQueryer{}, func(key string) string {
		if key == "ESHU_WORKFLOW_CLAIM_PLANE_URL" {
			return "http://claim-plane.internal:8080"
		}
		return ""
	}); st.StartupError() != nil {
		t.Fatalf("valid url StartupError = %v, want nil", st.StartupError())
	}
	bad := newAdminStatusStore(statusstore.SQLQueryer{}, func(key string) string {
		if key == "ESHU_WORKFLOW_CLAIM_PLANE_URL" {
			return "ftp://claim-plane.internal"
		}
		return ""
	})
	if err := bad.StartupError(); err == nil || !strings.Contains(err.Error(), "ESHU_WORKFLOW_CLAIM_PLANE_URL") {
		t.Fatalf("invalid url StartupError = %v, want error naming ESHU_WORKFLOW_CLAIM_PLANE_URL", err)
	}
}

func TestNewStatusCmdDefaultsToTextFormat(t *testing.T) {
	t.Parallel()

	cmd := newStatusCmd()
	if got, want := cmd.Name(), "status"; got != want {
		t.Fatalf("newStatusCmd().Name() = %q, want %q", got, want)
	}
	format, err := cmd.Flags().GetString("format")
	if err != nil {
		t.Fatalf("GetString(format) error = %v, want nil", err)
	}
	if got, want := format, "text"; got != want {
		t.Fatalf("format flag default = %q, want %q", got, want)
	}
}

type fakeStatusReader struct {
	snapshot statuspkg.RawSnapshot
	err      error
	asOf     time.Time
}

func (r *fakeStatusReader) ReadStatusSnapshot(_ context.Context, asOf time.Time) (statuspkg.RawSnapshot, error) {
	r.asOf = asOf
	if r.err != nil {
		return statuspkg.RawSnapshot{}, r.err
	}

	return r.snapshot, nil
}

func (r *fakeStatusReader) ReadStatusSnapshotFiltered(
	ctx context.Context,
	asOf time.Time,
	_ statuspkg.SnapshotSelection,
) (statuspkg.RawSnapshot, error) {
	return r.ReadStatusSnapshot(ctx, asOf)
}
