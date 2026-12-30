// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"sync"
	"testing"

	graphbackpressure "github.com/eshu-hq/eshu/go/internal/graph/pressure"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	canonicalwriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/canonical/writer"
)

type probeCapableBootstrapExecutor struct {
	mu         sync.Mutex
	probeCalls []sourcecypher.Statement
	probeFound bool
}

func (e *probeCapableBootstrapExecutor) Execute(context.Context, sourcecypher.Statement) error {
	return nil
}

func (e *probeCapableBootstrapExecutor) ExecuteGroup(context.Context, []sourcecypher.Statement) error {
	return nil
}

func (e *probeCapableBootstrapExecutor) ExecuteProbe(_ context.Context, stmt sourcecypher.Statement) (bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.probeCalls = append(e.probeCalls, stmt)
	return e.probeFound, nil
}

func TestBootstrapCanonicalExecutorForwardsExecuteProbe(t *testing.T) {
	t.Parallel()

	raw := &probeCapableBootstrapExecutor{probeFound: true}
	getenv := func(name string) string {
		if name == graphbackpressure.CanonicalMaxInFlightEnv {
			return "4"
		}
		return ""
	}
	gate := newBootstrapCanonicalGate(getenv, nil)
	composed, err := bootstrapCanonicalExecutorForGraphBackend(
		raw,
		getenv,
		nil,
		nil,
		gate,
	)
	if err != nil {
		t.Fatalf("bootstrapCanonicalExecutorForGraphBackend() error = %v", err)
	}

	writer := canonicalwriter.NewCanonicalNodeWriter(composed, 0, nil)
	present, err := writer.HasLiveRepository(context.Background(), "repository:r_1")
	if err != nil {
		t.Fatalf("HasLiveRepository() error = %v, want nil", err)
	}
	if !present {
		t.Fatal("HasLiveRepository() = false, want true")
	}
	raw.mu.Lock()
	defer raw.mu.Unlock()
	if len(raw.probeCalls) != 1 {
		t.Fatalf("raw probeCalls = %d, want 1", len(raw.probeCalls))
	}
	if got := raw.probeCalls[0].Parameters["repo_id"]; got != "repository:r_1" {
		t.Fatalf("probe repo_id = %v, want repository:r_1", got)
	}
}

func TestBootstrapNeo4jExecutorExecuteProbeRequiresDriver(t *testing.T) {
	t.Parallel()

	found, err := (bootstrapNeo4jExecutor{}).ExecuteProbe(context.Background(), sourcecypher.Statement{Cypher: "RETURN 1"})
	if err == nil || found {
		t.Fatalf("ExecuteProbe(nil driver) = (%v, %v), want (false, error)", found, err)
	}
}
