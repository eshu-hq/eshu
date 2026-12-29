// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"strings"
	"testing"
)

// supplyChainReadModelsSQL returns the v1 baseline SQL with comments removed
// and whitespace collapsed, or fails the test when the baseline is absent.
// Wave 2A squashed pre-squash migration 497 (supply_chain_read_models) into
// 001_baseline.sql; the pinned contract below reads the final catalog shape
// from there instead of the retired per-file migration.
func supplyChainReadModelsSQL(t *testing.T) string {
	t.Helper()
	for _, def := range BootstrapDefinitions() {
		if def.Path != BaselinePath {
			continue
		}
		code := strings.TrimSpace(sqlLineCommentPattern.ReplaceAllString(def.SQL, ""))
		code = sqlWhitespacePattern.ReplaceAllString(code, " ")
		code = strings.ReplaceAll(code, "( ", "(")
		return strings.ReplaceAll(code, " )", ")")
	}
	t.Fatal("BootstrapDefinitions() has no 001 baseline")
	return ""
}

// TestSecurityScanningAlertsCurrentHasNoRawSecretColumn locks the
// metadata-only invariant: no column of security_scanning_alerts_current may
// be named for a raw secret value, a matched snippet, or free text. Restored
// against 001_baseline.sql after the Wave 2A squash retired migration 497.
func TestSecurityScanningAlertsCurrentHasNoRawSecretColumn(t *testing.T) {
	t.Parallel()

	code := supplyChainReadModelsSQL(t)
	start := strings.Index(code, "CREATE TABLE IF NOT EXISTS security_scanning_alerts_current (")
	if start < 0 {
		t.Fatal("security_scanning_alerts_current table missing")
	}
	rest := code[start:]
	end := strings.Index(rest, ");")
	if end < 0 {
		t.Fatal("security_scanning_alerts_current table has no closing paren")
	}
	table := strings.ToLower(rest[:end])
	for _, forbidden := range []string{
		" secret ", " secret_value ", " raw_secret ", " snippet ", " match ",
		" matched_secret ", " token ", " plaintext ", " value ", " resolution_comment ",
		" message ", " excerpt ", " context ",
	} {
		if strings.Contains(table, forbidden) {
			t.Errorf("security_scanning_alerts_current must not declare a %q column", strings.TrimSpace(forbidden))
		}
	}
	// Positive control: the metadata columns are present.
	for _, want := range []string{" secret_type text", " validity text", " resolution text"} {
		if !strings.Contains(table, want) {
			t.Errorf("security_scanning_alerts_current missing metadata column %q", strings.TrimSpace(want))
		}
	}
}
