// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package streaming

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func TestFactIDOwnerConflictErrorAndRecord(t *testing.T) {
	t.Parallel()

	conflicts := []FactIDOwnerConflict{
		{
			FactID:               "fact-1",
			FactKind:             "repository",
			IncomingScopeID:      "scope-a",
			IncomingGenerationID: "gen-1",
			StoredScopeID:        "scope-b",
			StoredGenerationID:   "gen-0",
		},
		{
			FactID:               "fact-2",
			FactKind:             "file",
			IncomingScopeID:      "scope-a",
			IncomingGenerationID: "gen-2",
			StoredScopeID:        "scope-a",
			StoredGenerationID:   "gen-1",
		},
	}

	err := NewFactIDOwnerConflictError("scope-a", "gen-2", conflicts)
	if err.Count != 2 {
		t.Fatalf("Count = %d, want 2", err.Count)
	}
	if err.ByReason[telemetry.FactIDOwnerConflictReasonScope] != 1 {
		t.Fatalf("scope conflict count = %d, want 1", err.ByReason[telemetry.FactIDOwnerConflictReasonScope])
	}
	if err.ByReason[telemetry.FactIDOwnerConflictReasonGeneration] != 1 {
		t.Fatalf("generation conflict count = %d, want 1", err.ByReason[telemetry.FactIDOwnerConflictReasonGeneration])
	}
	if !strings.Contains(err.Error(), `first fact "fact-1"`) {
		t.Fatalf("Error() = %q, want first conflict fact ID", err.Error())
	}

	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, nil))
	RecordFactIDOwnerConflict(context.Background(), nil, logger, "git", err)
	if !strings.Contains(buf.String(), "fact_id_owner_conflict") {
		t.Fatalf("log output %q missing conflict marker", buf.String())
	}
}

func TestGuardedFactValuesForNormalizationAndDomainError(t *testing.T) {
	t.Parallel()

	env := facts.Envelope{
		FactID:        "fact-norm",
		ScopeID:       "scope-1",
		GenerationID:  "gen-1",
		FactKind:      "file",
		StableFactKey: "file:a.go",
		SourceRef: facts.Ref{
			SourceSystem: "git",
			FactKey:      "a.go",
		},
		Payload: map[string]any{"relative_path": "a.go"},
	}

	got, err := GuardedFactValuesFor(env)
	if err != nil {
		t.Fatalf("GuardedFactValuesFor(valid) error = %v", err)
	}
	if got.SchemaVersion != "0.0.0" || got.CollectorKind != "git" || got.SourceConfidence != "unknown" {
		t.Fatalf("unexpected defaults: %+v", got)
	}
	if got.DomainFamily != "code" {
		t.Fatalf("DomainFamily = %q, want code", got.DomainFamily)
	}

	bad := env
	bad.FactKind = "unknown_unregistered_fact_kind"
	if _, err := GuardedFactValuesFor(bad); err == nil {
		t.Fatal("GuardedFactValuesFor(unknown kind) error = nil, want error")
	}
}

