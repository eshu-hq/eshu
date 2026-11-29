// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation

// expectedMigration is one embedded migration as the ledger records it.
type expectedMigration struct {
	Path     string
	Checksum string
}

// expectedMigrations is not implemented yet.
var expectedMigrations = func() []expectedMigration { return nil }

// ledgerReadable is not implemented yet.
func ledgerReadable(catalog) bool { return false }

// evaluate is not implemented yet.
func evaluate([]Grant, catalog, []expectedMigration) SchemaReport { return SchemaReport{} }
