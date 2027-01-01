// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

var supplyChainImpactCanonicalKeyArgs = pgshared.SupplyChainImpactCanonicalKeyArgs

// factRecordSchemaSourceForTest reads the kernel fact_records Go source files
// so static index-name assertions still inspect the shipped DDL constants
// after the FactStore move. This is raw Go source text, never executable SQL.
var factRecordSchemaSourceForTest = func() string {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		panic("runtime.Caller failed")
	}
	root := filepath.Join(filepath.Dir(file), "..", "..")
	var b strings.Builder
	for _, name := range []string{"schema_fact_records.go", "schema_fact_records_indexes.go"} {
		body, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			panic(err)
		}
		b.Write(body)
		b.WriteByte('\n')
	}
	return b.String()
}()

func factIDs(envelopes []facts.Envelope) []string {
	ids := make([]string, 0, len(envelopes))
	for _, envelope := range envelopes {
		ids = append(ids, envelope.FactID)
	}
	return ids
}

func statementContainsGoSource(stmt string) bool {
	for _, token := range []string{"// SPDX-License-Identifier:", "\npackage postgres\n", "const factRecordSchemaSQL"} {
		if strings.Contains(stmt, token) {
			return true
		}
	}
	return false
}

// TestFactCrossBatchFencingSchemaStatementsAreExecutableSQL is the hermetic
// regression guard for #13798: openFactCrossBatchFencingSchema must only pass
// executable SQL migrations, never raw Go source files.
func TestFactCrossBatchFencingSchemaStatementsAreExecutableSQL(t *testing.T) {
	t.Parallel()

	stmts := factCrossBatchFencingSchemaStatements()
	if len(stmts) == 0 {
		t.Fatal("factCrossBatchFencingSchemaStatements() returned 0 statements")
	}
	for i, stmt := range stmts {
		if statementContainsGoSource(stmt) {
			t.Fatalf("factCrossBatchFencingSchemaStatements()[%d] contains raw Go source instead of executable SQL", i)
		}
	}
	if !statementContainsGoSource(factRecordSchemaSourceForTest) {
		t.Fatal("seeded-RED: statementContainsGoSource must reject factRecordSchemaSourceForTest")
	}
}
