// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package indexretention

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type scriptedReindexSession struct {
	steps     []string
	args      [][]any
	ctxActive []bool
	answer    func(step int, ctx context.Context, query string, args []any) ([][]any, error)
	execErr   func(step int, ctx context.Context, query string, args []any) error
	tainted   bool
	closed    bool
}

func (s *scriptedReindexSession) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	s.steps = append(s.steps, query)
	s.args = append(s.args, args)
	s.ctxActive = append(s.ctxActive, ctx.Err() == nil)
	if s.answer == nil {
		return &scriptedRows{}, nil
	}
	rows, err := s.answer(len(s.steps), ctx, query, args)
	if err != nil {
		return nil, err
	}
	return &scriptedRows{rows: rows}, nil
}

func (s *scriptedReindexSession) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	s.steps = append(s.steps, query)
	s.args = append(s.args, args)
	s.ctxActive = append(s.ctxActive, ctx.Err() == nil)
	if s.execErr != nil {
		if err := s.execErr(len(s.steps), ctx, query, args); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

func (s *scriptedReindexSession) Taint() { s.tainted = true }

func (s *scriptedReindexSession) Close() error {
	s.closed = true
	return nil
}

func TestPartitionSizeIndexBytesPerRow(t *testing.T) {
	t.Parallel()
	if got := (PartitionSize{IndexBytes: 8 << 30, EstimatedRows: 1 << 20}).IndexBytesPerRow(); got != 8192 {
		t.Fatalf("IndexBytesPerRow() = %v, want 8192", got)
	}
	if got := (PartitionSize{IndexBytes: 8 << 30, EstimatedRows: 0}).IndexBytesPerRow(); got != 0 {
		t.Fatalf("IndexBytesPerRow(rows=0) = %v, want 0", got)
	}
	if got := (PartitionSize{IndexBytes: 0, EstimatedRows: 100}).IndexBytesPerRow(); got != 0 {
		t.Fatalf("IndexBytesPerRow(index=0) = %v, want 0", got)
	}
}

func TestReindexPartitionRejectsInvalidLeafBeforeTouchingSession(t *testing.T) {
	t.Parallel()
	for _, badLeaf := range []string{
		"",
		"eshu_search_index_terms",
		"eshu_search_index_terms_p29; DROP TABLE pg_class",
		"eshu_search_index_terms_p7",
		"pg_class",
	} {
		called := false
		_, err := reindexPartitionWithOpener(context.Background(), func(context.Context) (reindexSession, error) {
			called = true
			return &scriptedReindexSession{}, nil
		}, ReindexRequest{Leaf: badLeaf, EstimatedRows: 10})
		if err == nil {
			t.Fatalf("leaf %q succeeded, want validation error", badLeaf)
		}
		if called {
			t.Fatalf("leaf %q opened connection before rejection", badLeaf)
		}
	}
}

func TestReindexPartitionRunsSingleStatementsWithZeroLockTimeoutAndResetsOnSuccess(t *testing.T) {
	t.Parallel()
	session := &scriptedReindexSession{
		answer: func(_ int, _ context.Context, query string, args []any) ([][]any, error) {
			switch {
			case strings.Contains(query, "FROM pg_inherits") && strings.Contains(query, "inh.inhrelid") && !strings.Contains(query, "pg_index"):
				return [][]any{{"public", "eshu_search_index_terms_p29"}}, nil
			case query == tryReindexLockQuery:
				return [][]any{{true}}, nil
			case strings.Contains(query, "NOT idx.indisprimary"):
				return [][]any{{"public", "eshu_search_index_terms_p29_pkey_ccnew"}}, nil
			case strings.Contains(query, "AND idx.indisprimary") && strings.Contains(query, "AND idx.indisvalid"):
				return [][]any{{"public", "eshu_search_index_terms_p29_pkey"}}, nil
			case strings.Contains(query, "FROM pg_locks"):
				return [][]any{{false}}, nil
			case strings.Contains(query, "set_config('lock_timeout'"):
				if args[0] != "0" {
					t.Fatalf("lock_timeout = %v, want '0'", args[0])
				}
				return [][]any{{"0"}}, nil
			case strings.Contains(query, "set_config('statement_timeout'"):
				return [][]any{{args[0]}}, nil
			case strings.Contains(query, "pg_relation_size"):
				if len(args) > 0 && args[1] == "eshu_search_index_terms_p29_pkey" {
					// First call before REINDEX, second after REINDEX.
					return [][]any{{int64(10 << 30)}}, nil
				}
				return [][]any{{int64(0)}}, nil
			case query == unlockReindexQuery:
				return [][]any{{true}}, nil
			default:
				return nil, nil
			}
		},
	}
	sizeCalls := 0
	baseAnswer := session.answer
	session.answer = func(step int, ctx context.Context, query string, args []any) ([][]any, error) {
		if strings.Contains(query, "pg_relation_size") {
			sizeCalls++
			if sizeCalls == 1 {
				return [][]any{{int64(10 << 30)}}, nil
			}
			return [][]any{{int64(200 << 20)}}, nil
		}
		return baseAnswer(step, ctx, query, args)
	}

	report, err := reindexPartitionWithOpener(context.Background(), func(context.Context) (reindexSession, error) {
		return session, nil
	}, ReindexRequest{Leaf: "eshu_search_index_terms_p29", EstimatedRows: 1000, Timeout: 30 * time.Minute})
	if err != nil {
		t.Fatalf("reindex error = %v", err)
	}
	if report.Outcome != ReindexOutcomeReindexed {
		t.Fatalf("Outcome = %q, want %q", report.Outcome, ReindexOutcomeReindexed)
	}
	if report.Partition != "p29" || report.Leaf != "public.eshu_search_index_terms_p29" {
		t.Fatalf("report target = (%q, %q)", report.Partition, report.Leaf)
	}
	if report.IndexBytesBefore != 10<<30 || report.IndexBytesAfter != 200<<20 || report.BytesReclaimed != (10<<30)-(200<<20) {
		t.Fatalf("unexpected byte metrics: %+v", report)
	}
	if session.tainted {
		t.Fatal("session was tainted on clean success")
	}
	if !session.closed {
		t.Fatal("session was not closed")
	}
	for i, stmt := range session.steps {
		if strings.Contains(stmt, ";") {
			t.Fatalf("statement %d contains semicolon (must be single-statement): %q", i, stmt)
		}
	}
	joined := strings.Join(session.steps, "\n")
	if !strings.Contains(joined, `DROP INDEX CONCURRENTLY IF EXISTS "public"."eshu_search_index_terms_p29_pkey_ccnew"`) {
		t.Fatalf("missing pre-REINDEX DROP INDEX CONCURRENTLY:\n%s", joined)
	}
	if !strings.Contains(joined, `REINDEX INDEX CONCURRENTLY "public"."eshu_search_index_terms_p29_pkey"`) {
		t.Fatalf("missing REINDEX INDEX CONCURRENTLY:\n%s", joined)
	}
	lastThree := session.steps[len(session.steps)-3:]
	if !strings.Contains(lastThree[0], "set_config('lock_timeout'") || session.args[len(session.steps)-3][0] != "0" {
		t.Fatalf("expected lock_timeout reset before close, got %q (%v)", lastThree[0], session.args[len(session.steps)-3])
	}
	if !strings.Contains(lastThree[1], "set_config('statement_timeout'") || session.args[len(session.steps)-2][0] != "0" {
		t.Fatalf("expected statement_timeout reset before close, got %q (%v)", lastThree[1], session.args[len(session.steps)-2])
	}
	if lastThree[2] != unlockReindexQuery {
		t.Fatalf("expected pg_advisory_unlock last before close, got %q", lastThree[2])
	}
}

func TestReindexPartitionTaintsOnLockAndUnlockAmbiguities(t *testing.T) {
	t.Parallel()
	t.Run("advisory_try_lock_error_taints_conn", func(t *testing.T) {
		t.Parallel()
		session := &scriptedReindexSession{
			answer: func(_ int, _ context.Context, query string, _ []any) ([][]any, error) {
				if strings.Contains(query, "FROM pg_inherits") && !strings.Contains(query, "pg_index") {
					return [][]any{{"public", "eshu_search_index_terms_p29"}}, nil
				}
				if query == tryReindexLockQuery {
					return nil, errors.New("network drop after grant")
				}
				return nil, nil
			},
		}
		_, err := reindexPartitionWithOpener(context.Background(), func(context.Context) (reindexSession, error) {
			return session, nil
		}, ReindexRequest{Leaf: "eshu_search_index_terms_p29", EstimatedRows: 10})
		if err == nil {
			t.Fatal("expected error on try_lock failure")
		}
		if !session.tainted || !session.closed {
			t.Fatalf("session tainted=%v closed=%v, want both true", session.tainted, session.closed)
		}
	})

	t.Run("advisory_unlock_false_taints_conn", func(t *testing.T) {
		t.Parallel()
		session := &scriptedReindexSession{
			answer: func(_ int, _ context.Context, query string, _ []any) ([][]any, error) {
				switch {
				case strings.Contains(query, "FROM pg_inherits") && !strings.Contains(query, "pg_index"):
					return [][]any{{"public", "eshu_search_index_terms_p29"}}, nil
				case query == tryReindexLockQuery:
					return [][]any{{true}}, nil
				case strings.Contains(query, "idx.indisprimary") && strings.Contains(query, "idx.indisvalid"):
					return [][]any{{"public", "eshu_search_index_terms_p29_pkey"}}, nil
				case strings.Contains(query, "FROM pg_locks"):
					return [][]any{{true}}, nil
				case query == unlockReindexQuery:
					return [][]any{{false}}, nil
				default:
					return nil, nil
				}
			},
		}
		report, err := reindexPartitionWithOpener(context.Background(), func(context.Context) (reindexSession, error) {
			return session, nil
		}, ReindexRequest{Leaf: "eshu_search_index_terms_p29", EstimatedRows: 10})
		if err != nil {
			t.Fatalf("unexpected error on lock_held skip: %v", err)
		}
		if report.Outcome != ReindexOutcomeSkippedLockHeld {
			t.Fatalf("Outcome = %q, want %q", report.Outcome, ReindexOutcomeSkippedLockHeld)
		}
		if !session.tainted || !session.closed {
			t.Fatalf("session tainted=%v closed=%v, want tainted=true closed=true", session.tainted, session.closed)
		}
	})
}

func TestReindexPartitionPostFailureCleanupRunsWithWithoutCancelBeforeUnlock(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	afterReindex := false
	session := &scriptedReindexSession{
		answer: func(_ int, _ context.Context, query string, args []any) ([][]any, error) {
			switch {
			case strings.Contains(query, "FROM pg_inherits") && !strings.Contains(query, "pg_index"):
				return [][]any{{"public", "eshu_search_index_terms_p29"}}, nil
			case query == tryReindexLockQuery:
				return [][]any{{true}}, nil
			case strings.Contains(query, "FROM pg_locks"):
				return [][]any{{false}}, nil
			case strings.Contains(query, "set_config('lock_timeout'"):
				if args[0] != "0" {
					t.Fatalf("lock_timeout = %v, want '0'", args[0])
				}
				return [][]any{{"0"}}, nil
			case strings.Contains(query, "set_config('statement_timeout'"):
				return [][]any{{args[0]}}, nil
			case strings.Contains(query, "NOT idx.indisprimary"):
				if afterReindex {
					return [][]any{{"public", "eshu_search_index_terms_p29_pkey_ccold"}}, nil
				}
				return nil, nil
			case strings.Contains(query, "AND idx.indisprimary") && strings.Contains(query, "AND idx.indisvalid"):
				return [][]any{{"public", "eshu_search_index_terms_p29_pkey"}}, nil
			case strings.Contains(query, "pg_relation_size"):
				return [][]any{{int64(8 << 30)}}, nil
			case query == unlockReindexQuery:
				return [][]any{{true}}, nil
			default:
				return nil, nil
			}
		},
		execErr: func(_ int, _ context.Context, query string, _ []any) error {
			if strings.HasPrefix(query, "REINDEX INDEX CONCURRENTLY") {
				afterReindex = true
				cancel()
				return context.Canceled
			}
			return nil
		},
	}

	report, err := reindexPartitionWithOpener(ctx, func(context.Context) (reindexSession, error) {
		return session, nil
	}, ReindexRequest{Leaf: "eshu_search_index_terms_p29", EstimatedRows: 100})
	if err == nil {
		t.Fatal("expected error from canceled REINDEX")
	}
	if report.Outcome != ReindexOutcomeFailed {
		t.Fatalf("Outcome = %q, want %q", report.Outcome, ReindexOutcomeFailed)
	}
	reindexIdx, dropIdx, unlockIdx := -1, -1, -1
	for i, stmt := range session.steps {
		if strings.HasPrefix(stmt, "REINDEX INDEX CONCURRENTLY") {
			reindexIdx = i
		}
		if strings.Contains(stmt, `DROP INDEX CONCURRENTLY IF EXISTS "public"."eshu_search_index_terms_p29_pkey_ccold"`) {
			dropIdx = i
			if !session.ctxActive[i] {
				t.Fatalf("post-failure DROP INDEX CONCURRENTLY ran with canceled context")
			}
		}
		if stmt == unlockReindexQuery {
			unlockIdx = i
			if !session.ctxActive[i] {
				t.Fatalf("pg_advisory_unlock ran with canceled context")
			}
		}
	}
	if reindexIdx < 0 || dropIdx <= reindexIdx || unlockIdx <= dropIdx {
		t.Fatalf("expected post-failure DROP INDEX CONCURRENTLY after REINDEX and before unlock: reindex=%d drop=%d unlock=%d steps=%v",
			reindexIdx, dropIdx, unlockIdx, session.steps)
	}
}

func TestReindexPartitionZeroRowProbesEmptyVsNonEmpty(t *testing.T) {
	t.Parallel()
	t.Run("non_empty_skips_stale_stats", func(t *testing.T) {
		t.Parallel()
		session := &scriptedReindexSession{
			answer: func(_ int, _ context.Context, query string, _ []any) ([][]any, error) {
				switch {
				case strings.Contains(query, "FROM pg_inherits") && !strings.Contains(query, "pg_index"):
					return [][]any{{"public", "eshu_search_index_terms_p29"}}, nil
				case strings.Contains(query, "SELECT NOT EXISTS"):
					return [][]any{{false}}, nil
				default:
					return nil, nil
				}
			},
		}
		report, err := reindexPartitionWithOpener(context.Background(), func(context.Context) (reindexSession, error) {
			return session, nil
		}, ReindexRequest{Leaf: "eshu_search_index_terms_p29", EstimatedRows: 0})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if report.Outcome != ReindexOutcomeSkippedStaleStats {
			t.Fatalf("Outcome = %q, want %q", report.Outcome, ReindexOutcomeSkippedStaleStats)
		}
		for _, stmt := range session.steps {
			if strings.HasPrefix(stmt, "REINDEX") || stmt == tryReindexLockQuery {
				t.Fatalf("unexpected statement %q on stale stats skip", stmt)
			}
		}
	})

	t.Run("empty_admits_and_reindexes", func(t *testing.T) {
		t.Parallel()
		sizeCalls := 0
		session := &scriptedReindexSession{
			answer: func(_ int, _ context.Context, query string, args []any) ([][]any, error) {
				switch {
				case strings.Contains(query, "FROM pg_inherits") && !strings.Contains(query, "pg_index"):
					return [][]any{{"public", "eshu_search_index_terms_p29"}}, nil
				case strings.Contains(query, "SELECT NOT EXISTS"):
					return [][]any{{true}}, nil
				case query == tryReindexLockQuery:
					return [][]any{{true}}, nil
				case strings.Contains(query, "idx.indisprimary") && strings.Contains(query, "idx.indisvalid"):
					return [][]any{{"public", "eshu_search_index_terms_p29_pkey"}}, nil
				case strings.Contains(query, "FROM pg_locks"):
					return [][]any{{false}}, nil
				case strings.Contains(query, "set_config"):
					return [][]any{{args[0]}}, nil
				case strings.Contains(query, "pg_relation_size"):
					sizeCalls++
					if sizeCalls == 1 {
						return [][]any{{int64(5 << 30)}}, nil
					}
					return [][]any{{int64(8192)}}, nil
				case query == unlockReindexQuery:
					return [][]any{{true}}, nil
				default:
					return nil, nil
				}
			},
		}
		report, err := reindexPartitionWithOpener(context.Background(), func(context.Context) (reindexSession, error) {
			return session, nil
		}, ReindexRequest{Leaf: "eshu_search_index_terms_p29", EstimatedRows: 0})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if report.Outcome != ReindexOutcomeReindexed || report.BytesReclaimed != (5<<30)-8192 {
			t.Fatalf("unexpected report: %+v", report)
		}
	})
}
