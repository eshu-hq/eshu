// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package generation

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
)

type captureLogHandler struct {
	mu       sync.Mutex
	messages []string
}

func (h *captureLogHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h *captureLogHandler) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.messages = append(h.messages, r.Message)
	return nil
}
func (h *captureLogHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *captureLogHandler) WithGroup(string) slog.Handler      { return h }

func (h *captureLogHandler) count(substr string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, msg := range h.messages {
		if strings.Contains(msg, substr) {
			n++
		}
	}
	return n
}

// TestGenerationRetentionChunkPredrainOverLimitAndSupportsTally verifies that
// over-limit predrain candidates increment PredrainedOverLimitGenerations,
// zero-support batches leave SupportsPredrainedBatches at 0, and pruned
// generations emit no "left for a later pass" log.
func TestGenerationRetentionChunkPredrainOverLimitAndSupportsTally(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 12, 10, 0, 0, 0, time.UTC)
	database := &generationRetentionFakeDB{
		candidateRows: [][]any{
			{"scope-a", "gen-huge", "repository", now.Add(-12 * 24 * time.Hour), now.Add(-13 * 24 * time.Hour), false},
		},
		prescreenScripts: [][][]any{
			{{"gen-huge", int64(250)}},
			{{"gen-huge", int64(0)}},
		},
		countRows: [][]any{
			{"gen-huge", "fact_records", int64(0)},
		},
		chunkPageScripts: [][][]any{
			chunkPredrainPage("f-1", 100),
			chunkPredrainPage("f-2", 50),
		},
	}
	logs := &captureLogHandler{}
	store := NewGenerationRetentionStore(database)
	store.Now = func() time.Time { return now }
	store.logger = slog.New(logs)

	result, err := store.PruneSupersededGenerations(context.Background(), chunkPredrainPolicy())
	if err != nil {
		t.Fatalf("PruneSupersededGenerations() error = %v", err)
	}
	if result.PredrainedOverLimitGenerations != 1 {
		t.Fatalf("PredrainedOverLimitGenerations = %d, want 1", result.PredrainedOverLimitGenerations)
	}
	if result.RowsOverLimit != 0 {
		t.Fatalf("RowsOverLimit = %d, want 0 (over-limit generation already took the chunk path and carries nothing)", result.RowsOverLimit)
	}
	if result.SupportsPredrainBatches != 0 {
		t.Fatalf("SupportsPredrainBatches = %d, want 0 when no supports deleted", result.SupportsPredrainBatches)
	}
	if got := logs.count("left for a later pass"); got != 0 {
		t.Fatalf("left-for-later-pass log count = %d, want 0 for pruned generation", got)
	}
}

// TestGenerationRetentionChunkPredrainLogsOnlyTouchedUnprunedTargets pins the
// logger guard on finish: a partially drained (touched + unpruned) generation
// logs once, while an untouched unpruned generation logs nothing.
func TestGenerationRetentionChunkPredrainLogsOnlyTouchedUnprunedTargets(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 12, 10, 0, 0, 0, time.UTC)
	logs := &captureLogHandler{}
	cp := &generationRetentionChunkPredrain{
		targets: []Candidate{
			{ScopeID: "scope-a", GenerationID: "gen-partial"},
			{ScopeID: "scope-b", GenerationID: "gen-untouched"},
			{ScopeID: "scope-c", GenerationID: "gen-pruned"},
		},
		touched: map[string]bool{
			"gen-partial": true,
			"gen-pruned":  true,
		},
		chunks: map[string]ChunkCounts{
			"gen-partial": {FactsDeleted: 50},
			"gen-pruned":  {FactsDeleted: 10},
		},
		batches: 2,
	}
	res := newGenerationRetentionResult()
	cp.finish(context.Background(), slog.New(logs), &res, []Candidate{
		{ScopeID: "scope-c", GenerationID: "gen-pruned", SupersededAt: now},
	}, now)
	if got := logs.count("left for a later pass"); got != 1 {
		t.Fatalf("left-for-later-pass log count = %d, want 1 (only touched unpruned target)", got)
	}
}