func TestValidateFactEnvelope(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.May, 10, 12, 0, 0, 0, time.UTC)

	validDefault := facts.Envelope{
		FactID:     "fact-default",
		ObservedAt: now,
	}
	if err := ValidateFactEnvelope(validDefault); err != nil {
		t.Fatalf("ValidateFactEnvelope(default) error = %v, want nil", err)
	}

	validExplicit := facts.Envelope{
		FactID:           "fact-explicit",
		ObservedAt:       now,
		SchemaVersion:    "1.2.3",
		SourceConfidence: facts.SourceConfidenceObserved,
	}
	if err := ValidateFactEnvelope(validExplicit); err != nil {
		t.Fatalf("ValidateFactEnvelope(explicit) error = %v, want nil", err)
	}

	zeroObserved := facts.Envelope{FactID: "fact-zero"}
	if err := ValidateFactEnvelope(zeroObserved); err == nil || !strings.Contains(err.Error(), "observed_at") {
		t.Fatalf("ValidateFactEnvelope(zero observed_at) error = %v, want observed_at error", err)
	}

	badSchema := facts.Envelope{
		FactID:        "fact-bad-schema",
		ObservedAt:    now,
		SchemaVersion: "not-a-semver",
	}
	if err := ValidateFactEnvelope(badSchema); err == nil || !strings.Contains(err.Error(), "schema_version") {
		t.Fatalf("ValidateFactEnvelope(bad schema) error = %v, want schema_version error", err)
	}

	badConfidence := facts.Envelope{
		FactID:           "fact-bad-conf",
		ObservedAt:       now,
		SourceConfidence: "exact",
	}
	err := ValidateFactEnvelope(badConfidence)
	if err == nil || !strings.Contains(err.Error(), "source_confidence") {
		t.Fatalf("ValidateFactEnvelope(bad confidence) error = %v, want source_confidence error", err)
	}
	unwrapped := errors.Unwrap(err)
	if unwrapped == nil || !strings.Contains(unwrapped.Error(), "unsupported") {
		t.Fatalf("ValidateFactEnvelope(bad confidence) unwrapped = %v, want wrapped unsupported error", unwrapped)
	}
}

func TestDeduplicateEnvelopes(t *testing.T) {
	t.Parallel()

	if got := DeduplicateEnvelopes(nil); got != nil {
		t.Fatalf("DeduplicateEnvelopes(nil) = %v, want nil", got)
	}

	unique := []facts.Envelope{
		{FactID: "u-1", FencingToken: 10, StableFactKey: "k-1"},
		{FactID: "u-2", FencingToken: 1, StableFactKey: "k-2"},
	}
	gotUnique := DeduplicateEnvelopes(unique)
	if len(gotUnique) != 2 || gotUnique[0].FactID != "u-1" || gotUnique[1].FactID != "u-2" {
		t.Fatalf("DeduplicateEnvelopes(unique) = %+v, want both preserved in order", gotUnique)
	}

	input := []facts.Envelope{
		{FactID: "f-up", FencingToken: 1, StableFactKey: "up-old"},
		{FactID: "f-down", FencingToken: 5, StableFactKey: "down-high"},
		{FactID: "f-tie", FencingToken: 3, StableFactKey: "tie-first"},
		{FactID: "f-uniq", FencingToken: 0, StableFactKey: "uniq"},
		{FactID: "f-up", FencingToken: 5, StableFactKey: "up-high"},
		{FactID: "f-down", FencingToken: 2, StableFactKey: "down-low"},
		{FactID: "f-tie", FencingToken: 3, StableFactKey: "tie-last"},
	}

	got := DeduplicateEnvelopes(input)
	want := []struct {
		factID string
		token  int64
		key    string
	}{
		{factID: "f-down", token: 5, key: "down-high"},
		{factID: "f-uniq", token: 0, key: "uniq"},
		{factID: "f-up", token: 5, key: "up-high"},
		{factID: "f-tie", token: 3, key: "tie-last"},
	}
	if len(got) != len(want) {
		t.Fatalf("DeduplicateEnvelopes() len = %d, want %d (%+v)", len(got), len(want), got)
	}
	for i, w := range want {
		if got[i].FactID != w.factID || got[i].FencingToken != w.token || got[i].StableFactKey != w.key {
			t.Fatalf("got[%d] = {%q, %d, %q}, want {%q, %d, %q}",
				i, got[i].FactID, got[i].FencingToken, got[i].StableFactKey,
				w.factID, w.token, w.key)
		}
	}
}

