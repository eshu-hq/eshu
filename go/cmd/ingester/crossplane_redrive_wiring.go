// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"time"

	factstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/store"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	crossplanestore "github.com/eshu-hq/eshu/go/internal/storage/postgres/crossplane"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// buildIngesterCrossplaneRedriveSweeper constructs the Crossplane cross-scope
// SATISFIED_BY re-drive sweeper (issue #5476) shared by two callers: the live
// post-Ack hook wired into projectorQueue.CrossplaneRedrive in
// buildIngesterProjectorService, and the periodic catch-up loop
// (runCrossplaneRedriveCatchUpLoop) started from main.go when the role
// includes the projector. Both must be wired -- the live hook alone cannot
// recover a sweep that failed partway through its fan-out or whose process
// crashed mid-sweep (see
// crossplanestore.CrossplaneSatisfiedByRedriveSweeper's doc comment). This
// wiring moved here from the retired cmd/projector binary in the Wave 2
// pure-Go core excision.
func buildIngesterCrossplaneRedriveSweeper(
	database db.ExecQueryer,
	instruments *telemetry.Instruments,
) crossplanestore.CrossplaneSatisfiedByRedriveSweeper {
	return crossplanestore.CrossplaneSatisfiedByRedriveSweeper{
		DB:       database,
		State:    crossplanestore.NewCrossplaneRedriveStateStore(database),
		Replayer: reducerqueue.NewReducerQueue(database, "ingester", time.Minute),
		// The delta-base leg (#10094): a claim living only in the base of a
		// delta-active scope is invisible to the active leg.
		DeltaBase:   factstore.NewFactStore(database),
		Owner:       "ingester",
		Instruments: instruments,
	}
}
