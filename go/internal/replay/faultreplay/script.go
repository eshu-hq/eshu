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

// Script aliases faultscript.Script so faultreplay callers share the core
// fault-script schema owned by go/internal/storage/cypher/fault/script.
type Script = faultscript.Script

// FaultOp aliases faultscript.FaultOp from go/internal/storage/cypher/fault/script.
type FaultOp = faultscript.FaultOp

// Trigger aliases faultscript.Trigger from go/internal/storage/cypher/fault/script.
type Trigger = faultscript.Trigger

// Target aliases faultscript.Target from go/internal/storage/cypher/fault/script.
type Target = faultscript.Target

// Parse decodes fault-script JSON bytes into a validated Script.
func Parse(data []byte) (Script, error) {
	s, err := faultscript.Parse(data)
	if err != nil {
		return Script{}, fmt.Errorf("faultreplay: %w", err)
	}
	return s, nil
}

// Load reads a fault script from path and delegates decoding to faultscript.Load.
func Load(path string) (Script, error) {
	s, err := faultscript.Load(path)
	if err != nil {
		return Script{}, fmt.Errorf("faultreplay: %w", err)
	}
	return s, nil
}
