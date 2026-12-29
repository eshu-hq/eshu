// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"testing"
)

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
