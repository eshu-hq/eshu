// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"strings"
	"testing"
)

const (
	publicAdvisoryPolicyMigration     = "254_scanner_public_advisory_policy.sql"
	publicAdvisoryProjectionMigration = "368_scanner_public_advisory_projection.sql"
	publicAdvisoryReconcileHead       = "CREATE OR REPLACE FUNCTION eshu_security.reconcile_public_advisories_v1("
	publicAdvisoryProjectionBegin     = "-- BEGIN #11715 projection"
	publicAdvisoryProjectionEnd       = "-- END #11715 projection"
	publicAdvisoryProjectionCASHead   = "UPDATE public.collector_instances AS instance SET"
	publicAdvisoryFingerprintEdited   = "(value - 'projection')::text"
	publicAdvisoryFingerprintOriginal = "value::text"
	publicAdvisoryReconcileRevoke     = "REVOKE ALL ON FUNCTION eshu_security.reconcile_public_advisories_v1(\n    BIGINT,BIGINT,JSONB,BIGINT,UUID) FROM PUBLIC;\n"
)

func migrationSQL(t *testing.T, filename string) string {
	t.Helper()
	for _, def := range BootstrapDefinitions() {
		if strings.HasSuffix(def.Path, "/"+filename) {
			return def.SQL
		}
	}
	t.Fatalf("migration %s is not embedded", filename)
	return ""
}

// reconcileFunctionText returns the one reconcile function definition in sql,
// from CREATE OR REPLACE through the closing $$;.
func reconcileFunctionText(t *testing.T, filename, sql string) string {
	t.Helper()
	if strings.Count(sql, publicAdvisoryReconcileHead) != 1 {
		t.Fatalf("%s defines the reconcile function %d times, want once", filename, strings.Count(sql, publicAdvisoryReconcileHead))
	}
	start := strings.Index(sql, publicAdvisoryReconcileHead)
	end := strings.Index(sql[start:], "\n$$;\n")
	if end < 0 {
		t.Fatalf("%s: reconcile function has no closing $$;", filename)
	}
	return sql[start : start+end+len("\n$$;\n")]
}

// projectionBlocks splits the 368 function into the text outside the marked
// edits and the marked blocks themselves.
func projectionBlocks(t *testing.T, function string) (string, []string) {
	t.Helper()
	var outside strings.Builder
	var blocks []string
	var block *strings.Builder
	for _, line := range strings.SplitAfter(function, "\n") {
		switch strings.TrimSpace(line) {
		case publicAdvisoryProjectionBegin:
			if block != nil {
				t.Fatal("nested projection marker")
			}
			block = &strings.Builder{}
			continue
		case publicAdvisoryProjectionEnd:
			if block == nil {
				t.Fatal("projection end marker without a begin")
			}
			blocks = append(blocks, block.String())
			block = nil
			continue
		}
		if block != nil {
			block.WriteString(line)
		} else {
			outside.WriteString(line)
		}
	}
	if block != nil {
		t.Fatal("projection begin marker without an end")
	}
	return outside.String(), blocks
}

// dedent drops each line's leading spaces so a statement compares equal at
// two nesting depths.
func dedent(text string) string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimLeft(line, " ")
	}
	return strings.Join(lines, "\n")
}

// projectionCompareAndSets returns each projection compare-and-set statement
// inside the marked blocks, from its UPDATE line through the terminating ;.
func projectionCompareAndSets(blocks []string) []string {
	var statements []string
	for _, block := range blocks {
		rest := block
		for {
			start := strings.Index(rest, publicAdvisoryProjectionCASHead)
			if start < 0 {
				break
			}
			end := strings.Index(rest[start:], ";\n")
			if end < 0 {
				break
			}
			statements = append(statements, dedent(rest[start:start+end+1]))
			rest = rest[start+end+1:]
		}
	}
	return statements
}
