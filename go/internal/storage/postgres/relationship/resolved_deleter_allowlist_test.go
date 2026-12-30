// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationship

import (
	"go/ast"
	"go/parser"
	"go/token"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// Registered-deleter contract for resolved_relationships retention (#10823
// S4, single-registered-deleter contract transition). Active resolved rows
// remain immutable; retention deletes only non-active orphan generations via
// the single registered Rule A deleter deleteResolvedQuery in
// go/internal/storage/postgres/retention/relationships/sql.go. This file
// defines the registration shape that deleter must take — at most one file
// and one SQL constant — and the checks that keep the registration honest.
//
// The one pre-existing sanctioned removal, the same-generation replace
// prune (#12724, deleteStaleResolvedSQL), is not a retention deleter and
// is not registered here; the writers guard keeps blanking exactly that
// statement through its own narrow path.

// registeredResolvedDeleter is one registered retention DELETE of
// resolved_relationships: the one file that may hold it, the one Go
// constant that must carry it, and the statement text itself. Statement is
// matched exactly (after comment stripping), so a reworded or copied
// statement is a different, unregistered deleter.
type registeredResolvedDeleter struct {
	File      string
	Constant  string
	Statement string
}

// productionRegisteredResolvedDeleters is the production allowlist the
// append-only guard enforces. In S4 it holds the single registered Rule A
// retention deleter in retention/relationships/sql.go; zero other retention
// deleters or mutations are allowed.
var productionRegisteredResolvedDeleters = []registeredResolvedDeleter{
	{
		File:     "go/internal/storage/postgres/retention/relationships/sql.go",
		Constant: "deleteResolvedQuery",
		Statement: `-- relationship retention: delete resolved
WITH picked AS MATERIALIZED (
    SELECT r.resolved_id
    FROM resolved_relationships r
    WHERE r.generation_id = ANY($1::text[])
      AND NOT EXISTS (SELECT 1 FROM scope_generations sg WHERE sg.generation_id = r.generation_id)
      AND NOT EXISTS (SELECT 1 FROM ingestion_scopes s WHERE s.active_generation_id = r.generation_id)
      AND NOT EXISTS (SELECT 1 FROM relationship_generations rg WHERE rg.generation_id = r.generation_id AND rg.status = 'active')
    LIMIT $2
    FOR UPDATE OF r SKIP LOCKED
)
DELETE FROM resolved_relationships r
USING picked p
WHERE r.resolved_id = p.resolved_id
`,
	},
}

// registeredResolvedDeleterMatches returns the display names of every
// scanned file matching the registration's file.
func registeredResolvedDeleterMatches(files map[string]string, deleter registeredResolvedDeleter) []string {
	var names []string
	for name := range files {
		if resolvedSourceMatchesFile(name, deleter.File) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

// validateRegisteredResolvedDeleters checks the registration shape against
// the scanned sources: at most one entry, every field set, the statement
// re-asserts Rule A (checkResolvedDeleterPredicates), the file matches
// exactly one scanned file, the constant is declared as a Go const exactly
// once in that file holding exactly the registered statement, and the
// statement appears exactly once there. A registered deleter that does not
// exist exactly as registered — or does not carry Rule A — is a violation,
// not a silent pass.
func validateRegisteredResolvedDeleters(files map[string]string, allowlist []registeredResolvedDeleter) []string {
	var violations []string
	if len(allowlist) > 1 {
		violations = append(violations, "registered resolved_relationships deleters: "+
			strconv.Itoa(len(allowlist))+" entries, want at most 1 (one file, one constant)")
	}
	for _, deleter := range allowlist {
		if strings.TrimSpace(deleter.File) == "" || strings.TrimSpace(deleter.Constant) == "" ||
			strings.TrimSpace(deleter.Statement) == "" {
			violations = append(violations, "registered resolved_relationships deleter with empty file, constant, or statement")
			continue
		}
		for _, missing := range checkResolvedDeleterPredicates(deleter.Statement) {
			violations = append(violations, deleter.File+": registered deleter statement fails Rule A: missing "+missing)
		}
		matches := registeredResolvedDeleterMatches(files, deleter)
		if len(matches) != 1 {
			violations = append(violations, deleter.File+": registered deleter file matches "+
				strconv.Itoa(len(matches))+" scanned files, want exactly 1")
			continue
		}
		name := matches[0]
		if problem := resolvedDeleterConstProblem(name, files[name], deleter); problem != "" {
			violations = append(violations, deleter.File+": "+problem)
		}
		stripped := stripSQLComments(deleter.Statement)
		n := 0
		if strings.TrimSpace(stripped) != "" {
			n = strings.Count(stripScanComments(name, files[name]), stripped)
		}
		if n != 1 {
			violations = append(violations, deleter.File+": registered deleter statement appears "+
				strconv.Itoa(n)+" times, want exactly 1")
		}
	}
	return violations
}

// resolvedDeleterConstProblem parses the registered file and reports why
// its registration is dishonest, or "" when deleter.Constant is declared
// as a Go const exactly once and its unquoted string literal equals
// deleter.Statement. A var, a second declaration, or a constant holding
// any other string while the delete sits inline elsewhere is a problem:
// the registration must name the one constant that carries the statement.
func resolvedDeleterConstProblem(name, raw string, deleter registeredResolvedDeleter) string {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, name, raw, 0)
	if err != nil {
		return "registered deleter file does not parse: " + err.Error()
	}
	decls, value := 0, ""
	for _, decl := range file.Decls {
		gen, isGen := decl.(*ast.GenDecl)
		if !isGen || (gen.Tok != token.CONST && gen.Tok != token.VAR) {
			continue
		}
		for _, spec := range gen.Specs {
			vs, isValue := spec.(*ast.ValueSpec)
			if !isValue {
				continue
			}
			for i, ident := range vs.Names {
				if ident.Name != deleter.Constant {
					continue
				}
				decls++
				if gen.Tok != token.CONST {
					return "registered constant " + deleter.Constant + " is declared with var, want const"
				}
				if i >= len(vs.Values) {
					return "registered constant " + deleter.Constant + " has no string literal value"
				}
				lit, isLit := vs.Values[i].(*ast.BasicLit)
				if !isLit || lit.Kind != token.STRING {
					return "registered constant " + deleter.Constant + " is not a string literal"
				}
				unquoted, err := strconv.Unquote(lit.Value)
				if err != nil {
					return "registered constant " + deleter.Constant + " does not unquote: " + err.Error()
				}
				value = unquoted
			}
		}
	}
	if decls != 1 {
		return "registered constant " + deleter.Constant + " declared " + strconv.Itoa(decls) + " times, want exactly 1"
	}
	if value != deleter.Statement {
		return "registered constant " + deleter.Constant + " does not hold the registered deleter statement"
	}
	return ""
}

// withoutRegisteredResolvedDeleters blanks each allowlisted statement in
// its one registered file. src is already comment-stripped, so the
// comment-stripped form of the statement is blanked: an S2
// "-- relationship retention: ..." header is spaces on both sides and
// still matches exactly once. Every other file is returned unchanged, so
// the statement copied anywhere else is still a violation.
func withoutRegisteredResolvedDeleters(name, src string, allowlist []registeredResolvedDeleter) string {
	for _, deleter := range allowlist {
		if !resolvedSourceMatchesFile(name, deleter.File) {
			continue
		}
		stripped := stripSQLComments(deleter.Statement)
		if strings.TrimSpace(stripped) == "" {
			continue
		}
		src = strings.Replace(src, stripped, strings.Repeat(" ", len(stripped)), 1)
	}
	return src
}

// plantedResolvedDeleterFile and plantedResolvedDeleterStatement are the
// fixture registration the RED/GREEN pairs below exercise. The statement is
// the clean Rule A shape the predicate checker pins.
const (
	plantedResolvedDeleterFile     = "go/internal/storage/postgres/retention/relationships/resolved_delete.go"
	plantedResolvedDeleterConstant = "deleteResolvedRetentionSQL"
)

func plantedResolvedDeleter() registeredResolvedDeleter {
	return registeredResolvedDeleter{
		File:      plantedResolvedDeleterFile,
		Constant:  plantedResolvedDeleterConstant,
		Statement: cleanResolvedDeleterSQL,
	}
}

func plantedResolvedDeleterSource() string {
	return "package x\nconst " + plantedResolvedDeleterConstant + " = `" + cleanResolvedDeleterSQL + "`\n"
}

// TestResolvedRelationshipsProductionDeleterAllowlistHasSingleEntry pins
// S4's single-registered-deleter contract: exactly one retention deleter is
// registered in production (deleteResolvedQuery in
// retention/relationships/sql.go), it carries all three Rule A predicates,
// and any additional unregistered retention delete still fails the
// production scan.
func TestResolvedRelationshipsProductionDeleterAllowlistHasSingleEntry(t *testing.T) {
	t.Parallel()

	if len(productionRegisteredResolvedDeleters) != 1 {
		t.Fatalf("production registered deleters = %d, want 1 in S4 (#10823 single-registered-deleter contract)",
			len(productionRegisteredResolvedDeleters))
	}
	entry := productionRegisteredResolvedDeleters[0]
	if entry.File != "go/internal/storage/postgres/retention/relationships/sql.go" ||
		entry.Constant != "deleteResolvedQuery" {
		t.Fatalf("registered deleter = (%q, %q), want (go/internal/storage/postgres/retention/relationships/sql.go, deleteResolvedQuery)",
			entry.File, entry.Constant)
	}
	if missing := checkResolvedDeleterPredicates(entry.Statement); len(missing) != 0 {
		t.Fatalf("registered deleter fails Rule A predicate check: missing %v", missing)
	}
	// Adding a second, unregistered retention delete beside the live module
	// sources must still fail the production scan.
	files := resolvedRelationshipsSources(t)
	files[plantedResolvedDeleterFile] = plantedResolvedDeleterSource()
	if got := scanResolvedRowMutations(files); len(got) == 0 {
		t.Fatal("planted unregistered retention delete passed the production allowlist")
	}
}

// TestResolvedRelationshipsRegisteredDeleterAllowlistBites is the seeded
// RED/GREEN set for the registration contract: one honestly registered
// deleter passes (with or without an S2 comment header), and a second
// registration, a missing constant, a missing statement, a statement
// without Rule A, a var or wrong-valued constant, an ambiguous file, or an
// unregistered delete each fail.
func TestResolvedRelationshipsRegisteredDeleterAllowlistBites(t *testing.T) {
	t.Parallel()

	deleter := plantedResolvedDeleter()
	noRuleA := registeredResolvedDeleter{
		File:      plantedResolvedDeleterFile,
		Constant:  plantedResolvedDeleterConstant,
		Statement: `DELETE FROM resolved_relationships WHERE generation_id = ANY($1::text[])`,
	}
	noRuleASource := "package x\nconst " + plantedResolvedDeleterConstant + " = `" + noRuleA.Statement + "`\n"
	headerDeleter := registeredResolvedDeleter{
		File:      plantedResolvedDeleterFile,
		Constant:  plantedResolvedDeleterConstant,
		Statement: "-- relationship retention: delete resolved rows\n" + cleanResolvedDeleterSQL,
	}
	headerSource := "package x\nconst " + plantedResolvedDeleterConstant + " = `" + headerDeleter.Statement + "`\n"
	second := registeredResolvedDeleter{
		File:      "go/internal/storage/postgres/other_delete.go",
		Constant:  "deleteOtherSQL",
		Statement: cleanResolvedDeleterSQL,
	}
	secondSource := "package x\nconst deleteOtherSQL = `" + cleanResolvedDeleterSQL + "`\n"
	multiStatement := registeredResolvedDeleter{
		File:      plantedResolvedDeleterFile,
		Constant:  plantedResolvedDeleterConstant,
		Statement: cleanResolvedDeleterSQL + `; UPDATE resolved_relationships SET confidence = 0`,
	}
	multiStatementSource := "package x\nconst " + plantedResolvedDeleterConstant + " = `" + multiStatement.Statement + "`\n"

	tests := []struct {
		name      string
		files     map[string]string
		allowlist []registeredResolvedDeleter
		wantClean bool
	}{
		{
			name:      "one registered deleter passes",
			files:     map[string]string{plantedResolvedDeleterFile: plantedResolvedDeleterSource()},
			allowlist: []registeredResolvedDeleter{deleter},
			wantClean: true,
		},
		{
			name: "second registered deleter fails",
			files: map[string]string{
				plantedResolvedDeleterFile: plantedResolvedDeleterSource(),
				second.File:                secondSource,
			},
			allowlist: []registeredResolvedDeleter{deleter, second},
		},
		{
			name: "missing registered constant fails",
			files: map[string]string{
				plantedResolvedDeleterFile: "package x\nconst someOtherSQL = `" + cleanResolvedDeleterSQL + "`\n",
			},
			allowlist: []registeredResolvedDeleter{deleter},
		},
		{
			name: "constant without the registered statement fails",
			files: map[string]string{
				plantedResolvedDeleterFile: "package x\nconst " + plantedResolvedDeleterConstant +
					" = `DELETE FROM resolved_relationships WHERE generation_id = $1`\n",
			},
			allowlist: []registeredResolvedDeleter{deleter},
		},
		{
			name:      "registered file absent fails",
			files:     map[string]string{"insert.go": "package x\nconst q = `INSERT INTO resolved_relationships (resolved_id) VALUES ($1) ON CONFLICT DO NOTHING`\n"},
			allowlist: []registeredResolvedDeleter{deleter},
		},
		{
			name: "statement twice in the registered file fails",
			files: map[string]string{
				plantedResolvedDeleterFile: plantedResolvedDeleterSource() + plantedResolvedDeleterSource(),
			},
			allowlist: []registeredResolvedDeleter{deleter},
		},
		{
			name: "unregistered delete beside the registered one fails",
			files: map[string]string{
				plantedResolvedDeleterFile: plantedResolvedDeleterSource() +
					"const q = `DELETE FROM resolved_relationships WHERE generation_id = $1`\n",
			},
			allowlist: []registeredResolvedDeleter{deleter},
		},
		{
			name: "registered statement in another file fails",
			files: map[string]string{
				plantedResolvedDeleterFile:                plantedResolvedDeleterSource(),
				"go/internal/storage/postgres/copycat.go": plantedResolvedDeleterSource(),
			},
			allowlist: []registeredResolvedDeleter{deleter},
		},
		{
			name:      "unregistered update still fails with an empty allowlist",
			files:     map[string]string{"update.go": "package x\nconst q = `UPDATE resolved_relationships SET confidence = 1`\n"},
			allowlist: nil,
		},
		{
			name:      "registered statement without Rule A fails",
			files:     map[string]string{plantedResolvedDeleterFile: noRuleASource},
			allowlist: []registeredResolvedDeleter{noRuleA},
		},
		{
			name:      "S2 comment header on the registered statement passes",
			files:     map[string]string{plantedResolvedDeleterFile: headerSource},
			allowlist: []registeredResolvedDeleter{headerDeleter},
			wantClean: true,
		},
		{
			name: "registered statement held by a var fails",
			files: map[string]string{
				plantedResolvedDeleterFile: "package x\nvar " + plantedResolvedDeleterConstant + " = `" + cleanResolvedDeleterSQL + "`\n",
			},
			allowlist: []registeredResolvedDeleter{deleter},
		},
		{
			name: "constant holding a different string than the inline delete fails",
			files: map[string]string{
				plantedResolvedDeleterFile: "package x\nconst " + plantedResolvedDeleterConstant + " = `SELECT 1`\n" +
					"const otherSQL = `" + cleanResolvedDeleterSQL + "`\n",
			},
			allowlist: []registeredResolvedDeleter{deleter},
		},
		{
			name:      "registered constant carrying a second statement fails",
			files:     map[string]string{plantedResolvedDeleterFile: multiStatementSource},
			allowlist: []registeredResolvedDeleter{multiStatement},
		},
		{
			name: "registration suffix matching two files fails",
			files: map[string]string{
				plantedResolvedDeleterFile:             plantedResolvedDeleterSource(),
				"mirror/" + plantedResolvedDeleterFile: plantedResolvedDeleterSource(),
			},
			allowlist: []registeredResolvedDeleter{deleter},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := scanResolvedRowMutationsWithAllowlist(tc.files, tc.allowlist)
			if tc.wantClean && len(got) != 0 {
				t.Fatalf("registered deleter flagged: %v", got)
			}
			if !tc.wantClean && len(got) == 0 {
				t.Fatalf("%s was not flagged", tc.name)
			}
		})
	}
}
