// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"strings"
	"testing"
)

// supplyChainReadModelsSQL returns migration 497's SQL with comments removed
// and whitespace collapsed, or fails the test when the migration is absent.
func supplyChainReadModelsSQL(t *testing.T) string {
	t.Helper()
	for _, def := range BootstrapDefinitions() {
		if def.Name != "supply_chain_read_models" {
			continue
		}
		code := strings.TrimSpace(sqlLineCommentPattern.ReplaceAllString(def.SQL, ""))
		code = sqlWhitespacePattern.ReplaceAllString(code, " ")
		code = strings.ReplaceAll(code, "( ", "(")
		return strings.ReplaceAll(code, " )", ")")
	}
	t.Fatal("BootstrapDefinitions() has no supply_chain_read_models migration")
	return ""
}
