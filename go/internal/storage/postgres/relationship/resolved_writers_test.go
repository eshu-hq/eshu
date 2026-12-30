// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationship

import (
	"go/scanner"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/intents"
	"github.com/eshu-hq/eshu/go/internal/testutil/reporoot"
)

// Guard for #8283 and #10823 S4: the deployable_unit_correlation input
// fingerprint is the hex sha256 of the sorted active resolved_id set the fused
// corpus-fenced read returns (backfill.ResolvedInputDigestSQL over
// backfill.ResolvedInputRowsSQL in
// go/internal/storage/postgres/backfill/reopen_fingerprint_sql.go). The id set
// is a sound change signal under the single-registered-deleter contract: the
// one writer is the ON CONFLICT DO NOTHING insert (insertResolvedSQL in
// relationship_schema.go, executed by UpsertResolved in
// relationship_store.go), active rows are never updated, and only two narrow
// removals exist across the entire module:
//
//  1. Same-generation replace prune (#12724): deleteStaleResolvedSQL in
//     intents/upsert.go removes rows the resolution no longer emits,
//     keyed by the conflict identity within one generation. A prune strictly
//     shrinks the id set, so the fingerprint moves. Its ABA risk is a later
//     re-add of the same identity (same resolved_id, new content). The replace
//     closes it: it records the pruned rows' source and target repositories
//     durably, and the completion wake over them reopens every item that read
//     a pruned row. That item then records a fingerprint without the row, so a
//     re-add moves it again (TestSharedIntentGenerationReplaceRemoteStateLive).
//     The guard blanks exactly that one statement in exactly that one file.
//  2. Single registered retention deleter (#10823 S4): deleteResolvedQuery in
//     go/internal/storage/postgres/retention/relationships/sql.go, registered
//     in productionRegisteredResolvedDeleters
//     (resolved_relationships_deleter_allowlist_test.go). It re-asserts all
//     three Rule A predicates (no scope_generations row, no scope
//     active_generation_id, no active relationship_generations row), so it
//     never deletes any row in the active resolved_id set the reopen
//     fingerprint hashes.
//
// Any other mutation, or a second copy of either statement, still fails.
//
// The sources are enumerated from the module, so a later writer is held to the
// rule without anyone editing this test.
//
// Limits: this is a text scan of SQL literals. A table name assembled at
// runtime (fmt.Sprintf, string concatenation) or a statement built from
// fragments that never spell "resolved_relationships" next to the verb passes it.
// Comments are removed with the package's one-pass SQL stripper
// (stripSQLComments), which honors "--" to end-of-line versus block
// comments and skips quoted regions, on top of Go-scanner comment removal
// for Go files, since a hint between the verb and the table sits inside
// the literal, out of reach of the Go scanner. A nested block comment
// between the verb and the table still passes it. The write
// path has one SQL constant (insertResolvedSQL), so review any new code that
// builds SQL for this table dynamically. A deliberate change of that rule must
// change the fingerprint contract first and then this guard.
//
// Post-#8299 identity note: resolved_id is a pure function of the
// unique-index identity (generation_id, coalesced source and target ids,
// relationship_type) with deliberately no ordinal input
// (ResolvedRelationshipID in go/internal/relationships/evidence_canonical.go), so an
// ordinal shift cannot collide two identities. Rows stored by the pre-#8299
// ordinal digest keep their old ids and are never rewritten —
// insertResolvedSQL is ON CONFLICT DO NOTHING — which reinforces append-only
// rather than weakening it.

// resolvedTable is the table spelled the ways Postgres accepts it: bare,
// schema-qualified (with optional whitespace around the dot, as in
// public . resolved_relationships), and with double-quoted identifiers on
// either part (resolved_relationships, public.resolved_relationships,
// "resolved_relationships", public."resolved_relationships",
// "public"."resolved_relationships"). Every pattern below builds on it.
const resolvedTable = `(?:"?\w+"?\s*\.\s*)?"?resolved_relationships"?\b`

