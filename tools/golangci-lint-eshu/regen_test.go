// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// TestUpdateBaselines regenerates baseline_clock.txt and
// baseline_nolint.txt from the real go/ tree using the same hit
// collectors the analyzers run, so a regenerated baseline can
// never drift from what the analyzers see. It runs only when
// invoked explicitly:
//
//	ESHU_UPDATE_BASELINES=1 go test -run TestUpdateBaselines -count=1 .
//
// Review the diff: new lines excuse NEW violations and must not be
// used to silence one; missing lines are pruned (fixed) sites.
func TestUpdateBaselines(t *testing.T) {
	if os.Getenv("ESHU_UPDATE_BASELINES") != "1" {
		t.Skip("set ESHU_UPDATE_BASELINES=1 to regenerate baselines")
	}
	goRoot := filepath.Join("..", "..", "go")
	clock, nolint := map[string][]string{}, map[string][]string{}
	err := filepath.WalkDir(goRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") {
			return err
		}
		rel, rerr := filepath.Rel(goRoot, path)
		if rerr != nil {
			return rerr
		}
		key := filepath.ToSlash(rel)
		src, rerr := os.ReadFile(path)
		if rerr != nil {
			return rerr
		}
		fset := token.NewFileSet()
		f, perr := parser.ParseFile(fset, path, src, parser.ParseComments)
		if perr != nil {
			return perr
		}
		if clockScoped("/" + key) {
			for _, h := range clockHits(fset, f, src) {
				clock[key] = append(clock[key], h.id)
			}
		}
		if !inTestdata("/"+key) && !strings.Contains("/"+key, "/vendor/") {
			for _, h := range nolintHits(fset, f, src) {
				nolint[key] = append(nolint[key], h.id)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	writeIdentityBaseline(t, "baseline_clock.txt",
		"# Ratchet baseline for eshuclock (#12384): pre-existing direct time.Now()\n"+
			"# call sites by identity (enclosing func, literals ordinal-suffixed,\n"+
			"# plus a hash of the enclosing statement's full normalized span), one\n"+
			"# per line as \"<go/-relative file> <identity>\". A new call site whose\n"+
			"# identity (enclosing func plus innermost-statement hash) is absent from\n"+
			"# its file's baseline fails even at net-zero count; an edit preserving\n"+
			"# the file's identity multiset — e.g. recreating a deleted violation's\n"+
			"# innermost statement textually unchanged in the same func — passes by\n"+
			"# construction. See tools/golangci-lint-eshu/README.md, 'Ratchet semantics'.\n"+
			"# Regenerate: ESHU_UPDATE_BASELINES=1 go test -run TestUpdateBaselines\n"+
			"# -count=1 . (in tools/golangci-lint-eshu).\n", clock)
	writeIdentityBaseline(t, "baseline_nolint.txt",
		"# Ratchet baseline for eshunolint (#12384): pre-existing //nolint\n"+
			"# directives without a #<issue> reference, by identity (enclosing func\n"+
			"# of the suppressed code, literals ordinal-suffixed; the directive's\n"+
			"# linters; a hash of the suppressed statement's full normalized span),\n"+
			"# one per line as \"<go/-relative file> <identity>\". A new call site whose\n"+
			"# identity (enclosing func plus innermost-statement hash) is absent from\n"+
			"# its file's baseline fails even at net-zero count; an edit preserving\n"+
			"# the file's identity multiset — e.g. recreating a deleted violation's\n"+
			"# innermost statement textually unchanged in the same func — passes by\n"+
			"# construction. See tools/golangci-lint-eshu/README.md, 'Ratchet semantics'.\n"+
			"# Regenerate: ESHU_UPDATE_BASELINES=1 go test -run TestUpdateBaselines\n"+
			"# -count=1 . (in tools/golangci-lint-eshu).\n", nolint)
}

func writeIdentityBaseline(t *testing.T, name, header string, byFile map[string][]string) {
	t.Helper()
	var lines []string
	for path, ids := range byFile {
		for _, id := range ids {
			lines = append(lines, path+" "+id)
		}
	}
	sort.Strings(lines)
	content := header + strings.Join(lines, "\n") + "\n"
	if err := os.WriteFile(name, []byte(content), 0o644); err != nil { //nolint:gosec // checked-in baseline file, #12384
		t.Fatal(err)
	}
	t.Logf("%s: %d identities in %d files", name, len(lines), len(byFile))
}