// TestGenerationRetentionChunkPredrainSkipsUncoveredAndDeltaProtected verifies
// that readChunkPredrainCandidates drops both uncovered and delta-protected
// candidates before predraining.
func TestGenerationRetentionChunkPredrainSkipsUncoveredAndDeltaProtected(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 12, 10, 0, 0, 0, time.UTC)
	database := &generationRetentionFakeDB{
		candidateRows: [][]any{
			{"scope-a", "gen-uncovered", "repository", now.Add(-12 * 24 * time.Hour), now.Add(-13 * 24 * time.Hour), true, "", false, "", false, "general"},
			{"scope-b", "gen-delta-base", "repository", now.Add(-12 * 24 * time.Hour), now.Add(-13 * 24 * time.Hour), false, "", false, "", true, "general"},
			{"scope-c", "gen-eligible", "repository", now.Add(-12 * 24 * time.Hour), now.Add(-13 * 24 * time.Hour), false, "", false, "", false, "general"},
		},
		prescreenRows: [][]any{
			{"gen-uncovered", int64(250)},
			{"gen-delta-base", int64(250)},
			{"gen-eligible", int64(250)},
		},
	}
	store := NewGenerationRetentionStore(database)
	drain, _, _, err := store.readChunkPredrainCandidates(context.Background(), database, now, chunkPredrainPolicy())
	if err != nil {
		t.Fatalf("readChunkPredrainCandidates() error = %v", err)
	}
	if len(drain) != 1 || drain[0].GenerationID != "gen-eligible" {
		t.Fatalf("readChunkPredrainCandidates() = %+v, want only gen-eligible", drain)
	}
}

type predrainBatchErrorBeginner struct {
	beginErr error
	tx       db.Transaction
}

func (b predrainBatchErrorBeginner) Begin(context.Context) (db.Transaction, error) {
	if b.beginErr != nil {
		return nil, b.beginErr
	}
	return b.tx, nil
}

type predrainBatchErrorTx struct {
	execHook  func(query string) (sql.Result, error)
	queryHook func(query string) (db.Rows, error)
}

func (tx *predrainBatchErrorTx) ExecContext(_ context.Context, query string, _ ...any) (sql.Result, error) {
	if tx.execHook != nil {
		return tx.execHook(query)
	}
	return fakeRowsAffected{}, nil
}

func (tx *predrainBatchErrorTx) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	if tx.queryHook != nil {
		return tx.queryHook(query)
	}
	return &fake.Rows{}, nil
}

func (*predrainBatchErrorTx) Commit() error   { return nil }
func (*predrainBatchErrorTx) Rollback() error { return nil }

