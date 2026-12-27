// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"github.com/eshu-hq/eshu/go/internal/projector/runtime"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	pgtfstate "github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// newProjectorConfigStateDriftTrigger builds the standalone projector
// queue's config-state-drift runtime trigger with the service's
// backend-caller label (#10102). It is the single construction site
// buildProjectorService uses, so the trigger's overlay canonical reads
// report caller=projector.
func newProjectorConfigStateDriftTrigger(queue runtime.ReducerIntentWriter, database db.ExecQueryer, instruments *telemetry.Instruments) postgres.ConfigStateDriftRuntimeTrigger {
	return postgres.ConfigStateDriftRuntimeTrigger{
		Queue:       queue,
		DB:          database,
		Instruments: instruments,
		Caller:      pgtfstate.TerraformBackendCallerProjector,
	}
}
