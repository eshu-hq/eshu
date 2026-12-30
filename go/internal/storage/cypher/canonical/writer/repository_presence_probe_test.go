// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package writer

import (
	"context"
	"errors"
	"strings"
	"testing"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

type repoPresenceProbeExecutor struct {
	found bool
	err   error
	stmts []sourcecypher.Statement
}

func (e *repoPresenceProbeExecutor) Execute(_ context.Context, _ sourcecypher.Statement) error {
	return nil
}

func (e *repoPresenceProbeExecutor) ExecuteProbe(_ context.Context, stmt sourcecypher.Statement) (bool, error) {
	e.stmts = append(e.stmts, stmt)
	return e.found, e.err
}

type writeOnlyRepoExecutor struct{}

func (writeOnlyRepoExecutor) Execute(_ context.Context, _ sourcecypher.Statement) error {
	return nil
}

func TestCanonicalNodeWriterHasLiveRepository(t *testing.T) {
	t.Parallel()

	t.Run("probe present returns true and uses indexed Repository anchor", func(t *testing.T) {
		t.Parallel()
		exec := &repoPresenceProbeExecutor{found: true}
		w := NewCanonicalNodeWriter(exec, 50, nil)
		present, err := w.HasLiveRepository(context.Background(), "repository:r_1")
		if err != nil || !present {
			t.Fatalf("HasLiveRepository() = (%v, %v), want (true, nil)", present, err)
		}
		if len(exec.stmts) != 1 || !strings.Contains(exec.stmts[0].Cypher, "MATCH (r:Repository {id: $repo_id})") {
			t.Fatalf("probe statements = %+v, want indexed Repository match", exec.stmts)
		}
	})

	t.Run("probe absent returns false", func(t *testing.T) {
		t.Parallel()
		exec := &repoPresenceProbeExecutor{found: false}
		w := NewCanonicalNodeWriter(exec, 50, nil)
		present, err := w.HasLiveRepository(context.Background(), "repository:r_1")
		if err != nil || present {
			t.Fatalf("HasLiveRepository() = (%v, %v), want (false, nil)", present, err)
		}
	})

	t.Run("probe error propagates", func(t *testing.T) {
		t.Parallel()
		sentinel := errors.New("neo4j down")
		exec := &repoPresenceProbeExecutor{err: sentinel}
		w := NewCanonicalNodeWriter(exec, 50, nil)
		if _, err := w.HasLiveRepository(context.Background(), "repository:r_1"); !errors.Is(err, sentinel) {
			t.Fatalf("HasLiveRepository() err = %v, want %v", err, sentinel)
		}
	})

	t.Run("non-probe executor or blank repoID defaults to true", func(t *testing.T) {
		t.Parallel()
		w := NewCanonicalNodeWriter(writeOnlyRepoExecutor{}, 50, nil)
		if present, err := w.HasLiveRepository(context.Background(), "repository:r_1"); err != nil || !present {
			t.Fatalf("write-only HasLiveRepository() = (%v, %v), want (true, nil)", present, err)
		}
		exec := &repoPresenceProbeExecutor{found: false}
		w2 := NewCanonicalNodeWriter(exec, 50, nil)
		if present, err := w2.HasLiveRepository(context.Background(), "   "); err != nil || !present || len(exec.stmts) != 0 {
			t.Fatalf("blank repoID HasLiveRepository() = (%v, %v, calls=%d), want (true, nil, 0)", present, err, len(exec.stmts))
		}
	})
}
