// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"testing"
	"time"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

func TestLoadProjectorRetryInjectorBuildsInjectorFromEnv(t *testing.T) {
	t.Parallel()

	injector, err := loadProjectorRetryInjector(func(name string) string {
		if name == "ESHU_PROJECTOR_RETRY_ONCE_SCOPE_GENERATION" {
			return "scope-123:generation-456"
		}
		return ""
	})
	if err != nil {
		t.Fatalf("loadProjectorRetryInjector() error = %v, want nil", err)
	}
	if injector == nil {
		t.Fatal("loadProjectorRetryInjector() = nil, want injector")
	}
}

func TestLoadProjectorRetryInjectorReturnsNilWhenUnset(t *testing.T) {
	t.Parallel()

	injector, err := loadProjectorRetryInjector(func(string) string { return "" })
	if err != nil {
		t.Fatalf("loadProjectorRetryInjector() error = %v, want nil", err)
	}
	if injector != nil {
		t.Fatalf("loadProjectorRetryInjector() = %T, want nil", injector)
	}
}

func TestLoadProjectorRetryPolicyReadsSharedRetryConfig(t *testing.T) {
	t.Parallel()

	cfg, err := loadProjectorRetryPolicy(func(name string) string {
		switch name {
		case "ESHU_PROJECTOR_MAX_ATTEMPTS":
			return "4"
		case "ESHU_PROJECTOR_RETRY_DELAY":
			return "42s"
		default:
			return ""
		}
	})
	if err != nil {
		t.Fatalf("loadProjectorRetryPolicy() error = %v, want nil", err)
	}
	if got, want := cfg.MaxAttempts, 4; got != want {
		t.Fatalf("MaxAttempts = %d, want %d", got, want)
	}
	if got, want := cfg.RetryDelay.Seconds(), 42.0; got != want {
		t.Fatalf("RetryDelay = %v, want 42s", cfg.RetryDelay)
	}
}

// TestProjectorCanonicalExecutorBoundsUnsetNeo4jGroupedWrites pins that an
// unset Neo4j timeout wraps the grouped projector executor in the #7471
// default bound, while an explicit zero keeps it unwrapped.
func TestProjectorCanonicalExecutorBoundsUnsetNeo4jGroupedWrites(t *testing.T) {
	t.Parallel()

	build := func(raw string) sourcecypher.Executor {
		getenv := func(key string) string {
			if key == "ESHU_CANONICAL_WRITE_TIMEOUT" {
				return raw
			}
			return ""
		}
		return projectorCanonicalExecutorForGraphBackend(
			&projectorRetryRecordingExecutor{},
			getenv,
			nil,
			nil,
			nil, // no capture session: passthrough
		)
	}
	t.Run("unset wraps with default", func(t *testing.T) {
		t.Parallel()
		executor := build("")
		bounded, ok := executor.(sourcecypher.TimeoutExecutor)
		if !ok {
			t.Fatalf("executor = %T, want sourcecypher.TimeoutExecutor", executor)
		}
		if bounded.Timeout != 300*time.Second {
			t.Fatalf("timeout = %s, want %s", bounded.Timeout, 300*time.Second)
		}
		if _, ok := executor.(sourcecypher.GroupExecutor); !ok {
			t.Fatal("Neo4j projector executor does not expose grouped writes")
		}
	})
	t.Run("explicit zero stays unwrapped", func(t *testing.T) {
		t.Parallel()
		executor := build("0s")
		if _, ok := executor.(sourcecypher.TimeoutExecutor); ok {
			t.Fatal("Neo4j projector executor unexpectedly uses timeout wrapper")
		}
		if _, ok := executor.(sourcecypher.GroupExecutor); !ok {
			t.Fatal("Neo4j projector executor does not expose grouped writes")
		}
	})
}

type projectorRetryRecordingExecutor struct {
	failures   int
	err        error
	groupCalls int
}

func (e *projectorRetryRecordingExecutor) Execute(context.Context, sourcecypher.Statement) error {
	return nil
}

func (e *projectorRetryRecordingExecutor) ExecuteGroup(context.Context, []sourcecypher.Statement) error {
	e.groupCalls++
	if e.failures <= 0 {
		return nil
	}
	e.failures--
	return e.err
}
