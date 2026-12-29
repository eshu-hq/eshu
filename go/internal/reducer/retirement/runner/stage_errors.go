// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runner

import (
	"context"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/contract/clock"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// Bounded stage names and outcomes on the runner stage counter. Later
// slices add graph_retract, census, purge, and finalize stages.
const (
	StageQuiesce      = "quiesce"
	StageBarrier      = "barrier"
	StageGraphRetract = "graph_retract"
	StageCensus       = "census"
	StagePurge        = "purge"

	stageOutcomeAdvanced = "advanced"
	stageOutcomeParked   = "parked"
	stageOutcomeFailed   = "failed"
	stageOutcomeError    = "error"

	defaultStageBackoff = 30 * time.Second
)

// ParkError asks RunOnce to park the tombstone blocked with Reason until
// NextAttemptAt. A stage returns it instead of calling Store.Park itself:
// RunOnce stops the heartbeat goroutine before the park write, so a
// designed release can never race a heartbeat into a false lease_lost.
// Reason must come from the tombstone's closed blocked_reason set.
type ParkError struct {
	Reason        string
	NextAttemptAt time.Time
	Detail        string
}

func (e *ParkError) Error() string {
	if e.Detail != "" {
		return fmt.Sprintf("repository retirement park %s: %s", e.Reason, e.Detail)
	}
	return fmt.Sprintf("repository retirement park %s", e.Reason)
}

// FailError asks RunOnce to fail the tombstone closed with FailureClass
// and Details. Like ParkError it is returned, never written by the stage,
// so the heartbeat is already stopped when the fail write runs.
type FailError struct {
	FailureClass string
	Details      []byte
	Cause        error
}

func (e *FailError) Error() string {
	if e.Cause != nil {
		return fmt.Sprintf("repository retirement fail %s: %v", e.FailureClass, e.Cause)
	}
	return fmt.Sprintf("repository retirement fail %s", e.FailureClass)
}

// Unwrap returns the causal error, when the stage recorded one.
func (e *FailError) Unwrap() error { return e.Cause }

// stageClock reads stage wall time through the injected clock seam.
type stageClock struct{ clock clock.Clock }

func (c stageClock) now() time.Time {
	if c.clock != nil {
		return c.clock.Now()
	}
	return clock.System().Now()
}

// stageBackoff resolves a stage park backoff, defaulting non-positive
// values so a zero-value stage still reschedules in the future.
func stageBackoff(d time.Duration) time.Duration {
	if d <= 0 {
		return defaultStageBackoff
	}
	return d
}

// recordStage counts one stage execution outcome. Nil instruments record
// nothing, matching the claim and heartbeat counters.
func recordStage(ctx context.Context, inst *telemetry.Instruments, stage, outcome string) {
	if inst != nil && inst.RepositoryRetirementRunnerStages != nil {
		inst.RepositoryRetirementRunnerStages.Add(ctx, 1, metric.WithAttributes(
			attribute.String("stage", stage), attribute.String("outcome", outcome)))
	}
}
