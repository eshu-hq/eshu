// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// Registered-deleter contract for resolved_relationships retention (#10823
// S3, proof-only). S2 (retention/relationships) never deletes a resolved
// row: its rows stay until a single registered deleter lands with the
// append-only contract change. This file defines the registration shape
// that deleter must take — at most one file and one SQL constant — and the
// checks that keep the registration honest. The production list is empty
// in S3, so zero retention deletes are allowed today and
// TestResolvedRelationshipsStayAppendOnly keeps enforcing that.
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
// append-only guard enforces. Empty in S3: no retention deleter has landed.
var productionRegisteredResolvedDeleters []registeredResolvedDeleter

// registeredResolvedDeleterSource returns the comment-stripped source of the
// one scanned file matching the registration, or "" when no scanned file
// matches.
func registeredResolvedDeleterSource(files map[string]string, deleter registeredResolvedDeleter) string {
	for name, src := range files {
		if resolvedSourceMatchesFile(name, deleter.File) {
			return stripScanComments(name, src)
		}
	}
	return ""
}

// validateRegisteredResolvedDeleters checks the registration shape against
// the scanned sources: at most one entry, every field set, the file exists
// in the scan set, the constant is declared exactly once in that file, and
// the statement appears exactly once there. A registered deleter that does
// not exist exactly as registered is a violation, not a silent pass.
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
		src := registeredResolvedDeleterSource(files, deleter)
		if src == "" {
			violations = append(violations, deleter.File+": registered deleter file not found in the scanned sources")
			continue
		}
		decl := regexp.MustCompile(`\b` + regexp.QuoteMeta(deleter.Constant) + `\s*=`)
		if n := len(decl.FindAllStringIndex(src, -1)); n != 1 {
			violations = append(violations, deleter.File+": registered constant "+deleter.Constant+
				" declared "+strconv.Itoa(n)+" times, want exactly 1")
		}
		if n := strings.Count(src, deleter.Statement); n != 1 {
			violations = append(violations, deleter.File+": registered deleter statement appears "+
				strconv.Itoa(n)+" times, want exactly 1")
		}
	}
	return violations
}

// withoutRegisteredResolvedDeleters blanks each allowlisted statement in
// its one registered file. Every other file is returned unchanged, so the
// statement copied anywhere else is still a violation.
func withoutRegisteredResolvedDeleters(name, src string, allowlist []registeredResolvedDeleter) string {
	for _, deleter := range allowlist {
		if !resolvedSourceMatchesFile(name, deleter.File) || deleter.Statement == "" {
			continue
		}
		src = strings.Replace(src, deleter.Statement, strings.Repeat(" ", len(deleter.Statement)), 1)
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

// TestResolvedRelationshipsProductionDeleterAllowlistIsEmpty pins S3's
// proof-only contract: no retention deleter is registered in production, so
// the append-only guard allows zero retention deletes today.
func TestResolvedRelationshipsProductionDeleterAllowlistIsEmpty(t *testing.T) {
	t.Parallel()

	if len(productionRegisteredResolvedDeleters) != 0 {
		t.Fatalf("production registered deleters = %v, want empty in S3 (#10823 proof-only slice)",
			productionRegisteredResolvedDeleters)
	}
	// The production scan is the parameterized scan over that empty list.
	files := map[string]string{plantedResolvedDeleterFile: plantedResolvedDeleterSource()}
	if got := scanResolvedRowMutations(files); len(got) == 0 {
		t.Fatal("planted retention delete passed the production (empty) allowlist")
	}
}

// TestResolvedRelationshipsRegisteredDeleterAllowlistBites is the seeded
// RED/GREEN set for the registration contract: one honestly registered
// deleter passes, and a second registration, a missing constant, a missing
// statement, or an unregistered delete each fail.
func TestResolvedRelationshipsRegisteredDeleterAllowlistBites(t *testing.T) {
	t.Parallel()

	deleter := plantedResolvedDeleter()
	second := registeredResolvedDeleter{
		File:      "go/internal/storage/postgres/other_delete.go",
		Constant:  "deleteOtherSQL",
		Statement: cleanResolvedDeleterSQL,
	}
	secondSource := "package x\nconst deleteOtherSQL = `" + cleanResolvedDeleterSQL + "`\n"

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
