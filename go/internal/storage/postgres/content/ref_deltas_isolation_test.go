// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package content

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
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
