// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import "github.com/eshu-hq/eshu/go/internal/storage/postgres/intents"

// Compatibility aliases for the shared intents, acceptance, and unroutable
// stores moved to go/internal/storage/postgres/intents.
type (
	// SharedIntentFilter aliases intents.SharedIntentFilter.
	SharedIntentFilter = intents.SharedIntentFilter
	// SharedIntentStore aliases intents.SharedIntentStore.
	SharedIntentStore = intents.SharedIntentStore
	// SharedIntentAcceptanceWriter aliases intents.SharedIntentAcceptanceWriter.
	SharedIntentAcceptanceWriter = intents.SharedIntentAcceptanceWriter
	// SharedProjectionAcceptance aliases intents.SharedProjectionAcceptance.
	SharedProjectionAcceptance = intents.SharedProjectionAcceptance
	// SharedProjectionAcceptanceStore aliases intents.SharedProjectionAcceptanceStore.
	SharedProjectionAcceptanceStore = intents.SharedProjectionAcceptanceStore
	// SharedProjectionUnroutableIntentStore aliases intents.SharedProjectionUnroutableIntentStore.
	SharedProjectionUnroutableIntentStore = intents.SharedProjectionUnroutableIntentStore
)

// Compatibility constructor and schema SQL aliases for intents.
var (
	// NewSharedIntentStore aliases intents.NewSharedIntentStore.
	NewSharedIntentStore = intents.NewSharedIntentStore
	// SharedIntentSchemaSQL aliases intents.SharedIntentSchemaSQL.
	SharedIntentSchemaSQL = intents.SharedIntentSchemaSQL
	// NewSharedIntentAcceptanceWriter aliases intents.NewSharedIntentAcceptanceWriter.
	NewSharedIntentAcceptanceWriter = intents.NewSharedIntentAcceptanceWriter
	// NewSharedIntentAcceptanceWriterWithInstruments aliases intents.NewSharedIntentAcceptanceWriterWithInstruments.
	NewSharedIntentAcceptanceWriterWithInstruments = intents.NewSharedIntentAcceptanceWriterWithInstruments
	// NewSharedProjectionAcceptanceStore aliases intents.NewSharedProjectionAcceptanceStore.
	NewSharedProjectionAcceptanceStore = intents.NewSharedProjectionAcceptanceStore
	// SharedProjectionAcceptanceSchemaSQL aliases intents.SharedProjectionAcceptanceSchemaSQL.
	SharedProjectionAcceptanceSchemaSQL = intents.SharedProjectionAcceptanceSchemaSQL
	// NewSharedProjectionUnroutableIntentStore aliases intents.NewSharedProjectionUnroutableIntentStore.
	NewSharedProjectionUnroutableIntentStore = intents.NewSharedProjectionUnroutableIntentStore
	// SharedProjectionUnroutableIntentSchemaSQL aliases intents.SharedProjectionUnroutableIntentSchemaSQL.
	SharedProjectionUnroutableIntentSchemaSQL = intents.SharedProjectionUnroutableIntentSchemaSQL
)
