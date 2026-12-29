// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"strings"
	"testing"
)

func TestBootstrapDefinitionsDoNotBundleConcurrentIndexStatements(t *testing.T) {
	t.Parallel()

	for _, definition := range BootstrapDefinitions() {
		if count := strings.Count(definition.SQL, "CREATE INDEX CONCURRENTLY"); count > 1 {
			t.Errorf(
				"bootstrap definition %q bundles %d concurrent indexes in one ExecContext call; want at most 1",
				definition.Name,
				count,
			)
		}
	}
}