// TestPredrainChunkBatchWrapsStepErrors verifies every error-wrapping seam in
// PredrainChunkBatch preserves the underlying sentinel through errors.Is.
func TestPredrainChunkBatchWrapsStepErrors(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 12, 10, 0, 0, 0, time.UTC)
	policy := chunkPredrainPolicy()
	target := Candidate{
		ScopeID:        "scope-a",
		GenerationID:   "gen-1",
		ScopeKind:      "repository",
		SupersededAt:   now.Add(-12 * 24 * time.Hour),
		ObservedAt:     now.Add(-13 * 24 * time.Hour),
		RetentionClass: GenerationRetentionClassGeneral,
	}
	store := NewGenerationRetentionStore(nil)

	t.Run("begin_error", func(t *testing.T) {
		t.Parallel()
		boom := errors.New("begin boom")
		_, err := store.PredrainChunkBatch(context.Background(), predrainBatchErrorBeginner{beginErr: boom}, now, policy, target, 10)
		if !errors.Is(err, boom) {
			t.Fatalf("PredrainChunkBatch() error = %v, want %v", err, boom)
		}
	})

	t.Run("lock_timeout_set_error", func(t *testing.T) {
		t.Parallel()
		boom := errors.New("set_config boom")
		tx := &predrainBatchErrorTx{
			execHook: func(query string) (sql.Result, error) {
				if strings.Contains(query, "lock_timeout") {
					return nil, boom
				}
				return fakeRowsAffected{}, nil
			},
		}
		_, err := store.PredrainChunkBatch(context.Background(), predrainBatchErrorBeginner{tx: tx}, now, policy, target, 10)
		if !errors.Is(err, boom) {
			t.Fatalf("PredrainChunkBatch() error = %v, want %v", err, boom)
		}
	})

	t.Run("try_lock_error", func(t *testing.T) {
		t.Parallel()
		boom := errors.New("advisory lock boom")
		tx := &predrainBatchErrorTx{
			queryHook: func(query string) (db.Rows, error) {
				if strings.Contains(query, "pg_try_advisory_xact_lock") {
					return nil, boom
				}
				return &fake.Rows{}, nil
			},
		}
		_, err := store.PredrainChunkBatch(context.Background(), predrainBatchErrorBeginner{tx: tx}, now, policy, target, 10)
		if !errors.Is(err, boom) {
			t.Fatalf("PredrainChunkBatch() error = %v, want %v", err, boom)
		}
	})

	baseReadyTx := func(execHook func(string) (sql.Result, error)) *predrainBatchErrorTx {
		return &predrainBatchErrorTx{
			execHook: execHook,
			queryHook: func(query string) (db.Rows, error) {
				switch {
				case strings.Contains(query, "pg_try_advisory_xact_lock"):
					return &fake.Rows{Data: [][]any{{target.GenerationID}}}, nil
				case strings.Contains(query, generationRetentionChunkPredrainLockMarker):
					return &fake.Rows{
						Data:  [][]any{{target.ScopeID, target.GenerationID, target.ScopeKind, target.SupersededAt, target.ObservedAt, false}},
						Adapt: padQueueFakeRow,
					}, nil
				case strings.Contains(query, "FOR NO KEY UPDATE NOWAIT"):
					return &fake.Rows{}, nil
				case query == ChunkPageQuery:
					return &fake.Rows{Data: [][]any{{"fact-e1", "content_entity", false, "repo-1", "", "ent-1", "code"}}}, nil
				default:
					return &fake.Rows{}, nil
				}
			},
		}
	}

	t.Run("lock_repositories_error", func(t *testing.T) {
		t.Parallel()
		boom := errors.New("repo lock boom")
		tx := baseReadyTx(func(query string) (sql.Result, error) {
			if strings.Contains(query, "pg_advisory_xact_lock") {
				return nil, boom
			}
			return fakeRowsAffected{}, nil
		})
		_, err := store.PredrainChunkBatch(context.Background(), predrainBatchErrorBeginner{tx: tx}, now, policy, target, 10)
		if !errors.Is(err, boom) {
			t.Fatalf("PredrainChunkBatch() error = %v, want %v", err, boom)
		}
	})

	t.Run("delete_fact_keys_error", func(t *testing.T) {
		t.Parallel()
		boom := errors.New("fact keys boom")
		tx := baseReadyTx(func(query string) (sql.Result, error) {
			if strings.Contains(query, "DELETE FROM") {
				return nil, boom
			}
			return fakeRowsAffected{}, nil
		})
		_, err := store.PredrainChunkBatch(context.Background(), predrainBatchErrorBeginner{tx: tx}, now, policy, target, 10)
		if !errors.Is(err, boom) {
			t.Fatalf("PredrainChunkBatch() error = %v, want %v", err, boom)
		}
	})
}