func TestBuildUpsertFactBatchQuery(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.May, 10, 12, 0, 0, 0, time.UTC)
	batch := []facts.Envelope{
		{
			FactID:        "fact-1",
			ScopeID:       "scope-1",
			GenerationID:  "gen-1",
			FactKind:      "file",
			StableFactKey: "file:a.go",
			ObservedAt:    now,
			SourceRef:     facts.Ref{SourceSystem: "git", FactKey: "a.go"},
			Payload:       map[string]any{"relative_path": "a.go"},
		},
		{
			FactID:        "fact-2",
			ScopeID:       "scope-1",
			GenerationID:  "gen-1",
			FactKind:      "file",
			StableFactKey: "file:b.go",
			ObservedAt:    now,
			SourceRef:     facts.Ref{SourceSystem: "git", FactKey: "b.go"},
			Payload:       map[string]any{"relative_path": "b.go"},
		},
	}

	query, args, err := BuildUpsertFactBatchQuery(UpsertFactBatchSuffix, batch)
	if err != nil {
		t.Fatalf("BuildUpsertFactBatchQuery() error = %v, want nil", err)
	}
	wantLen := len(batch) * ColumnsPerFactRow
	if len(args) != wantLen {
		t.Fatalf("args len = %d, want %d", len(args), wantLen)
	}
	if cap(args) != wantLen {
		t.Fatalf("args cap = %d, want preallocated %d", cap(args), wantLen)
	}
	wantValues := "($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17::jsonb, $18), " +
		"($19, $20, $21, $22, $23, $24, $25, $26, $27, $28, $29, $30, $31, $32, $33, $34, $35::jsonb, $36)"
	if !strings.Contains(query, wantValues) {
		t.Fatalf("query missing expected row placeholders:\nwant: %s\ngot:  %s", wantValues, query)
	}
	if !strings.HasSuffix(query, UpsertFactBatchSuffix) {
		t.Fatalf("query missing UpsertFactBatchSuffix")
	}
	if args[0] != "fact-1" || args[ColumnsPerFactRow] != "fact-2" {
		t.Fatalf("row fact IDs = (%v, %v), want (fact-1, fact-2)", args[0], args[ColumnsPerFactRow])
	}

	invalidBatch := []facts.Envelope{{FactID: "fact-invalid", FactKind: "file"}}
	badQuery, badArgs, err := BuildUpsertFactBatchQuery(UpsertFactBatchSuffix, invalidBatch)
	if err == nil || badQuery != "" || badArgs != nil {
		t.Fatalf("BuildUpsertFactBatchQuery(invalid) = (%q, %v, %v), want empty/nil/error", badQuery, badArgs, err)
	}

	if FactOwnerGuardClause != FactOwnerGuardClauseScopeLeg+FactOwnerGuardClauseGenerationLeg {
		t.Fatalf("FactOwnerGuardClause = %q, want scope+generation legs", FactOwnerGuardClause)
	}
}

type fakeStreamingRows struct {
	factIDs []string
	idx     int
}

func (r *fakeStreamingRows) Next() bool {
	if r.idx >= len(r.factIDs) {
		return false
	}
	r.idx++
	return true
}

func (r *fakeStreamingRows) Scan(dest ...any) error {
	if len(dest) != 1 {
		return fmt.Errorf("unexpected scan dest count %d", len(dest))
	}
	ptr, ok := dest[0].(*string)
	if !ok {
		return fmt.Errorf("unexpected scan dest type %T", dest[0])
	}
	*ptr = r.factIDs[r.idx-1]
	return nil
}

func (r *fakeStreamingRows) Err() error   { return nil }
func (r *fakeStreamingRows) Close() error { return nil }

type fakeStreamingDB struct {
	batchSizes []int
}

func (f *fakeStreamingDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, errors.New("ExecContext must not be called")
}

func (f *fakeStreamingDB) QueryContext(_ context.Context, _ string, args ...any) (db.Rows, error) {
	rowCount := len(args) / ColumnsPerFactRow
	f.batchSizes = append(f.batchSizes, rowCount)
	ids := make([]string, 0, rowCount)
	for i := 0; i < rowCount; i++ {
		id, _ := args[i*ColumnsPerFactRow].(string)
		ids = append(ids, id)
	}
	return &fakeStreamingRows{factIDs: ids}, nil
}

