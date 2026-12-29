// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"strings"
	"testing"
)

const (
	goal5WorkItemsVaultMigration = "goal5_work_items_and_vault_inventory_current"
	goal5GCPIAMBindingsMigration = "goal5_gcp_iam_bindings_current"
)

// goal5ReadModelsSQL returns the named migration's SQL with comments removed
// and whitespace collapsed, or fails the test when the migration is absent.
func goal5ReadModelsSQL(t *testing.T, name string) string {
	t.Helper()
	for _, def := range BootstrapDefinitions() {
		if def.Name != name {
			continue
		}
		code := strings.TrimSpace(sqlLineCommentPattern.ReplaceAllString(def.SQL, ""))
		code = sqlWhitespacePattern.ReplaceAllString(code, " ")
		code = strings.ReplaceAll(code, "( ", "(")
		return strings.ReplaceAll(code, " )", ")")
	}
	t.Fatalf("BootstrapDefinitions() has no %s migration", name)
	return ""
}
