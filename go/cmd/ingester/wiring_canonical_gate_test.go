// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"testing"

	graphbackpressure "github.com/eshu-hq/eshu/go/internal/graph/pressure"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

type bareIngesterExecutor struct{}

func (bareIngesterExecutor) Execute(context.Context, sourcecypher.Statement) error { return nil }

func TestCanonicalExecutorGatesNeo4jAndPreservesGroupExecutor(t *testing.T) {
	t.Parallel()

	getenv := func(name string) string {
		if name == graphbackpressure.MaxInFlightEnv {
			return "8"
		}
		return ""
	}
	executor := canonicalExecutorForGraphBackend(
		bareIngesterExecutor{},
		0,
		nil,
		nil,
		newIngesterCanonicalGate(getenv, nil),
	)
	if _, gated := executor.(*sourcecypher.BackpressureExecutor); !gated {
		t.Fatalf("gated executor type = %T, want *sourcecypher.BackpressureExecutor", executor)
	}
	if _, ok := executor.(sourcecypher.GroupExecutor); !ok {
		t.Fatalf("gated executor = %T, want a GroupExecutor", executor)
	}
	if _, ok := executor.(sourcecypher.ProbeExecutor); !ok {
		t.Fatalf("gated executor = %T, want a ProbeExecutor", executor)
	}
}

func TestCanonicalExecutorPassthroughWhenGateUnset(t *testing.T) {
	t.Parallel()

	executor := canonicalExecutorForGraphBackend(
		bareIngesterExecutor{},
		0,
		nil,
		nil,
		newIngesterCanonicalGate(func(string) string { return "" }, nil),
	)
	if _, gated := executor.(*sourcecypher.BackpressureExecutor); gated {
		t.Fatalf("unset ceiling: executor is backpressure-gated, want passthrough")
	}
}

func TestCanonicalExecutorGatesViaCanonicalClassEnv(t *testing.T) {
	t.Parallel()

	getenv := func(name string) string {
		if name == graphbackpressure.CanonicalMaxInFlightEnv {
			return "4"
		}
		return ""
	}
	executor := canonicalExecutorForGraphBackend(
		bareIngesterExecutor{},
		0,
		nil,
		nil,
		newIngesterCanonicalGate(getenv, nil),
	)
	if _, gated := executor.(*sourcecypher.BackpressureExecutor); !gated {
		t.Fatalf("canonical-class env: executor = %T, want *sourcecypher.BackpressureExecutor", executor)
	}
}
