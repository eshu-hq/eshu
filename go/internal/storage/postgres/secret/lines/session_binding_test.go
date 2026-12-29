// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package lines

import (
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
	"strings"
	"testing"
)

// TestMigrationTriggersSkipExactlyTheDeferredSession binds the two Go constants
// bootstrap-index sets on its connections to the WHEN clause of migration 138's
// content_files triggers: a rename on either side alone would make the gate
// silently never (or always) fire.
func TestMigrationTriggersSkipExactlyTheDeferredSession(t *testing.T) {
	t.Parallel()

	migration := baselineSQLForTest()
	when := "WHEN ((current_setting('" + SessionSetting + "'::text, true) IS DISTINCT FROM '" + deferredValue + "'::text))"
	for _, trigger := range []string{"content_files_secret_lines_insert", "content_files_secret_lines_update"} {
		start := strings.Index(migration, "TRIGGER "+trigger)
		if start < 0 {
			t.Fatalf("migration 138 does not create %s", trigger)
		}
		end := strings.Index(migration[start:], "EXECUTE FUNCTION")
		if end < 0 || !strings.Contains(migration[start:start+end], when) {
			t.Fatalf("trigger %s lacks %q before EXECUTE FUNCTION", trigger, when)
		}
	}
	if want := "SET eshu.secret_lines_derive = 'deferred'"; DeferredSessionSQL != want {
		t.Fatalf("DeferredSessionSQL = %q, want %q", DeferredSessionSQL, want)
	}
}

// baselineSQLForTest returns the joined v1 baseline SQL (001+002+003).
// Wave 2A squash: tests that asserted on a single pre-squash migration
// file now assert on the final baseline shape instead.
func baselineSQLForTest() string {
	var sb strings.Builder
	for _, def := range migrations.BootstrapDefinitions() {
		sb.WriteString(def.SQL)
		sb.WriteByte('\n')
	}
	return sb.String()
}

// baselineStatementsForTest returns the non-PublicOnly baseline
// statements for exec fixtures that used to stitch minimal schemas from
// individual pre-squash migration files.
func baselineStatementsForTest() []string {
	var out []string
	for _, def := range migrations.BootstrapDefinitions() {
		if !def.PublicOnly {
			out = append(out, def.SQL)
		}
	}
	return out
}
