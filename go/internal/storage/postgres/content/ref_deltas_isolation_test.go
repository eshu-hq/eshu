// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package content

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
)

// TestRefDeltaGuardCatchesPlantedCanonicalWrite is the seeded-violation RED
// half of the guard: a planted write to content_files must fail the guard
// and name the table. If this test ever goes green on a planted violation,
// the guard in assertRefDeltaStatementsNeverWriteCanonical is broken.
func TestRefDeltaGuardCatchesPlantedCanonicalWrite(t *testing.T) {
	t.Parallel()

	planted := []string{
		"DELETE FROM content_files WHERE repo_id = 'repo-1'",
	}
	err := assertRefDeltaStatementsNeverWriteCanonical(planted)
	if err == nil {
		t.Fatal("guard = nil, want an error for a planted canonical write")
	}
	if !strings.Contains(err.Error(), "content_files") {
		t.Fatalf("error %v does not name the canonical table", err)
	}
}

// TestRefDeltaGuardCatchesPlantedCanonicalUpsert plants every canonical
// write shape the guard claims (plain, schema-qualified, and ONLY forms) so
// the guard cannot pass on verb coverage it does not have. Each shape gets
// its own guard call: the guard reports only the first match in a slice, so
// sharing one slice would leave every shape after the first unproven.
func TestRefDeltaGuardCatchesPlantedCanonicalUpsert(t *testing.T) {
	t.Parallel()

	planted := map[string]string{
		"plain INSERT":            "INSERT INTO content_files (repo_id) VALUES ('repo-1') ON CONFLICT DO NOTHING",
		"plain UPDATE":            "UPDATE content_files SET content = 'x' WHERE repo_id = 'repo-1'",
		"schema-qualified INSERT": "INSERT INTO public.content_files (repo_id) VALUES ('repo-1')",
		"quoted schema INSERT":    `INSERT INTO "public"."content_files" (repo_id) VALUES ('repo-1')`,
		"UPDATE ONLY":             "UPDATE ONLY content_files SET content = 'x' WHERE repo_id = 'repo-1'",
		"DELETE FROM ONLY":        "DELETE FROM ONLY content_files WHERE repo_id = 'repo-1'",
		"TRUNCATE":                "TRUNCATE content_files",
		"ALTER TABLE ADD COLUMN":  "ALTER TABLE content_files ADD COLUMN ref TEXT",
		"ALTER TABLE schema-qual": "ALTER TABLE public.content_files ADD COLUMN ref TEXT",
		"DROP TABLE":              "DROP TABLE content_files",
		"both-names INSERT":       "INSERT INTO content_files SELECT * FROM content_file_ref_deltas",
		"both-names UPDATE":       "UPDATE content_files SET content = o.content FROM content_file_ref_deltas o WHERE o.repo_id = 'repo-1'",
	}
	for name, shape := range planted {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := assertRefDeltaStatementsNeverWriteCanonical([]string{shape})
			if err == nil {
				t.Fatalf("guard = nil, want an error for planted canonical write %q", shape)
			}
			if !strings.Contains(err.Error(), "content_files") {
				t.Fatalf("error %v does not name the canonical table", err)
			}
		})
	}
}

// TestRefDeltaGuardIgnoresOverlayWrites pins the guard's false-positive
// boundary: overlay-table writes in the same shapes the canonical plants
// use (plain, schema-qualified, ONLY) must pass the guard.
func TestRefDeltaGuardIgnoresOverlayWrites(t *testing.T) {
	t.Parallel()

	overlay := map[string]string{
		"plain INSERT":                    "INSERT INTO content_file_ref_deltas (repo_id) VALUES ('repo-1')",
		"schema-qualified INSERT":         "INSERT INTO public.content_file_ref_deltas (repo_id) VALUES ('repo-1')",
		"UPDATE ONLY":                     "UPDATE ONLY content_file_ref_deltas SET content = 'x'",
		"overlay write reading canonical": "INSERT INTO content_file_ref_deltas (repo_id) SELECT repo_id FROM content_files",
	}
	for name, shape := range overlay {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if err := assertRefDeltaStatementsNeverWriteCanonical([]string{shape}); err != nil {
				t.Fatalf("guard = %v, want nil for overlay-table write %q", err, shape)
			}
		})
	}
}

