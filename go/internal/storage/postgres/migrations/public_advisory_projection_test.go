// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"regexp"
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

// TestPublicAdvisoryProjectionMigrationOnlyAddsMarkedEdits is the drift guard
// for migration 368 (#11715): it copies a 220-line SECURITY DEFINER body, so
// stripping the marked projection edits and restoring the fingerprint
// expression must give back the 254 function byte for byte.
func TestPublicAdvisoryProjectionMigrationOnlyAddsMarkedEdits(t *testing.T) {
	t.Parallel()

	original := reconcileFunctionText(t, publicAdvisoryPolicyMigration, migrationSQL(t, publicAdvisoryPolicyMigration))
	replaced := reconcileFunctionText(t, publicAdvisoryProjectionMigration, migrationSQL(t, publicAdvisoryProjectionMigration))
	outside, blocks := projectionBlocks(t, replaced)
	if len(blocks) != 4 {
		t.Fatalf("marked projection blocks = %d, want 4 (declare, shape guard, fast path, slow path)", len(blocks))
	}
	if strings.Count(outside, publicAdvisoryFingerprintEdited) != 1 {
		t.Fatalf("fingerprint edit appears %d times outside the marked blocks, want once", strings.Count(outside, publicAdvisoryFingerprintEdited))
	}
	restored := strings.Replace(outside, publicAdvisoryFingerprintEdited, publicAdvisoryFingerprintOriginal, 1)
	if restored != original {
		t.Fatalf("368 minus its marked edits differs from the 254 function:\n--- 368 restored\n%s\n--- 254\n%s", restored, original)
	}
}

// TestPublicAdvisoryProjectionCompareAndSetIsOneStatement pins that the fast
// path and the slow path run the same compare-and-set, apart from
// indentation, and that it keeps both guards: not current, and the stored
// configuration hashes to the digest Go sent.
func TestPublicAdvisoryProjectionCompareAndSetIsOneStatement(t *testing.T) {
	t.Parallel()

	_, blocks := projectionBlocks(t, reconcileFunctionText(t, publicAdvisoryProjectionMigration, migrationSQL(t, publicAdvisoryProjectionMigration)))
	statements := projectionCompareAndSets(blocks)
	if len(statements) != 2 {
		t.Fatalf("projection compare-and-sets = %d, want 2 (fast path and slow path)", len(statements))
	}
	if statements[0] != statements[1] {
		t.Fatalf("fast-path and slow-path compare-and-sets differ:\n%s\n---\n%s", statements[0], statements[1])
	}
	for _, want := range []string{
		"WHERE instance.instance_id=v_instance_id",
		"AND NOT instance.projection_current",
		"AND public.collector_instance_configuration_sha256(instance.configuration)\n=decode(v_projection->>'source_sha256','hex');",
	} {
		if !strings.Contains(statements[0], want) {
			t.Fatalf("compare-and-set lacks %q:\n%s", want, statements[0])
		}
	}
}

// TestPublicAdvisoryProjectionMigrationHoldsNoDerivation pins the 368 scope:
// SQL stores what Go sent, so it reads no scan_interval key and names no
// projection version literal, and the file grants nothing and touches no
// table or inventory row.
func TestPublicAdvisoryProjectionMigrationHoldsNoDerivation(t *testing.T) {
	t.Parallel()

	sql := migrationSQL(t, publicAdvisoryProjectionMigration)
	function := reconcileFunctionText(t, publicAdvisoryProjectionMigration, sql)
	for _, forbidden := range []*regexp.Regexp{
		regexp.MustCompile(`'scan_interval'`),
		regexp.MustCompile(`(?i)projection_version\s*(=|IS\s+NOT\s+DISTINCT\s+FROM)\s*[0-9]`),
		regexp.MustCompile(`(?i)'version'\)::INTEGER\s*(=|<>)`),
		regexp.MustCompile(`(?i)schema_version`),
	} {
		if forbidden.MatchString(function) {
			t.Fatalf("368 function matches %s; the derivation and its version belong to Go", forbidden)
		}
	}
	statements := strings.TrimSpace(strings.Replace(strings.Replace(sql, function, "", 1), publicAdvisoryReconcileRevoke, "", 1))
	for _, line := range strings.Split(statements, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" && !strings.HasPrefix(trimmed, "--") {
			t.Fatalf("368 holds a statement beyond the function and its REVOKE: %q", trimmed)
		}
	}
	if !strings.HasSuffix(sql, publicAdvisoryReconcileRevoke) {
		t.Fatal("368 does not end with the 254 REVOKE ALL ... FROM PUBLIC")
	}
}
