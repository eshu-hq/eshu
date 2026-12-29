// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"testing"
)

const migration169Checksum = "28871f0d7b0bc493b3d22949ac475b98129bc3668fe93e1d1409543714a3878b"

func migration169Definition(t *testing.T) Definition {
	t.Helper()
	for _, def := range BootstrapDefinitions() {
		if def.Name == "content_files_generation_id" {
			if got := migrationChecksum(def.SQL); got != migration169Checksum {
				t.Fatalf("migration 169 checksum = %s, want %s", got, migration169Checksum)
			}
			return def
		}
	}
	t.Fatal("migration 169 not found")
	return Definition{}
}

func TestOtherMigrationsRetainSingleStatementCall(t *testing.T) {
	t.Parallel()
	def := Definition{Name: "example", Path: "169_other.sql", SQL: "CREATE TABLE example(id int); INSERT INTO example VALUES (1);"}
	exec := &recordingExecutor{}
	if err := ApplyDefinitions(context.Background(), exec, []Definition{def}); err != nil {
		t.Fatalf("apply unrelated migration: %v", err)
	}
	if len(exec.statements) != 1 || exec.statements[0] != def.SQL {
		t.Fatalf("unrelated migration statements = %v, want one byte-identical call", exec.statements)
	}
}
