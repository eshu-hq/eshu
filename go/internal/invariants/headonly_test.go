// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package invariants

// Several ledger dispositions are derived from the tree when the ledger is
// written, and the ledger is rewritten only when the audit files change. The
// checks here run at every head, so such a disposition cannot silently stop
// being true.

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

const (
	golangciPath = "go/.golangci.yml"
	// proofPackage opens real databases for tests; no binary may link it.
	proofPackage = "go/internal/testutil/postgresproof"
	// lockstepManifestPath lists the docs files whose edits still run Go tests.
	lockstepManifestPath = "specs/baselines/ci-docs-lockstep-paths.txt"
)

// hit is one import: which package imports what, in production code ("prod"),
// same-package tests ("test") or an external test package ("xtest").
type hit struct{ importer, imported, scope string }

// citation is a phrase a rule relies on staying documented in a file.
type citation struct{ id, path, phrase string }

// citedRule is a ledger row that a depguard rule enforces.
type citedRule struct {
	id, rule, subject, target string
	fileScoped                bool
	exempt                    []string
}

type depguardRule struct {
	Files []string `yaml:"files"`
	Deny  []struct {
		Pkg string `yaml:"pkg"`
	} `yaml:"deny"`
}

// staleCitations reports phrases that are no longer in their file. The line
// number recorded in the ledger is not checked: it moves with unrelated edits.
func staleCitations(root string, cites []citation) []string {
	var found []string
	for _, c := range cites {
		data, err := os.ReadFile(filepath.Join(root, c.path))
		if err != nil || c.phrase == "" || !strings.Contains(string(data), c.phrase) {
			found = append(found, fmt.Sprintf("rule %s: %s no longer holds %q", c.id, c.path, c.phrase))
		}
	}
	return found
}

// revived reports rows disposed as gone whose packages exist again.
func (r *repository) revived(gone []ban) []string {
	var found []string
	for _, b := range gone {
		if len(r.subjects(b.subject)) > 0 && r.missingTarget(b.target) == "" {
			found = append(found, fmt.Sprintf("ban %s from %s: %s -> %s is no longer gone", b.id, b.file, b.subject, b.target))
		}
	}
	return found
}

// globRegex converts a depguard files glob.
func globRegex(glob string) (*regexp.Regexp, error) {
	pattern := strings.NewReplacer(`\*\*/`, "(.*/)?", `\*\*`, ".*", `\*`, "[^/]*").Replace(regexp.QuoteMeta(glob))
	return regexp.Compile("^" + pattern + "$")
}

// importPath maps a ledger target to the import path depguard sees.
func (r *repository) importPath(target string) string {
	if rest, ok := strings.CutPrefix(target, "ext:"); ok {
		return rest
	}
	dir := strings.TrimSuffix(target, "/...")
	for module, name := range r.modules {
		if dir == module || strings.HasPrefix(dir, module+"/") {
			return name + strings.TrimPrefix(dir, module)
		}
	}
	return dir
}

// depguardProblems reports cited depguard rules that are gone or no longer
// deny the cited target, and file-scoped rows whose exempt files changed.
func (r *repository) depguardProblems(config []byte, cited []citedRule) ([]string, error) {
	var parsed struct {
		Linters struct {
			Settings struct {
				Depguard struct {
					Rules map[string]depguardRule `yaml:"rules"`
				} `yaml:"depguard"`
			} `yaml:"settings"`
		} `yaml:"linters"`
	}
	if err := yaml.Unmarshal(config, &parsed); err != nil {
		return nil, fmt.Errorf("parse golangci config: %w", err)
	}
	var found []string
	for _, c := range cited {
		rule, ok := parsed.Linters.Settings.Depguard.Rules[c.rule]
		if !ok {
			found = append(found, fmt.Sprintf("rule %s: no depguard rule %s", c.id, c.rule))
			continue
		}
		target, _, _ := strings.Cut(c.target, "!")
		target, _, _ = strings.Cut(target, " (")
		wanted := r.importPath(target)
		denied := false
		for _, deny := range rule.Deny {
			denied = denied || strings.HasPrefix(wanted, deny.Pkg)
		}
		if !denied {
			found = append(found, fmt.Sprintf("rule %s: depguard rule %s does not deny %s", c.id, c.rule, wanted))
			continue
		}
		if !c.fileScoped {
			continue
		}
		importing, exempt, err := r.fileScope(c.subject, wanted, rule.Files)
		if err != nil {
			return nil, err
		}
		if !slices.Equal(importing, c.exempt) || !slices.Equal(exempt, c.exempt) {
			found = append(found, fmt.Sprintf("rule %s: %s allows %v in %s, but %v import %s and depguard rule %s exempts %v",
				c.id, ledgerPath, c.exempt, c.subject, importing, wanted, c.rule, exempt))
		}
	}
	return found, nil
}

