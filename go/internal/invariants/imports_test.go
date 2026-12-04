// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package invariants

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// repoRoot is the repository root relative to this package directory.
const repoRoot = "../../.."

// minBans guards against a truncated or emptied ledger passing silently.
const minBans = 1400

// matches reports whether the import name imported falls under pattern.
func matches(imported, pattern string) bool {
	switch {
	case pattern == "any":
		return true
	case pattern == "repo":
		return !strings.HasPrefix(imported, "ext:") && !strings.HasPrefix(imported, "std:")
	case pattern == "nonstd":
		return !strings.HasPrefix(imported, "std:")
	case strings.HasSuffix(pattern, "/+"):
		return strings.HasPrefix(imported, strings.TrimSuffix(pattern, "+"))
	case strings.HasSuffix(pattern, "/..."),
		strings.HasPrefix(pattern, "ext:"), strings.HasPrefix(pattern, "std:"):
		root := strings.TrimSuffix(pattern, "/...")
		return imported == root || strings.HasPrefix(imported, root+"/")
	default:
		return imported == pattern
	}
}

// selected reports whether imported falls under target, which is a pattern
// followed by "!"-separated exclusions.
func selected(imported, target string) bool {
	parts := strings.Split(target, "!")
	if !matches(imported, parts[0]) {
		return false
	}
	return !slices.ContainsFunc(parts[1:], func(excluded string) bool { return matches(imported, excluded) })
}

// violations returns one message per import that breaks b, or one message
// when b names a package that no longer exists.
func (r *repository) violations(b ban) []string {
	target, flags, _ := strings.Cut(b.target, " (")
	flags = " (" + flags
	has := func(flag string) bool { return strings.Contains(flags, "("+flag+")") }

	var subjects []string
	for dir := range r.packages {
		if selected(dir, b.subject) {
			subjects = append(subjects, dir)
		}
	}
	if len(subjects) == 0 {
		return []string{fmt.Sprintf("ban %s: subject %q names no package", b.id, b.subject)}
	}
	base, _, _ := strings.Cut(target, "!")
	if strings.HasPrefix(base, "go/") || strings.HasPrefix(base, "sdk/") {
		exists := false
		for dir := range r.packages {
			exists = exists || matches(dir, base)
		}
		if !exists {
			return []string{fmt.Sprintf("ban %s: target %q names a missing package", b.id, base)}
		}
	}
	slices.Sort(subjects)
	var found []string
	report := func(dir, imported, where string) {
		if imported == dir || !selected(imported, target) {
			return
		}
		if where == "" {
			where = dir + " (indirectly)"
		}
		found = append(found, fmt.Sprintf("ban %s from %s: %s imports %s", b.id, b.file, where, imported))
	}
	for _, dir := range subjects {
		pkg := r.packages[dir]
		switch {
		case has("testonly"):
		case has("transitive"):
			for imported := range r.reach(dir) {
				report(dir, imported, pkg.prod[imported])
			}
		default:
			for imported, where := range pkg.prod {
				report(dir, imported, where)
			}
		}
		if has("tests") || has("testonly") {
			for imported, where := range pkg.test {
				report(dir, imported, where)
			}
		}
	}
	slices.Sort(found)
	return found
}

// loadLedger reads the committed ledger and indexes the repository.
func loadLedger(t *testing.T) (*repository, []ban, map[string][]string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repoRoot, ledgerPath))
	if err != nil {
		t.Fatalf("read ledger: %v", err)
	}
	bans, members, err := parseLedger(string(data))
	if err != nil {
		t.Fatal(err)
	}
	repo, err := loadRepository(repoRoot)
	if err != nil {
		t.Fatal(err)
	}
	return repo, bans, members
}

// TestImportBans enforces the import rules the removed scoped AGENTS.md files
// stated. To retire a rule, change its annotation under
// specs/agents-invariant-audit/ and regenerate the ledger; do not edit the
// ledger by hand.
func TestImportBans(t *testing.T) {
	t.Parallel()
	repo, bans, _ := loadLedger(t)
	if len(bans) < minBans {
		t.Fatalf("ledger holds %d enforced bans, want at least %d", len(bans), minBans)
	}
	seen := map[[2]string]bool{}
	for _, b := range bans {
		key := [2]string{b.subject, b.target}
		if seen[key] {
			continue
		}
		seen[key] = true
		for _, violation := range repo.violations(b) {
			t.Error(violation)
		}
	}
}