// Every pattern is bounded by [^;`] so a match stops at the end of its own
// statement (";") or its own Go raw-string literal (a backtick) and cannot
// run into a neighboring literal that happens to mention the table.
var resolvedRowMutationPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?is)\bUPDATE\s+(?:ONLY\s+)?` + resolvedTable),
	// Postgres makes FROM optional: DELETE tbl and DELETE ONLY tbl remove
	// rows exactly like DELETE FROM tbl.
	regexp.MustCompile(`(?is)\bDELETE\s+(?:FROM\s+)?(?:ONLY\s+)?` + resolvedTable),
	regexp.MustCompile("(?is)\\bINSERT\\s+INTO\\s+" + resolvedTable + "[^;`]*?\\bDO\\s+UPDATE\\b"),
	regexp.MustCompile(`(?is)\bMERGE\s+INTO\s+(?:ONLY\s+)?` + resolvedTable),
	regexp.MustCompile("(?is)\\bTRUNCATE\\b[^;`]*?" + resolvedTable),
	regexp.MustCompile("(?is)\\bDROP\\s+TABLE\\b[^;`]*?" + resolvedTable),
	regexp.MustCompile("(?is)\\bCREATE\\s+(?:OR\\s+REPLACE\\s+)?(?:CONSTRAINT\\s+)?TRIGGER\\b[^;`]*?\\bON\\s+" + resolvedTable),
	regexp.MustCompile("(?is)\\bALTER\\s+TABLE\\s+(?:IF\\s+EXISTS\\s+)?(?:ONLY\\s+)?" + resolvedTable + "[^;`]*?\\b(?:REFERENCES|FOREIGN\\s+KEY)\\b"),
	regexp.MustCompile("(?is)\\bCREATE\\s+TABLE\\s+(?:IF\\s+NOT\\s+EXISTS\\s+)?" + resolvedTable + "[^;`]*?\\bREFERENCES\\b"),
	// A rule names its table as ON <event> TO <table>, never ON <table>.
	regexp.MustCompile("(?is)\\bCREATE\\s+(?:OR\\s+REPLACE\\s+)?RULE\\b[^;`]*?\\bON\\s+(?:SELECT|INSERT|UPDATE|DELETE)\\s+TO\\s+" + resolvedTable),
}

// stripGoComments blanks every Go comment with the Go scanner, so a "//" inside
// a string or raw-string literal (a URL, say) does not start a comment and hide
// SQL after it on the same line. Newlines are kept so offsets stay readable.
func stripGoComments(src string) string {
	b := []byte(src)
	fset := token.NewFileSet()
	file := fset.AddFile("", fset.Base(), len(b))
	var scan scanner.Scanner
	scan.Init(file, b, nil, scanner.ScanComments)
	for {
		pos, tok, lit := scan.Scan()
		if tok == token.EOF {
			break
		}
		if tok != token.COMMENT {
			continue
		}
		start := file.Offset(pos)
		for i := start; i < start+len(lit) && i < len(b); i++ {
			if b[i] != '\n' {
				b[i] = ' '
			}
		}
	}
	return string(b)
}

// stripScanComments removes comments so prose cannot trip or hide a
// finding. Go files first lose Go comments to the Go scanner; the SQL
// pass then also reaches hints inside literals (UPDATE /*hint*/ t),
// which the Go scanner cannot see as comments.
func stripScanComments(name, src string) string {
	if strings.HasSuffix(name, ".sql") {
		return stripSQLComments(src)
	}
	return stripSQLComments(stripGoComments(src))
}

// scanResolvedRowMutations reports every place a source set can change or
// remove a resolved_relationships row. files maps a display name to the source
// text; names ending in .sql are scanned as SQL, others as Go. Comments are
// stripped first so prose cannot trip or hide a finding. Production scans run
// with productionRegisteredResolvedDeleters (in S4 of #10823, the single
// registered Rule A retention deleter deleteResolvedQuery in
// retention/relationships/sql.go): see
// resolved_relationships_deleter_allowlist_test.go for the contract the
// registered deleter must satisfy, and
// resolved_relationships_deleter_predicates_test.go for the Rule A predicates
// its statement must re-assert.
func scanResolvedRowMutations(files map[string]string) []string {
	return scanResolvedRowMutationsWithAllowlist(files, productionRegisteredResolvedDeleters)
}