func makeStreamingTestEnvelope(i int) facts.Envelope {
	return facts.Envelope{
		FactID:        fmt.Sprintf("stream-fact-%d", i),
		ScopeID:       "scope-1",
		GenerationID:  "gen-1",
		FactKind:      "file",
		StableFactKey: fmt.Sprintf("file:%d.go", i),
		ObservedAt:    time.Date(2026, time.May, 10, 12, 0, 0, 0, time.UTC),
		SourceRef:     facts.Ref{SourceSystem: "git", FactKey: fmt.Sprintf("%d.go", i)},
	}
}

func TestUpsertStreamingFactsBatchesAndPropagatesAfterBatchError(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	// Happy path: FactBatchSize+1 envelopes flush as 2 batches (FactBatchSize, then 1).
	total := FactBatchSize + 1
	ch := make(chan facts.Envelope, total)
	for i := 0; i < total; i++ {
		ch <- makeStreamingTestEnvelope(i)
	}
	close(ch)

	database := &fakeStreamingDB{}
	var callbackSizes []int
	stats, err := UpsertStreamingFacts(ctx, database, ch, "scope-1", "gen-1", func(accepted []facts.Envelope, batchLen int) error {
		if len(accepted) != batchLen {
			return fmt.Errorf("accepted len = %d, want %d", len(accepted), batchLen)
		}
		callbackSizes = append(callbackSizes, batchLen)
		return nil
	})
	if err != nil {
		t.Fatalf("UpsertStreamingFacts(happy) error = %v, want nil", err)
	}
	if stats.Rows != total || stats.Batches != 2 {
		t.Fatalf("stats = %+v, want {Rows:%d Batches:2}", stats, total)
	}
	if len(database.batchSizes) != 2 || database.batchSizes[0] != FactBatchSize || database.batchSizes[1] != 1 {
		t.Fatalf("db batch sizes = %v, want [%d 1]", database.batchSizes, FactBatchSize)
	}
	if len(callbackSizes) != 2 || callbackSizes[0] != FactBatchSize || callbackSizes[1] != 1 {
		t.Fatalf("callback batch sizes = %v, want [%d 1]", callbackSizes, FactBatchSize)
	}

	// Full-batch afterBatch error propagates and stops streaming.
	fullErr := errors.New("full batch callback failed")
	chFullErr := make(chan facts.Envelope, FactBatchSize+1)
	for i := 0; i < FactBatchSize+1; i++ {
		chFullErr <- makeStreamingTestEnvelope(i)
	}
	close(chFullErr)

	stats, err = UpsertStreamingFacts(ctx, &fakeStreamingDB{}, chFullErr, "scope-1", "gen-1", func([]facts.Envelope, int) error {
		return fullErr
	})
	if !errors.Is(err, fullErr) {
		t.Fatalf("UpsertStreamingFacts(full batch error) error = %v, want %v", err, fullErr)
	}
	if stats.Batches != 1 || stats.Rows != FactBatchSize {
		t.Fatalf("stats on full-batch error = %+v, want {Rows:%d Batches:1}", stats, FactBatchSize)
	}

	// Trailing-batch afterBatch error propagates.
	trailErr := errors.New("trailing batch callback failed")
	chTrailErr := make(chan facts.Envelope, 2)
	chTrailErr <- makeStreamingTestEnvelope(0)
	chTrailErr <- makeStreamingTestEnvelope(1)
	close(chTrailErr)

	stats, err = UpsertStreamingFacts(ctx, &fakeStreamingDB{}, chTrailErr, "scope-1", "gen-1", func([]facts.Envelope, int) error {
		return trailErr
	})
	if !errors.Is(err, trailErr) {
		t.Fatalf("UpsertStreamingFacts(trailing batch error) error = %v, want %v", err, trailErr)
	}
	if stats.Batches != 1 || stats.Rows != 2 {
		t.Fatalf("stats on trailing-batch error = %+v, want {Rows:2 Batches:1}", stats)
	}
}