// Test-support helpers moved from content_ref_deltas.go (deadcode gate:
// production-unreachable, exercised only by these guards).
// the never-a-ref-column invariant on content_files can only arrive via
// ALTER TABLE.
// The verb may carry ONLY (UPDATE ONLY, DELETE FROM ONLY) and the table may
// carry an optional schema qualifier, quoted or not (public.content_files,
// "public"."content_files"). Comment text is stripped before matching, so
// prose mentioning canonical tables cannot trip the guard. The overlay's
// own table (content_file_ref_deltas) never matches: the pattern requires
// the exact canonical name at a word boundary.
var refDeltaWriteToCanonical = regexp.MustCompile(
	`(?i)\b(INSERT\s+INTO|UPDATE|DELETE\s+FROM|TRUNCATE(\s+TABLE)?|MERGE(\s+INTO)?|ALTER(\s+TABLE)?|DROP(\s+TABLE)?)\s+(ONLY\s+)?("?\w+"?\.)?"?content_files\b`,
)

// stripRefDeltaSQLComments removes -- line comments and /* */ block
// comments so the canonical-write guard reads statements, not prose.
func stripRefDeltaSQLComments(statement string) string {
	var kept []string
	inBlock := false
	for _, line := range strings.Split(statement, "\n") {
		if inBlock {
			if end := strings.Index(line, "*/"); end >= 0 {
				line = line[end+2:]
				inBlock = false
			} else {
				continue
			}
		}
		for {
			start := strings.Index(line, "/*")
			if start < 0 {
				break
			}
			if end := strings.Index(line[start+2:], "*/"); end >= 0 {
				line = line[:start] + line[start+2+end+2:]
				continue
			}
			line = line[:start]
			inBlock = true
			break
		}
		if idx := strings.Index(line, "--"); idx >= 0 {
			line = line[:idx]
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n")
}

// assertRefDeltaStatementsNeverWriteCanonical fails when any statement
// writes the canonical content_files table. It is the structural half of
// the #5393 Phase 1 key invariant: a delta row never shadows canonical
// content, because the overlay store has no statement that can write it.
func assertRefDeltaStatementsNeverWriteCanonical(statements []string) error {
	for _, statement := range statements {
		if refDeltaWriteToCanonical.MatchString(stripRefDeltaSQLComments(statement)) {
			return fmt.Errorf("ref-delta overlay statement writes canonical content_files: %q",
				firstLine(statement))
		}
	}
	return nil
}

func firstLine(statement string) string {
	if idx := strings.Index(statement, "\n"); idx >= 0 {
		return strings.TrimSpace(statement[:idx])
	}
	return strings.TrimSpace(statement)
}

// TestRefDeltaStatementsNeverWriteCanonical is the GREEN half of the #5393
// Phase 1 key-invariant guard: a delta row must never shadow canonical
// content_files, and canonical content stays default-branch-only
// byte-identical. It runs the guard over every SQL statement the overlay
// store can emit plus the overlay DDL extracted from the v1 baseline
// (001_baseline.sql), so the guard asserts on the real write surface
// instead of a copy.
func TestRefDeltaStatementsNeverWriteCanonical(t *testing.T) {
	t.Parallel()

	statements := append(refDeltaOverlayDDLFromBaseline(t), refDeltaStatementInventory()...)
	if len(statements) == 0 {
		t.Fatal("ref-delta statement inventory is empty; the guard would pass vacuously")
	}
	if err := assertRefDeltaStatementsNeverWriteCanonical(statements); err != nil {
		t.Fatalf("ref-delta SQL writes canonical content: %v", err)
	}
}

// refDeltaStatementInventory returns every SQL statement this store can
// emit, so the isolation guard test asserts over the real write surface
// instead of a copy.
func refDeltaStatementInventory() []string {
	return []string{
		refDeltaSchemaSQL,
		upsertRefDeltaQuery,
		deleteRefDeltaQuery,
		deleteRefDeltasQuery,
		upsertRefDeltaBaseQuery,
		selectRefDeltaBaseQuery,
		deleteRefDeltaBaseQuery,
	}
}

// refDeltaOverlayDDLFromBaseline extracts the content overlay DDL from the
// embedded v1 baseline (001_baseline.sql): both overlay tables' CREATE TABLE
// statements plus their idempotent primary-key DO blocks and the overlay
// trigram index, the same way GraphNodeOwnerSchemaSQL extracts its table.
// The test fails closed when any marker is missing or truncated, so a
// baseline reshape that moves the overlay DDL breaks loudly instead of
// passing the guard over an empty slice.
func refDeltaOverlayDDLFromBaseline(t *testing.T) []string {
	t.Helper()

	var baseline string
	for _, def := range migrations.BootstrapDefinitions() {
		if def.Path == migrations.BaselinePath {
			baseline = def.SQL
		}
	}
	if baseline == "" {
		t.Fatal("001 baseline not found in bootstrap definitions")
	}

	extractTable := func(marker, pkName string) string {
		t.Helper()

		createStart := strings.Index(baseline, marker)
		if createStart < 0 {
			t.Fatalf("overlay table definition %q not found in 001 baseline", marker)
		}
		createEnd := strings.Index(baseline[createStart:], "\n);\n")
		if createEnd < 0 {
			t.Fatalf("overlay table definition %q unterminated in 001 baseline", marker)
		}
		createStmt := baseline[createStart : createStart+createEnd+len("\n);")]

		pkHead := "DO $baseline_guard$ BEGIN IF NOT EXISTS (SELECT 1 FROM pg_constraint " +
			"WHERE conname = '" + pkName + "' AND conrelid = '" + strings.TrimSuffix(strings.TrimPrefix(marker, "CREATE TABLE IF NOT EXISTS "), " (") + "'::regclass)"
		pkStart := strings.Index(baseline, pkHead)
		if pkStart < 0 {
			t.Fatalf("overlay primary key block %q not found in 001 baseline", pkName)
		}
		pkEnd := strings.Index(baseline[pkStart:], "$baseline_guard$;")
		if pkEnd < 0 {
			t.Fatalf("overlay primary key block %q unterminated in 001 baseline", pkName)
		}
		return createStmt + "\n" + baseline[pkStart:pkStart+pkEnd+len("$baseline_guard$;")] + "\n"
	}

	deltas := extractTable("CREATE TABLE IF NOT EXISTS content_file_ref_deltas (", "content_file_ref_deltas_pkey")
	if !strings.Contains(deltas, "content_file_ref_deltas_check") {
		t.Fatalf("overlay table extraction dropped the CHECK constraint:\n%s", deltas)
	}
	bases := extractTable("CREATE TABLE IF NOT EXISTS content_file_ref_delta_bases (", "content_file_ref_delta_bases_pkey")

	const idxMarker = "CREATE INDEX IF NOT EXISTS content_file_ref_deltas_content_trgm_idx "
	idxStart := strings.Index(baseline, idxMarker)
	if idxStart < 0 {
		t.Fatal("overlay trigram index not found in 001 baseline")
	}
	idxEnd := strings.Index(baseline[idxStart:], ";\n")
	if idxEnd < 0 {
		t.Fatal("overlay trigram index unterminated in 001 baseline")
	}
	index := baseline[idxStart : idxStart+idxEnd+1]

	return []string{deltas, bases, index}
}