// scanResolvedRowMutationsWithAllowlist is scanResolvedRowMutations with an
// explicit registered-deleter allowlist. An allowlisted deleter blanks
// exactly its one statement in exactly its one file, the same narrow shape
// as the sanctioned prune below; any other mutation, or a second copy of the
// statement, still fails. Allowlist shape is validated first, so a broken
// registration fails even when no file trips the mutation patterns.
func scanResolvedRowMutationsWithAllowlist(files map[string]string, allowlist []registeredResolvedDeleter) []string {
	violations := validateRegisteredResolvedDeleters(files, allowlist)
	for name, src := range files {
		src = stripScanComments(name, src)
		src, problem := withoutSanctionedResolvedPrune(name, src)
		if problem != "" {
			violations = append(violations, problem)
		}
		src = withoutRegisteredResolvedDeleters(name, src, allowlist)
		for _, pattern := range resolvedRowMutationPatterns {
			if loc := pattern.FindStringIndex(src); loc != nil {
				excerpt := strings.Join(strings.Fields(src[loc[0]:minInt(loc[1]+40, len(src))]), " ")
				violations = append(violations, name+": "+excerpt)
			}
		}
	}
	sort.Strings(violations)
	return violations
}

// resolvedSourceMatchesFile reports whether a scanned source name is the
// slash-separated repo-relative file (or a path ending in it). A lookalike
// prefix ("evil_"+file) does not match.
func resolvedSourceMatchesFile(name, file string) bool {
	slashed := filepath.ToSlash(name)
	return slashed == file || strings.HasSuffix(slashed, "/"+file)
}

// sanctionedResolvedPruneFile and sanctionedResolvedPruneSQL name the one
// sanctioned resolved_relationships removal (#12724, see the guard header).
const (
	sanctionedResolvedPruneFile = "go/internal/storage/postgres/intents/upsert.go"
	sanctionedResolvedPruneSQL  = "DELETE FROM resolved_relationships AS resolved` + staleResolvedIdentityPredicateSQL + `"
)