// fileScope returns the non-test files of dir that import wanted, and those a
// rule's negated globs exempt.
func (r *repository) fileScope(dir, wanted string, globs []string) (importing, exempt []string, err error) {
	var excluded []*regexp.Regexp
	for _, glob := range globs {
		if rest, ok := strings.CutPrefix(glob, "!"); ok {
			compiled, err := globRegex(rest)
			if err != nil {
				return nil, nil, fmt.Errorf("depguard glob %q: %w", glob, err)
			}
			excluded = append(excluded, compiled)
		}
	}
	files, err := goFiles(r.root, dir, false)
	if err != nil {
		return nil, nil, err
	}
	for _, file := range files {
		if file.isTest() {
			continue
		}
		name := path.Base(file.name)
		if slices.ContainsFunc(excluded, func(re *regexp.Regexp) bool { return re.MatchString(file.name) }) {
			exempt = append(exempt, name)
		}
		for _, spec := range file.ast.Imports {
			value, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return nil, nil, fmt.Errorf("%s: %w", file.name, err)
			}
			if value == wanted || strings.HasPrefix(value, wanted+"/") {
				importing = append(importing, name)
				break
			}
		}
	}
	slices.Sort(importing)
	slices.Sort(exempt)
	return importing, exempt, nil
}

// mainsReaching returns the main packages whose production imports reach
// target, and how many main packages there are.
func (r *repository) mainsReaching(target string) (found []string, mains int) {
	for dir, pkg := range r.packages {
		if !pkg.main {
			continue
		}
		mains++
		if r.reach(dir)[target] {
			found = append(found, fmt.Sprintf("main package %s links %s", dir, target))
		}
	}
	slices.Sort(found)
	return found, mains
}

func report(t *testing.T, findings []string) {
	t.Helper()
	for _, finding := range findings {
		t.Error(finding)
	}
}

func TestDocumentedRulesStayDocumented(t *testing.T) {
	t.Parallel()
	_, parsed := loadLedger(t)
	if len(parsed.documented) == 0 {
		t.Fatal("ledger holds no documented rows")
	}
	report(t, staleCitations(repoRoot, parsed.documented))
}

// TestDocumentedMarkdownIsLockstep keeps the check above running on a pull
// request that edits only a cited Markdown file. CI skips the Go tests for
// docs-only changes unless the file is in the lockstep manifest, and the
// manifest's scanner cannot see a path that comes from the ledger.
func TestDocumentedMarkdownIsLockstep(t *testing.T) {
	t.Parallel()
	_, parsed := loadLedger(t)
	listed := map[string]bool{}
	for _, line := range strings.Split(string(readRepoFile(t, lockstepManifestPath)), "\n") {
		if line != "" && !strings.HasPrefix(line, "#") {
			listed[line] = true
		}
	}
	for _, c := range parsed.documented {
		if strings.HasSuffix(c.path, ".md") && !listed[c.path] {
			t.Errorf("rule %s cites %s, which %s does not list", c.id, c.path, lockstepManifestPath)
		}
	}
}

func TestGoneRulesStayGone(t *testing.T) {
	t.Parallel()
	repo, parsed := loadLedger(t)
	report(t, repo.revived(parsed.gone))
}

func TestCitedDepguardRulesStay(t *testing.T) {
	t.Parallel()
	repo, parsed := loadLedger(t)
	if len(parsed.depguard) == 0 {
		t.Fatal("ledger holds no depguard rows")
	}
	found, err := repo.depguardProblems(readRepoFile(t, golangciPath), parsed.depguard)
	if err != nil {
		t.Fatal(err)
	}
	report(t, found)
}

// TestNoBinaryLinksPostgresProof backs the two excepted production imports of
// the proof package: both importers are test support, so no binary may link it.
func TestNoBinaryLinksPostgresProof(t *testing.T) {
	t.Parallel()
	repo, _ := loadLedger(t)
	if repo.packages[proofPackage] == nil {
		t.Fatalf("%s is gone; retire this test and its exceptions", proofPackage)
	}
	found, mains := repo.mainsReaching(proofPackage)
	if mains == 0 {
		t.Fatal("found no main package")
	}
	report(t, found)
}
