// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package carry

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/collector/extensionhost/awscarry"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type noQueryer struct{ calls int }

func (q *noQueryer) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	q.calls++
	return nil, errors.New("unexpected query")
}

type fixedResult int64

func (r fixedResult) LastInsertId() (int64, error) { return 0, nil }
func (r fixedResult) RowsAffected() (int64, error) { return int64(r), nil }

type recordingExec struct {
	affected int64
	query    string
	args     []any
}

func (e *recordingExec) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	e.query, e.args = query, args
	return fixedResult(e.affected), nil
}

func TestReadCarrySourceRejectsIncompleteQueriesWithoutQuerying(t *testing.T) {
	t.Parallel()
	queryer := &noQueryer{}
	store, err := NewStore(queryer)
	if err != nil {
		t.Fatalf("NewStore() error = %v", err)
	}
	full := awscarry.SourceQuery{
		ScopeID: "scope", GenerationID: "gen", Selectors: awscarry.Selectors(),
		Slices: []awscarry.Slice{{ServiceKind: "guardduty", Region: "us-east-1"}}, GlobalRegion: awscarry.GlobalRegion,
	}
	for name, mutate := range map[string]func(*awscarry.SourceQuery){
		"no scope":     func(q *awscarry.SourceQuery) { q.ScopeID = "" },
		"no gen":       func(q *awscarry.SourceQuery) { q.GenerationID = "" },
		"no selectors": func(q *awscarry.SourceQuery) { q.Selectors = nil },
		"no slices":    func(q *awscarry.SourceQuery) { q.Slices = nil },
	} {
		query := full
		mutate(&query)
		if _, err := store.ReadCarrySource(context.Background(), query); err == nil {
			t.Fatalf("%s: ReadCarrySource() error = nil, want rejection", name)
		}
	}
	if queryer.calls != 0 {
		t.Fatalf("queries = %d, want none for rejected inputs", queryer.calls)
	}
	if _, err := NewStore(nil); err == nil {
		t.Fatal("NewStore(nil) error = nil, want rejection")
	}
}

func TestDecodePayloadKeepsNumberDigits(t *testing.T) {
	t.Parallel()
	payload, err := decodePayload(`{"size_bytes": 12345678901234567, "ratio": 0.1}`)
	if err != nil {
		t.Fatalf("decodePayload() error = %v", err)
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}
	if !strings.Contains(string(encoded), `"size_bytes":12345678901234567`) {
		t.Fatalf("re-encoded payload = %s, want the stored digits", encoded)
	}
}

func verification() awscarry.Verification {
	return awscarry.Verification{
		ScopeID: "scope", GenerationID: "gen-new", SourceGenerationID: "gen-old",
		Markers: []awscarry.Marker{{
			ServiceKind: "guardduty", Region: "us-east-1", ErrorClass: "throttled",
			SourceGenerationID: "gen-old", CarriedFacts: 2,
			OldestObservedAt: time.Date(2026, 11, 30, 8, 0, 0, 0, time.UTC),
		}},
	}
}

func TestVerifySourceWriterRecordsMarkersWhenSourceHolds(t *testing.T) {
	t.Parallel()
	store, _ := NewStore(&noQueryer{})
	exec := &recordingExec{affected: 1}
	if err := store.VerifySourceWriter(verification())(context.Background(), exec); err != nil {
		t.Fatalf("writer error = %v, want nil", err)
	}
	if exec.query != verifySourceQuery || len(exec.args) != 4 || exec.args[2] != "gen-old" {
		t.Fatalf("writer ran %q with %v, want verifySourceQuery for source gen-old", exec.query, exec.args)
	}
	// Pin the load-bearing SQL text, so a DSN-less run still fails when the
	// row lock or the source selection is edited away.
	for _, fragment := range []string{
		"FOR SHARE OF generation",
		"generation.status IN ('pending', 'active')",
		"generation.generation_id <> $2",
		"ORDER BY generation.ingested_at DESC, generation.generation_id DESC",
		"LIMIT 1",
		"source.generation_id = $3",
		"target.generation_id = $2",
	} {
		if !strings.Contains(exec.query, fragment) {
			t.Errorf("verify query lacks %q", fragment)
		}
	}
	var markers []map[string]any
	if err := json.Unmarshal([]byte(exec.args[3].(string)), &markers); err != nil || len(markers) != 1 {
		t.Fatalf("marker arg = %v (err %v)", exec.args[3], err)
	}
	if markers[0]["oldest_observed_at"] != "2026-11-30T08:00:00Z" || markers[0]["carried_facts"] != float64(2) {
		t.Fatalf("marker = %v", markers[0])
	}
}

// TestVerifySourceWriterRecordsPostureCutEffect proves a posture-cut marker
// names its effect on the generation, and a whole-service marker has none.
func TestVerifySourceWriterRecordsPostureCutEffect(t *testing.T) {
	t.Parallel()
	store, _ := NewStore(&noQueryer{})
	exec := &recordingExec{affected: 1}
	both := verification()
	cut := both.Markers[0]
	cut.ServiceKind, cut.Effect = "inspector2", cloud.AWSWarningEffectPostureTruncated
	both.Markers = append(both.Markers, cut)
	if err := store.VerifySourceWriter(both)(context.Background(), exec); err != nil {
		t.Fatalf("writer error = %v, want nil", err)
	}
	var markers []map[string]any
	if err := json.Unmarshal([]byte(exec.args[3].(string)), &markers); err != nil || len(markers) != 2 {
		t.Fatalf("marker arg = %v (err %v)", exec.args[3], err)
	}
	if _, ok := markers[0]["effect"]; ok || markers[1]["effect"] != cloud.AWSWarningEffectPostureTruncated {
		t.Fatalf("markers = %v, want the effect on the cut marker only", markers)
	}
}

func TestVerifySourceWriterRefusesWhenSourceMoved(t *testing.T) {
	t.Parallel()
	store, _ := NewStore(&noQueryer{})
	err := store.VerifySourceWriter(verification())(context.Background(), &recordingExec{affected: 0})
	if !errors.Is(err, awscarry.ErrSourceChanged) {
		t.Fatalf("writer error = %v, want ErrSourceChanged", err)
	}
	var changed *awscarry.SourceChangedError
	if !errors.As(err, &changed) || changed.TerminalFailure() || changed.SourceGenerationID != "gen-old" {
		t.Fatalf("writer error = %#v, want retryable SourceChangedError for gen-old", err)
	}
}