// withoutSanctionedResolvedPrune blanks the sanctioned prune in the one file
// allowed to hold it, and reports a problem when that file holds it any number
// of times but once. Every other file is returned unchanged, so the statement
// copied anywhere else is still a violation.
func withoutSanctionedResolvedPrune(name, src string) (string, string) {
	if !resolvedSourceMatchesFile(name, sanctionedResolvedPruneFile) {
		return src, ""
	}
	if n := strings.Count(src, sanctionedResolvedPruneSQL); n != 1 {
		return src, name + ": the sanctioned resolved prune appears " + strconv.Itoa(n) + " times, want exactly 1"
	}
	return strings.Replace(src, sanctionedResolvedPruneSQL, strings.Repeat(" ", len(sanctionedResolvedPruneSQL)), 1), ""
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// resolvedRelationshipsSources reads every non-test Go file under go/ and every
// .sql file under the migrations and schema trees that mentions the table.
func resolvedRelationshipsSources(t *testing.T) map[string]string {
	t.Helper()
	repo := reporoot.MustRoot(t)
	roots := []string{filepath.Join(repo, "go"), filepath.Join(repo, "schema")}
	files := map[string]string{}
	for _, root := range roots {
		if _, err := os.Stat(root); err != nil {
			continue
		}
		err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() {
				if name := entry.Name(); name == "vendor" || name == "testdata" || strings.HasPrefix(name, ".") {
					return filepath.SkipDir
				}
				return nil
			}
			isGo := strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go")
			if !isGo && !strings.HasSuffix(path, ".sql") {
				return nil
			}
			src, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if mentionsResolvedRelationships(string(src)) {
				files[path] = string(src)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", root, err)
		}
	}
	return files
}

// mentionsResolvedRelationships reports whether src names the table in any
// letter case. Postgres folds unquoted identifiers, so the enumeration filter
// must be case-insensitive to match the (?is) scan patterns: an unquoted
// UPDATE Resolved_Relationships names the same table.
func mentionsResolvedRelationships(src string) bool {
	return strings.Contains(strings.ToLower(src), "resolved_relationships")
}

// TestResolvedRelationshipsEnumerationFoldsCase is the proof that a
// mixed-case spelling still enters the scan set (F-2): the patterns are
// case-insensitive, so the enumeration filter must be too.
func TestResolvedRelationshipsEnumerationFoldsCase(t *testing.T) {
	t.Parallel()

	if !mentionsResolvedRelationships("const q = `UPDATE Resolved_Relationships SET confidence = 1`") {
		t.Fatal("mixed-case table name was not enumerated for the scan")
	}
	if mentionsResolvedRelationships("const q = `UPDATE relationship_generations SET status = 1`") {
		t.Fatal("unrelated source was enumerated for the scan")
	}
}

// TestResolvedRelationshipsStayAppendOnly fails when any non-test Go source or
// migration can update, delete, truncate, or cascade-remove a
// resolved_relationships row. It also fails if the scan finds no source that
// writes the table, because an empty scan would pass for the wrong reason.
func TestResolvedRelationshipsStayAppendOnly(t *testing.T) {
	t.Parallel()

	files := resolvedRelationshipsSources(t)
	sawInsert := false
	for name, src := range files {
		if regexp.MustCompile(`(?is)INSERT\s+INTO\s+resolved_relationships\b`).MatchString(stripScanComments(name, src)) {
			sawInsert = true
		}
	}
	if !sawInsert {
		t.Fatalf("no source inserts into resolved_relationships among %d scanned files; the scan is broken, not the code", len(files))
	}
	if violations := scanResolvedRowMutations(files); len(violations) > 0 {
		t.Fatalf("resolved_relationships is no longer append-only; the deployable_unit_correlation input fingerprint "+
			"(hex sha256 of the sorted resolved_id set, #8283) would miss the change. Update the fingerprint contract "+
			"(backfill.ResolvedInputDigestSQL/backfill.ResolvedInputRowsSQL) before adding this:\n  %s", strings.Join(violations, "\n  "))
	}
}

// TestResolvedRelationshipsAppendOnlyGuardBitesOnPlantedWriters is the seeded
// RED/GREEN pair for the guard: every planted mutation fails it, and the clean
// insert passes.
func TestResolvedRelationshipsAppendOnlyGuardBitesOnPlantedWriters(t *testing.T) {
	t.Parallel()

	clean := map[string]string{
		"insert.go": "package x\nconst q = `INSERT INTO resolved_relationships (resolved_id) VALUES ($1) ON CONFLICT DO NOTHING`\n" +
			"// DELETE FROM resolved_relationships is documented here and must not count\n",
		"010.sql": "-- UPDATE resolved_relationships in a comment\nCREATE TABLE IF NOT EXISTS resolved_relationships (resolved_id TEXT PRIMARY KEY, generation_id TEXT NOT NULL);\n",
	}
	if got := scanResolvedRowMutationsWithAllowlist(clean, nil); len(got) != 0 {
		t.Fatalf("clean sources flagged: %v", got)
	}
	for name, planted := range map[string]string{
		"update.go":               "package x\nconst q = `UPDATE resolved_relationships SET confidence = 1 WHERE generation_id = $1`\n",
		"delete.go":               "package x\nconst q = `DELETE FROM resolved_relationships WHERE generation_id = $1`\n",
		"truncate.sql":            "TRUNCATE TABLE resolved_relationships;\n",
		"drop.sql":                "DROP TABLE IF EXISTS resolved_relationships;\n",
		"trigger.sql":             "CREATE TRIGGER t AFTER INSERT ON resolved_relationships FOR EACH ROW EXECUTE FUNCTION f();\n",
		"fk_alter.sql":            "ALTER TABLE resolved_relationships ADD CONSTRAINT fk FOREIGN KEY (generation_id) REFERENCES relationship_generations(generation_id) ON DELETE CASCADE;\n",
		"upsert_update.go":        "package x\nconst q = `INSERT INTO resolved_relationships (resolved_id, confidence) VALUES ($1, $2) ON CONFLICT (resolved_id) DO UPDATE SET confidence = EXCLUDED.confidence`\n",
		"upsert_update.sql":       "INSERT INTO public.resolved_relationships (resolved_id) SELECT 1 ON CONFLICT (resolved_id) DO UPDATE SET confidence = 1;\n",
		"merge.go":                "package x\nconst q = `MERGE INTO resolved_relationships AS t USING src ON t.resolved_id = src.id WHEN MATCHED THEN UPDATE SET confidence = src.c`\n",
		"quoted_update.go":        "package x\nconst q = `UPDATE \"resolved_relationships\" SET confidence = 1`\n",
		"quoted_delete.sql":       "DELETE FROM public.\"resolved_relationships\" WHERE generation_id = 'x';\n",
		"quoted_schema.sql":       "DELETE FROM \"public\".\"resolved_relationships\";\n",
		"quoted_upsert.go":        "package x\nconst q = `INSERT INTO \"resolved_relationships\" (resolved_id) VALUES ($1) ON CONFLICT (resolved_id) DO UPDATE SET confidence = 1`\n",
		"after_url.go":            "package x\nvar a, b = \"http://example.test/x\", \"UPDATE resolved_relationships SET confidence = 1\"\n",
		"fk_create.sql":           "CREATE TABLE resolved_relationships (resolved_id TEXT PRIMARY KEY, generation_id TEXT REFERENCES relationship_generations(generation_id) ON DELETE CASCADE);\n",
		"delete_no_from.go":       "package x\nconst q = `DELETE resolved_relationships WHERE generation_id = $1`\n",
		"delete_only_no_from.sql": "DELETE ONLY resolved_relationships WHERE generation_id = 'x';\n",
		"blockcmt_go.go":          "package x\nconst q = `UPDATE /*hint*/ resolved_relationships SET confidence = 1`\n",
		"blockcmt.sql":            "UPDATE /*hint*/ resolved_relationships SET confidence = 1;\n",
		"spaced_schema.go":        "package x\nconst q = `DELETE FROM public . resolved_relationships WHERE generation_id = $1`\n",
		"mixed_case_update.go":    "package x\nconst q = `UPDATE Resolved_Relationships SET confidence = 1`\n",
		"rule.sql":                "CREATE RULE rr AS ON DELETE TO resolved_relationships DO INSTEAD NOTHING;\n",
		"rule_replace.sql":        "CREATE OR REPLACE RULE rr AS ON UPDATE TO public.resolved_relationships DO INSTEAD NOTHING;\n",
		"blockcmt_dashes.sql":     "/* -- x */ UPDATE resolved_relationships SET confidence = 1;\n",
		"linecmt_opener.sql":      "-- /* note\nUPDATE resolved_relationships SET confidence = 1; -- */\n",
	} {
		got := scanResolvedRowMutationsWithAllowlist(map[string]string{name: planted}, nil)
		if len(got) == 0 {
			t.Errorf("planted %s was not flagged", name)
		}
	}
}

// TestResolvedRelationshipsSanctionedPruneStaysNarrow is the seeded RED/GREEN
// set for the one sanctioned removal: it passes alone in its file, and a second
// mutation beside it, a second copy of it, or the statement in another file
// still fails the guard.
func TestResolvedRelationshipsSanctionedPruneStaysNarrow(t *testing.T) {
	t.Parallel()

	prune := "const del = `" + sanctionedResolvedPruneSQL + "`\n"
	if got := scanResolvedRowMutationsWithAllowlist(map[string]string{sanctionedResolvedPruneFile: "package x\n" + prune}, nil); len(got) != 0 {
		t.Fatalf("sanctioned prune alone flagged: %v", got)
	}
	for label, files := range map[string]map[string]string{
		"second delete beside it": {sanctionedResolvedPruneFile: "package x\n" + prune +
			"const q = `DELETE FROM resolved_relationships WHERE generation_id = $1`\n"},
		"update beside it": {sanctionedResolvedPruneFile: "package x\n" + prune +
			"const q = `UPDATE resolved_relationships SET confidence = 1`\n"},
		"two copies":       {sanctionedResolvedPruneFile: "package x\n" + prune + prune},
		"in another file":  {"go/internal/storage/postgres/other.go": "package x\n" + prune},
		"lookalike path":   {"evil_" + sanctionedResolvedPruneFile: "package x\n" + prune},
		"prune moved away": {sanctionedResolvedPruneFile: "package x\nconst q = `DELETE FROM resolved_relationships`\n"},
	} {
		if got := scanResolvedRowMutationsWithAllowlist(files, nil); len(got) == 0 {
			t.Errorf("%s was not flagged", label)
		}
	}
}

// TestResolvedRelationshipsSanctionedPruneIsGenerationScoped pins the shape the
// guard's soundness argument depends on: the sanctioned prune removes rows of
// one generation only, and only those whose conflict identity the resolution
// no longer emits.
func TestResolvedRelationshipsSanctionedPruneIsGenerationScoped(t *testing.T) {
	t.Parallel()

	query := intents.DeleteStaleResolvedSQL
	for _, want := range []string{
		"WHERE resolved.generation_id = $1",
		"AND NOT EXISTS (",
		"COALESCE(resolved.source_entity_id, resolved.source_repo_id)",
		"COALESCE(resolved.target_entity_id, resolved.target_repo_id)",
		"kept.relationship_type = resolved.relationship_type",
	} {
		if !strings.Contains(query, want) {
			t.Errorf("DeleteStaleResolvedSQL lost %q", want)
		}
	}
}
