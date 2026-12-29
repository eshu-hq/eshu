// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"testing"
)

// searchIndexTermsAutovacuumDefinition returns the shipped definition,
// failing the test when the migration is missing.
func searchIndexTermsAutovacuumDefinition(t *testing.T) Definition {
	t.Helper()
	for _, def := range BootstrapDefinitions() {
		if def.Name == "search_index_terms_autovacuum_reloptions" {
			return def
		}
	}
	t.Fatalf("BootstrapDefinitions() has no %q migration", "search_index_terms_autovacuum_reloptions")
	return Definition{}
}
