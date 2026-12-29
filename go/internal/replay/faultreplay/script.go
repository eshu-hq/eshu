// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package faultreplay

import (
	"fmt"

	faultscript "github.com/eshu-hq/eshu/go/internal/storage/cypher/fault/script"
)

// CurrentVersion is the only fault-script schema version this package parses.
// Owned by go/internal/storage/cypher/fault/script and re-exported here for
// hermetic fault-replay callers.
const CurrentVersion = faultscript.CurrentVersion

// Fault kind identifiers owned by go/internal/storage/cypher/fault/script and
// re-exported here for hermetic fault-replay callers.
const (
	KindKillWorkerAfterClaim             = faultscript.KindKillWorkerAfterClaim
	KindExpireLeaseMidHandler            = faultscript.KindExpireLeaseMidHandler
	KindFailGraphWriteOnceThenSucceed    = faultscript.KindFailGraphWriteOnceThenSucceed
	KindRestartBackendBetweenPhaseGroups = faultscript.KindRestartBackendBetweenPhaseGroups
	KindFailTerminal                     = faultscript.KindFailTerminal
	KindHoldStatementBeforeDelegation    = faultscript.KindHoldStatementBeforeDelegation
)

// Lane identifiers for FaultOp.Target.Lane on
// fail-graph-write-once-then-succeed, owned by
// go/internal/storage/cypher/fault/script.
const (
	LaneExecutorRetry = faultscript.LaneExecutorRetry
	LaneQueueRetry    = faultscript.LaneQueueRetry
)

// Fault-script schema types owned by go/internal/storage/cypher/fault/script
// and aliased here so faultreplay callers share the exact same types without
// duplicating schema definitions.
type (
	Script  = faultscript.Script
	FaultOp = faultscript.FaultOp
	Trigger = faultscript.Trigger
	Target  = faultscript.Target
)

// Parse decodes fault-script JSON bytes into a validated Script.
func Parse(data []byte) (Script, error) {
	s, err := faultscript.Parse(data)
	if err != nil {
		return Script{}, fmt.Errorf("faultreplay: %w", err)
	}
	return s, nil
}

// Load reads a fault script from path and parses it with Parse.
func Load(path string) (Script, error) {
	s, err := faultscript.Load(path)
	if err != nil {
		return Script{}, fmt.Errorf("faultreplay: %w", err)
	}
	return s, nil
}
