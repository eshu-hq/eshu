// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projector

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/contract/projector"
	"github.com/eshu-hq/eshu/go/internal/projector/failure"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// Patterns that read the shipped statements; the tests compare what they
// extract, never a hand-frozen copy of the SQL.
var (
	markerStatusListPattern = regexp.MustCompile(`(?m)^\s*AND status IN \(([^)]*)\)`)
	markerSetPattern        = regexp.MustCompile(`(?m)^SET projection_write_started_at = (.+)$`)
	lockedStatusListPattern = regexp.MustCompile(`generation\.status IN \(([^)]*)\)`)
)

// TestWriteMarkerStatusAndSetDerivedFromShippedQuery pins the #7389 marker
// rules on the shipped constants: a failed generation is markable (a
// dead-lettered generation can be replayed and activate), the marker keeps the
// latest write start (GREATEST, never backwards), and the heartbeat's locked
// gate still only supersedes pending or active generations.
func TestWriteMarkerStatusAndSetDerivedFromShippedQuery(t *testing.T) {
	t.Parallel()
	statuses := markerStatusListPattern.FindAllStringSubmatch(MarkProjectionWriteStartedQuery, -1)
	if len(statuses) != 1 || statuses[0][1] != "'pending', 'active', 'failed'" {
		t.Fatalf("marker generation status lists = %v, want exactly one: ('pending', 'active', 'failed')", statuses)
	}
	set := markerSetPattern.FindAllStringSubmatch(MarkProjectionWriteStartedQuery, -1)
	if len(set) != 1 || set[0][1] != "GREATEST(COALESCE(projection_write_started_at, $5), $5)" {
		t.Fatalf("marker SET clauses = %v, want GREATEST(COALESCE(projection_write_started_at, $5), $5)", set)
	}
	locked := lockedStatusListPattern.FindAllStringSubmatch(lockedGatePredicate(t), -1)
	if len(locked) != 1 || locked[0][1] != "'pending', 'active'" {
		t.Fatalf("heartbeat locked gate status lists = %v, want exactly one: ('pending', 'active')", locked)
	}
	retired := make([]string, 0, len(writeMarkerRetiredGenerationStatuses))
	for status, ok := range writeMarkerRetiredGenerationStatuses {
		if ok {
			retired = append(retired, status)
		}
	}
	sort.Strings(retired)
	if strings.Join(retired, ",") != "completed,superseded" {
		t.Fatalf("marker retired generation statuses = %v, want completed and superseded (plus a missing row)", retired)
	}
}

func markerNullString(value string) sql.NullString {
	return sql.NullString{String: value, Valid: value != ""}
}

// TestWriteMarkerRefusalClassification is the classifier table from the
// #7389 ruling.
func TestWriteMarkerRefusalClassification(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name                                    string
		generationStatus, workStatus, workClass string
		wantSuperseded                          bool
		wantClass                               string
	}{
		{
			name: "superseded_owned_keeps_work_class", generationStatus: "superseded", workStatus: "running",
			workClass: "projection_retryable", wantSuperseded: true, wantClass: "projection_retryable",
		},
		{
			name: "superseded_owned_no_class", generationStatus: "superseded", workStatus: "running",
			wantSuperseded: true, wantClass: ProjectorWriteMarkerGenerationRetiredClass,
		},
		{
			name: "completed", generationStatus: "completed", workStatus: "running",
			wantSuperseded: true, wantClass: ProjectorWriteMarkerGenerationRetiredClass,
		},
		{name: "missing_row", wantSuperseded: true, wantClass: ProjectorWriteMarkerGenerationRetiredClass},
		{name: "failed_not_owned", generationStatus: "failed", workStatus: "dead_letter", workClass: "projection_bug"},
		{name: "pending_not_owned", generationStatus: "pending", workStatus: "running"},
		{
			name: "failed_owned_work_superseded", generationStatus: "failed", workStatus: "superseded",
			workClass: "projector_superseded_by_newer_generation", wantSuperseded: true,
			wantClass: "projector_superseded_by_newer_generation",
		},
		{
			// #8695 P2-4: the post-fence revival shape. The fence
			// superseded the generation while its projector row sat in
			// failed/dead_letter; whatever revived the row (replay, the
			// opt-in poison auto-retry, or a manual reset) clears the
			// class, so the refusal carries the retired-generation class.
			name: "revived_pending_superseded_generation", generationStatus: "superseded", workStatus: "pending",
			wantSuperseded: true, wantClass: ProjectorWriteMarkerGenerationRetiredClass,
		},
		{
			name: "revived_claimed_superseded_generation", generationStatus: "superseded", workStatus: "claimed",
			wantSuperseded: true, wantClass: ProjectorWriteMarkerGenerationRetiredClass,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := WriteMarkerRefusal("gen-x", markerNullString(tc.generationStatus), markerNullString(tc.workStatus), markerNullString(tc.workClass))
			if !tc.wantSuperseded {
				if !errors.Is(err, ErrProjectorClaimRejected) || errors.Is(err, failure.ErrWorkSuperseded) {
					t.Fatalf("WriteMarkerRefusal() = %v, want ErrProjectorClaimRejected", err)
				}
				return
			}
			var superseded ProjectorWorkSupersededError
			if !errors.As(err, &superseded) || superseded.FailureClass() != tc.wantClass {
				t.Fatalf("WriteMarkerRefusal() = %v, want ErrWorkSuperseded with class %s", err, tc.wantClass)
			}
		})
	}
}

type bumpFenceErrorFakeDB struct {
	bumpErr   error
	committed bool
}

func (f *bumpFenceErrorFakeDB) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return &queueFakeRows{rows: [][]any{{1}}}, nil
}

func (f *bumpFenceErrorFakeDB) ExecContext(_ context.Context, query string, _ ...any) (sql.Result, error) {
	if query == BumpProjectorMarkerFenceQuery {
		return nil, f.bumpErr
	}
	return fakeResult{}, nil
}

func (f *bumpFenceErrorFakeDB) Begin(context.Context) (db.Transaction, error) { return f, nil }

func (f *bumpFenceErrorFakeDB) Commit() error {
	f.committed = true
	return nil
}

func (f *bumpFenceErrorFakeDB) Rollback() error { return nil }

func TestMarkProjectionWriteStartedPropagatesBumpFenceError(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("bump fence failed")
	database := &bumpFenceErrorFakeDB{bumpErr: sentinel}
	q := NewProjectorQueue(database, "projector-1", time.Minute)
	q.Now = func() time.Time { return time.Date(2026, 8, 5, 10, 0, 0, 0, time.UTC) }
	work := projector.ScopeGenerationWork{
		WorkItemID:   "work-1",
		Scope:        scope.IngestionScope{ScopeID: "scope-1"},
		Generation:   scope.ScopeGeneration{GenerationID: "gen-1"},
		AttemptCount: 1,
	}

	err := q.MarkProjectionWriteStarted(context.Background(), work)
	if !errors.Is(err, sentinel) {
		t.Fatalf("MarkProjectionWriteStarted() error = %v, want %v", err, sentinel)
	}
	if database.committed {
		t.Fatal("MarkProjectionWriteStarted() committed after bump claim fence error")
	}
}
