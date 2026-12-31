// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package valueflow

import (
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	intentsstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/intents"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// CodeCallIntentWriter preserves the reducer-facing constructor and method
// surface for code-call intent persistence while delegating the atomic storage
// work to the generic shared intent acceptance writer.
type CodeCallIntentWriter = intentsstore.SharedIntentAcceptanceWriter

// NewCodeCallIntentWriter creates a code-call writer backed by the provided
// database handle.
func NewCodeCallIntentWriter(database db.ExecQueryer) *CodeCallIntentWriter {
	return intentsstore.NewSharedIntentAcceptanceWriter(database)
}

// NewCodeCallIntentWriterWithInstruments creates a code-call writer backed by
// the provided database handle and optional metrics instruments.
func NewCodeCallIntentWriterWithInstruments(database db.ExecQueryer, instruments *telemetry.Instruments) *CodeCallIntentWriter {
	return intentsstore.NewSharedIntentAcceptanceWriterWithInstruments(database, instruments)
}