// TestChunkPredrainFailedLockQueryStrengthAndDispatch pins #13568:
// ChunkPredrainFailedLockQuery must lock scope_generations FOR UPDATE SKIP
// LOCKED (blocking concurrent FK FOR KEY SHARE work inserts) while keeping
// ingestion_scopes FOR NO KEY UPDATE SKIP LOCKED (unblocking sibling
// generation fact inserts), and PredrainChunkBatch must dispatch the failed
// variant for failed-class targets and the weakened variant for superseded
// classes.
func TestChunkPredrainFailedLockQueryStrengthAndDispatch(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		generationRetentionChunkPredrainLockMarker,
		"FOR UPDATE OF generation SKIP LOCKED",
		"FOR NO KEY UPDATE OF scope SKIP LOCKED",
	} {
		if !strings.Contains(ChunkPredrainFailedLockQuery, want) {
			t.Fatalf("ChunkPredrainFailedLockQuery missing %q:\n%s", want, ChunkPredrainFailedLockQuery)
		}
	}
	if strings.Contains(ChunkPredrainFailedLockQuery, "FOR UPDATE OF generation, scope") {
		t.Fatalf("ChunkPredrainFailedLockQuery must not lock ingestion_scopes FOR UPDATE:\n%s", ChunkPredrainFailedLockQuery)
	}
	if strings.Contains(ChunkPredrainLockQuery, "FOR UPDATE OF ") {
		t.Fatalf("ChunkPredrainLockQuery must remain FOR NO KEY UPDATE for superseded generations:\n%s", ChunkPredrainLockQuery)
	}

	now := time.Date(2026, 6, 12, 10, 0, 0, 0, time.UTC)
	policy := chunkPredrainPolicy()
	store := NewGenerationRetentionStore(nil)
	for _, tc := range []struct {
		name           string
		retentionClass string
		wantQuery      string
	}{
		{
			name:           "failed_class_uses_for_update_generation",
			retentionClass: GenerationRetentionClassFailed,
			wantQuery:      ChunkPredrainFailedLockQuery,
		},
		{
			name:           "general_class_uses_no_key_update",
			retentionClass: GenerationRetentionClassGeneral,
			wantQuery:      ChunkPredrainLockQuery,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var seenLockQuery string
			tx := &predrainBatchErrorTx{
				queryHook: func(query string) (db.Rows, error) {
					switch {
					case strings.Contains(query, "pg_try_advisory_xact_lock"):
						return &fake.Rows{Data: [][]any{{"gen-1"}}}, nil
					case strings.Contains(query, generationRetentionChunkPredrainLockMarker):
						seenLockQuery = query
						return &fake.Rows{}, nil
					default:
						return &fake.Rows{}, nil
					}
				},
			}
			target := Candidate{
				ScopeID:        "scope-a",
				GenerationID:   "gen-1",
				ScopeKind:      "repository",
				SupersededAt:   now.Add(-12 * 24 * time.Hour),
				ObservedAt:     now.Add(-13 * 24 * time.Hour),
				RetentionClass: tc.retentionClass,
			}
			res, err := store.PredrainChunkBatch(context.Background(), predrainBatchErrorBeginner{tx: tx}, now, policy, target, 10)
			if err != nil {
				t.Fatalf("PredrainChunkBatch() error = %v", err)
			}
			if res.Stopped != ChunkPredrainStopRowBusy {
				t.Fatalf("PredrainChunkBatch().Stopped = %q, want %q", res.Stopped, ChunkPredrainStopRowBusy)
			}
			if seenLockQuery != tc.wantQuery {
				t.Fatalf("PredrainChunkBatch() sent unexpected lock query for class %q", tc.retentionClass)
			}
		})
	}

	t.Run("omitted_class_resolved_failed_upgrades_to_for_update_generation", func(t *testing.T) {
		t.Parallel()
		var seenLockQueries []string
		tx := &predrainBatchErrorTx{
			queryHook: func(query string) (db.Rows, error) {
				switch {
				case strings.Contains(query, "pg_try_advisory_xact_lock"):
					return &fake.Rows{Data: [][]any{{"gen-1"}}}, nil
				case strings.Contains(query, generationRetentionChunkPredrainLockMarker):
					seenLockQueries = append(seenLockQueries, query)
					if len(seenLockQueries) == 1 {
						return &fake.Rows{Data: [][]any{{
							"scope-a", "gen-1", "repository",
							now.Add(-12 * 24 * time.Hour), now.Add(-13 * 24 * time.Hour),
							false, "", false, "", false,
							GenerationRetentionClassFailed,
						}}}, nil
					}
					return &fake.Rows{}, nil
				default:
					return &fake.Rows{}, nil
				}
			},
		}
		target := Candidate{
			ScopeID:      "scope-a",
			GenerationID: "gen-1",
			ScopeKind:    "repository",
			SupersededAt: now.Add(-12 * 24 * time.Hour),
			ObservedAt:   now.Add(-13 * 24 * time.Hour),
		}
		res, err := store.PredrainChunkBatch(context.Background(), predrainBatchErrorBeginner{tx: tx}, now, policy, target, 10)
		if err != nil {
			t.Fatalf("PredrainChunkBatch() error = %v", err)
		}
		if res.Stopped != ChunkPredrainStopRowBusy {
			t.Fatalf("PredrainChunkBatch().Stopped = %q, want %q", res.Stopped, ChunkPredrainStopRowBusy)
		}
		if len(seenLockQueries) != 2 {
			t.Fatalf("lock query count = %d, want 2 (initial + defensive upgrade)", len(seenLockQueries))
		}
		if seenLockQueries[0] != ChunkPredrainLockQuery {
			t.Fatal("first lock query for omitted class was not ChunkPredrainLockQuery")
		}
		if seenLockQueries[1] != ChunkPredrainFailedLockQuery {
			t.Fatal("upgrade lock query for SQL-resolved failed class was not ChunkPredrainFailedLockQuery")
		}
	})

	failedRow := [][]any{{"scope-a", "gen-1", "repository", now.Add(-12 * 24 * time.Hour), now.Add(-13 * 24 * time.Hour), false, "", false, "", false, GenerationRetentionClassFailed}}
	omittedTarget := Candidate{ScopeID: "scope-a", GenerationID: "gen-1", ScopeKind: "repository", SupersededAt: now.Add(-12 * 24 * time.Hour), ObservedAt: now.Add(-13 * 24 * time.Hour)}
	t.Run("omitted_class_upgrade_fences_and_errors_wrap", func(t *testing.T) {
		t.Parallel()
		fenced := false
		tx := &predrainBatchErrorTx{
			execHook: func(q string) (sql.Result, error) {
				if strings.Contains(q, "retention_predrain_fenced") {
					fenced = true
				}
				return fakeRowsAffected{n: 1}, nil
			},
			queryHook: func(q string) (db.Rows, error) {
				switch {
				case strings.Contains(q, "pg_try_advisory_xact_lock"):
					return &fake.Rows{Data: [][]any{{"gen-1"}}}, nil
				case strings.Contains(q, generationRetentionChunkPredrainLockMarker):
					return &fake.Rows{Data: failedRow}, nil
				case q == ChunkPageQuery:
					return &fake.Rows{Data: [][]any{{"f1", "fact", false, "", "", "", "operations"}}}, nil
				default:
					return &fake.Rows{}, nil
				}
			},
		}
		if _, err := store.PredrainChunkBatch(context.Background(), predrainBatchErrorBeginner{tx: tx}, now, policy, omittedTarget, 10); err != nil {
			t.Fatalf("PredrainChunkBatch() error = %v", err)
		}
		if !fenced {
			t.Fatal("expected resolved failed class to fence generation")
		}
		boom := errors.New("lock boom")
		for _, mode := range []string{"upgrade_query", "lock_scan", "recheck_work"} {
			calls := 0
			errTx := &predrainBatchErrorTx{queryHook: func(q string) (db.Rows, error) {
				switch {
				case strings.Contains(q, "pg_try_advisory_xact_lock"):
					return &fake.Rows{Data: [][]any{{"gen-1"}}}, nil
				case strings.Contains(q, generationRetentionChunkPredrainLockMarker):
					calls++
					if mode == "lock_scan" {
						return &fake.Rows{IterErr: boom}, nil
					}
					if mode == "upgrade_query" && calls == 2 {
						return nil, boom
					}
					return &fake.Rows{Data: failedRow}, nil
				case strings.Contains(q, "FOR NO KEY UPDATE NOWAIT") && mode == "recheck_work":
					return nil, boom
				default:
					return &fake.Rows{}, nil
				}
			}}
			if _, err := store.PredrainChunkBatch(context.Background(), predrainBatchErrorBeginner{tx: errTx}, now, policy, omittedTarget, 10); !errors.Is(err, boom) {
				t.Fatalf("mode %s: error = %v, want %v", mode, err, boom)
			}
		}
	})
}
