// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package invariants

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// repoRoot is the repository root relative to this package directory.
const repoRoot = "../../.."

// minBans guards against a truncated or emptied ledger passing silently.
// Lowered from 1400 -> 1200 in #13255 after the stranded AWS cloud collector
// tree was deleted and its bans transitioned to gone (1279 enforced bans remain).
// Lowered from 1200 -> 900 in #13261 after go/coreserve, go/apilib,
// go/internal/query, go/internal/ask, go/internal/askwiring, and retired API
// support packages were deleted and their bans transitioned to gone (964 remain).
// Lowered from 900 -> 850 in #13355 after internal/parser/{cfg,taint,summary,
// interproc,valueflow,shared/toml/nesting} moved to eshu-sdk/parsercontract
// and internal/collector/repo/git/membership moved to internal/scope/membership
// (890 enforced bans remain).
// Lowered from 850 -> 650 in #13355 Wave 3A-2b after internal/parser,
// internal/collector/repo, internal/collector/git, and internal/workflowimage
// were deleted (701 enforced bans remain).
// Restored to 650 after the go/tools nested-module move (#13507) repointed
// the nine moved subjects (fact-envelope-adapter, fact-kind-registry,
// factschema-diff, ifa, mock-prometheus-mimir, payload-usage-manifest,
// tagged-vet-cache, accuracygate, admissionaudit) at go/tools/... via
// from: annotations, so their bans are enforced again instead of gone.
// Lowered from 650 -> 649 in #13602 after the unused internal/cli/procexec
// package was deleted and its 2 bans transitioned to gone (649 remain). The
// floor sits at the exact remaining count so a silently dropped ban fails.
// Lowered from 649 -> 606 in #13610 Wave 0 lane 0C after the projector
// namespace-stub collapse deleted 20 stub/leaf subject packages (38 of their
// bans transitioned to gone; the cloud/aws/iam trust ban on collector imports
// afca268993 was repointed via from: to the collapsed iam package instead)
// and retired 5 violated stub-era ban-any rows (code 80ceca1a48,
// incident/package/service/workload cde9a46e5f) via not-a-ban annotations
// (606 enforced bans remain).
// Lowered from 606 -> 595 in #13750 Wave 2B after the 5 AWS pilot reducer
// packages (aws/ec2/profile, aws/iam/instance/profile, aws/s3/grant,
// aws/s3/logging, aws/ec2/encryption) migrated to bundled correlation-pack/v1
// YAML packs and were deleted (11 bans transitioned to gone; 595 enforced
// bans remain).
// Lowered from 595 -> 592 after the RDS posture reducer package and the
// RDS/S3 Cypher writer packages were deleted with the remaining AWS
// rule-pack migration (3 bans transitioned to gone), then 592 -> 590 after
// the code/owners and workload/runtime/declaration reducer packages migrated
// to bundled correlation-pack/v1 YAML packs and were deleted (2 more bans
// transitioned to gone; 590 enforced bans remain).
const minBans = 590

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

// subjects returns the package directories a subject pattern selects.
func (r *repository) subjects(pattern string) []string {
	var dirs []string
	for dir := range r.packages {
		if selected(dir, pattern) {
			dirs = append(dirs, dir)
		}
	}
	slices.Sort(dirs)
	return dirs
}

// holds reports whether any package falls under pattern.
func (r *repository) holds(pattern string) bool {
	for dir := range r.packages {
		if matches(dir, pattern) {
			return true
		}
	}
	return false
}

// missingTarget returns the repository package a target names that no longer
// exists, or "".
func (r *repository) missingTarget(target string) string {
	target, _, _ = strings.Cut(target, " (")
	base, _, _ := strings.Cut(target, "!")
	if (strings.HasPrefix(base, "go/") || strings.HasPrefix(base, "sdk/")) && !r.holds(base) {
		return base
	}
	return ""
}

// violations returns one message per import that breaks b, or one message
// when b names a package that no longer exists. The excepted pairs that
// matched an import are returned as excused.
func (r *repository) violations(b ban) (found []string, excused []hit) {
	target, flags, _ := strings.Cut(b.target, " (")
	flags = " (" + flags
	has := func(flag string) bool { return strings.Contains(flags, "("+flag+")") }

	subjects := r.subjects(b.subject)
	if len(subjects) == 0 {
		return []string{fmt.Sprintf("ban %s: subject %q names no package", b.id, b.subject)}, nil
	}
	if missing := r.missingTarget(b.target); missing != "" {
		return []string{fmt.Sprintf("ban %s: target %q names a missing package", b.id, missing)}, nil
	}
	report := func(dir, imported, scope, where string) {
		if imported == dir || !selected(imported, target) {
			return
		}
		if pair := (hit{importer: dir, imported: imported, scope: scope}); b.excepted[pair] {
			excused = append(excused, pair)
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
				report(dir, imported, "prod", pkg.prod[imported])
			}
		default:
			for imported, where := range pkg.prod {
				report(dir, imported, "prod", where)
			}
		}
		if has("tests") || has("testonly") {
			for imported, where := range pkg.test {
				report(dir, imported, "test", where)
			}
			for imported, where := range pkg.xtest {
				report(dir, imported, "xtest", where)
			}
		}
	}
	slices.Sort(found)
	return found, excused
}

// readRepoFile reads a committed input of the checks.
func readRepoFile(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repoRoot, name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return data
}

// loadLedger reads the committed ledger and indexes the repository.
func loadLedger(t *testing.T) (*repository, ledger) {
	t.Helper()
	parsed, err := parseLedger(string(readRepoFile(t, ledgerPath)))
	if err != nil {
		t.Fatal(err)
	}
	repo, err := loadRepository(repoRoot)
	if err != nil {
		t.Fatal(err)
	}
	return repo, parsed
}

// TestImportBans enforces the import rules the removed scoped AGENTS.md files
// stated, apart from the excepted pairs, and fails on an exception that no
// longer matches an import. To retire a rule, change its annotation under
// specs/agents-invariant-audit/ and regenerate the ledger; do not edit the
// ledger by hand.
func TestImportBans(t *testing.T) {
	t.Parallel()
	repo, parsed := loadLedger(t)
	if len(parsed.bans) < minBans {
		t.Fatalf("ledger holds %d enforced bans, want at least %d", len(parsed.bans), minBans)
	}
	grants, err := parseExceptions(string(readRepoFile(t, exceptionsPath)))
	if err != nil {
		t.Fatal(err)
	}
	seen := map[[3]string]bool{}
	used := map[string]map[hit]bool{}
	for _, b := range parsed.bans {
		b.excepted = grants[b.id]
		key := [3]string{b.subject, b.target, ""}
		if b.excepted != nil {
			key[2] = b.id
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		found, excused := repo.violations(b)
		for _, violation := range found {
			t.Error(violation)
		}
		for _, pair := range excused {
			if used[b.id] == nil {
				used[b.id] = map[hit]bool{}
			}
			used[b.id][pair] = true
		}
	}
	for _, id := range slices.Sorted(maps.Keys(grants)) {
		for pair := range grants[id] {
			if !used[id][pair] {
				t.Errorf("exception %s %s -> %s [%s] matches no import; remove it from %s",
					id, pair.importer, pair.imported, pair.scope, exceptionsPath)
			}
		}
	}
}
