// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

// migrationFile reads one shipped migration's SQL bytes.
func migrationFile(t *testing.T, name string) string {
	t.Helper()
	_, here, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate this test file")
	}
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(here), "migrations", name))
	if err != nil {
		t.Fatalf("read migration %s: %v", name, err)
	}
	return string(raw)
}

// triggerWhenClause extracts the WHEN (...) block of the named trigger
// creation from migration SQL, normalized for comparison.
func triggerWhenClause(t *testing.T, sql, trigger string) string {
	t.Helper()
	pattern := regexp.MustCompile(`(?is)CREATE TRIGGER ` + trigger + `\s+(.*?)\s*EXECUTE FUNCTION`)
	match := pattern.FindStringSubmatch(sql)
	if match == nil {
		t.Fatalf("trigger %s creation not found", trigger)
	}
	fields := strings.Fields(match[1])
	return strings.Join(fields, " ")
}
