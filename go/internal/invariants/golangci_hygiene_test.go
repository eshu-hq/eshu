// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package invariants

import (
	"bytes"
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

const (
	// maxGolangciExclusionRules is the shrink-only ratchet ceiling for
	// linters.exclusions.rules in go/.golangci.yml (reduced from 186 -> 165 in
	// AC-1, then from 165 -> 147 in #12037 Part 2 by retiring 20 dead/redundant
	// exclusions while adding 2 narrow gocritic text-scoped legacy rules).
	// Lower this constant whenever an exclusion rule is retired.
	// Raised from 147 -> 148 in #12384 for one justified addition: with
	// nolintlint allow-unused flipped to false, the //nolint:filelength
	// suppressions the bash filecap gate honors in _test.go files would read
	// as unused, because the authoritative Go plugin skips _test.go (see
	// skip() in tools/golangci-lint-filelength/filelength.go) and so never
	// fires there. The rule is triple-scoped (path _test\.go, exact nolintlint
	// "unused for filelength" text, linters [nolintlint]) and matches live
	// _test.go files carrying the directive, so the dead-path check stays
	// green; the ceiling moves by exactly the justified delta.
	// Raised from 148 -> 151 in #12410 for three justified additions:
	// golangci-lint v2.13.0's staticcheck newly reports SA1019 on test
	// fixtures that intentionally construct deprecated Neo4j driver
	// (Node/Relationship Id) and AWS SDK (CodeDeploy String_,
	// VerifiedPermissions IdentitySourceItemDetails) shapes to prove
	// how those shapes are handled. Each rule is triple-scoped (one
	// _test.go file, exact SA1019 text, linters [staticcheck]) and
	// matches live findings, so the dead-path check stays green; the
	// ceiling moves by exactly the justified delta.
	// Lowered from 151 -> 150 in #13257 when the retired internal/collector/cicdrun/
	// wrapcheck exclusion was deleted alongside the in-tree cicdrun package, and
	// 150 -> 139 in #13255 when the 11 internal/collector/awscloud/ exclusions
	// were deleted alongside the stranded awscloud scanner tree.
	// Lowered to 89 in #13398 after excising dead Go packages (serviceintel,
	// answerquality, vulnerabilityparityproof, exports), to 68 in #13355
	// when the 21 retired internal/parser, internal/collector/repo, and
	// internal/workflowimage exclusions were deleted, and to 65 when the 3
	// retired internal/collector/preflight/ooxml,
	// internal/collector/servicecatalog, and internal/semanticdocs wrapcheck
	// exclusions were deleted alongside those packages, and to 64 when
	// internal/conformance/backend/differential_normalize_test.go was retired
	// with the differential capture stack, and to 62 when the 2
	// internal/collector/document/ocr and internal/collector/document/media
	// wrapcheck exclusions were deleted with the extracted document-import
	// and media-import satellites, and to 60 in Wave 1C when
	// internal/graph/compat and internal/graph/pressure moved under
	// internal/graph/ (already covered by the internal/graph/ wrapcheck rule),
	// and to 59 in Wave 1C-2 when cmd/reducer/main.go was trimmed and its
	// funlen grandfather exclusion was retired.
	maxGolangciExclusionRules = 59

	// maxNolintDirectives is the shrink-only ratchet ceiling for real //nolint
	// directives across go/ (excluding testdata/ and string/doc literals,
	// #12037 AC-1). Lower this constant whenever directives are retired.
	maxNolintDirectives = 496

	// maxGocriticWholeFileExclusions is the shrink-only ratchet ceiling for
	// files permitted to suppress all gocritic checks via linters.exclusions.rules
	// without a check-specific text prefix.
	maxGocriticWholeFileExclusions = 1

	// maxDeferInLoopExemptFiles is the shrink-only ratchet ceiling for files
	// exempted from gocritic deferInLoop via text: '^deferInLoop:'.
	maxDeferInLoopExemptFiles = 3

	// maxWeakCondExemptFiles is the shrink-only ratchet ceiling for files
	// exempted from gocritic weakCond via text: '^weakCond:'.
	maxWeakCondExemptFiles = 17
)

// requiredGocriticEnabledChecks must never be added back to
// linters.settings.gocritic.disabled-checks in go/.golangci.yml (#12037 Part 2).
var requiredGocriticEnabledChecks = []string{
	"deferInLoop",
	"exitAfterDefer",
	"weakCond",
}

// allowedGocriticWholeFileExclusions lists the exact files permitted to
// suppress all gocritic checks via linters.exclusions.rules without a check-
// specific text prefix.
var allowedGocriticWholeFileExclusions = []string{
	"go/internal/telemetry/instruments.go",
}

// allowedDeferInLoopFiles is the shrink-only allowlist of files exempted from
// gocritic deferInLoop via text: '^deferInLoop:'. Remove entries whenever fixed
// and never add new ones.
var allowedDeferInLoopFiles = []string{
	"go/internal/storage/postgres/reducer_contention_gate_template_clone_isolated_test.go",
	"go/internal/storage/postgres/reducer_contention_gate_template_clone_test.go",
	"go/internal/testutil/postgresproof/database_live_test.go",
}

// allowedWeakCondFiles is the shrink-only allowlist of files exempted from
// gocritic weakCond via text: '^weakCond:'. Remove entries whenever fixed and
// never add new ones.
var allowedWeakCondFiles = []string{
	"go/tools/internal/cigates/dockercache_wiring_test.go",
	"go/tools/internal/cigates/glob.go",
	"go/tools/internal/cigates/lockstep_discovery_scan_test.go",
	"go/internal/collector/extensionhost/nvd_baseline_commit_position_test.go",
	"go/internal/graph/anchor/proof_test.go",
	"go/internal/graph/schema_id_constraint.go",
	"go/internal/graph/schema_id_constraint_test.go",
	"go/internal/graph/schema_uid_constraint_test.go",
	"go/internal/storage/cypher/search_key_census_test.go",
	"go/internal/storage/cypher/unwind_bare_match_set_gate_test.go",
	"go/internal/storage/postgres/config/artifacts/fence_guard_test.go",
	"go/internal/storage/postgres/config/artifacts/versions_guard_test.go",
	"go/internal/storage/postgres/content_writer_sql_guard_test.go",
	"go/internal/storage/postgres/ddl_migration_parity_objects_test.go",
	"go/internal/storage/postgres/supply_chain_impact_fact_write_stop_trigger_test.go",
	"go/internal/storage/postgres/supply_chain_impact_supports_page_plan_live_test.go",
	"go/internal/storage/postgres/unchanged_guard_lockstep_test.go",
}

// nolintDirectivePattern matches real Go //nolint directives: either a comment
// starting with //nolint (with optional whitespace before nolint) or a trailing
// //nolint appended to a // #nosec directive. Prose comments that mention
// //nolint mid-sentence are not directives and do not match.
var nolintDirectivePattern = regexp.MustCompile(`^//\s*nolint(?:[:\s/]|$)|//\s*#nosec\b.*//\s*nolint(?:[:\s/]|$)`)

type golangciConfig struct {
	Linters struct {
		Enable   []string `yaml:"enable"`
		Settings struct {
			Depguard struct {
				Rules map[string]depguardRule `yaml:"rules"`
			} `yaml:"depguard"`
			Gocritic struct {
				DisabledChecks []string `yaml:"disabled-checks"`
			} `yaml:"gocritic"`
		} `yaml:"settings"`
		Exclusions struct {
			Rules []struct {
				Path    string   `yaml:"path"`
				Text    string   `yaml:"text"`
				Linters []string `yaml:"linters"`
			} `yaml:"rules"`
		} `yaml:"exclusions"`
	} `yaml:"linters"`
}

type goSourceFile struct {
	repoRel string
	disk    string
}

// walkGoFiles returns all .go files under <root>/go with both their
// slash-separated repository-relative paths (e.g. "go/internal/foo/bar.go")
// and their on-disk paths from WalkDir, skipping testdata, vendor,
// node_modules, and hidden/underscore directories.
func walkGoFiles(root string) ([]goSourceFile, error) {
	return walkGoFilesIn(root, "go")
}

// walkGoFilesIn returns all .go files under <root>/<top> for each top
// directory in tops, with slash-separated repository-relative paths and
// on-disk paths straight from WalkDir. Missing top directories are skipped.
func walkGoFilesIn(root string, tops ...string) ([]goSourceFile, error) {
	var files []goSourceFile
	for _, top := range tops {
		topRoot := filepath.Join(root, top)
		err := filepath.WalkDir(topRoot, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				if os.IsNotExist(err) {
					return nil
				}
				return err
			}
			name := d.Name()
			if d.IsDir() {
				if p != topRoot && (name == "testdata" || name == "vendor" || name == "node_modules" || name[0] == '.' || name[0] == '_') {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(name, ".go") || name[0] == '.' || name[0] == '_' {
				return nil
			}
			rel, err := filepath.Rel(root, p)
			if err != nil {
				return err
			}
			files = append(files, goSourceFile{repoRel: filepath.ToSlash(rel), disk: p})
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("walk %s/: %w", top, err)
		}
	}
	return files, nil
}

// walkGoPaths returns all .go files under <root>/go as slash-separated
// repository-relative paths (e.g. "go/internal/foo/bar.go"), skipping testdata,
// vendor, node_modules, and hidden/underscore directories.
func walkGoPaths(root string) ([]string, error) {
	files, err := walkGoFiles(root)
	if err != nil {
		return nil, err
	}
	paths := make([]string, len(files))
	for i, f := range files {
		paths[i] = f.repoRel
	}
	return paths, nil
}

// golangciExclusionProblems validates go/.golangci.yml exclusions.rules against
// the Go files under <root>/go and the shrink-only rule-count ceiling.
func golangciExclusionProblems(root string, config []byte, maxRules int) ([]string, error) {
	var parsed golangciConfig
	if err := yaml.Unmarshal(config, &parsed); err != nil {
		return nil, fmt.Errorf("parse golangci config: %w", err)
	}
	rules := parsed.Linters.Exclusions.Rules
	var found []string
	if len(rules) > maxRules {
		found = append(found, fmt.Sprintf("%s has %d exclusions.rules, exceeds ratchet ceiling %d", golangciPath, len(rules), maxRules))
	}
	goPaths, err := walkGoPaths(root)
	if err != nil {
		return nil, err
	}
	for i, rule := range rules {
		if rule.Path == "" {
			continue
		}
		re, err := regexp.Compile(rule.Path)
		if err != nil {
			found = append(found, fmt.Sprintf("%s exclusions.rules[%d] invalid path regex %q: %v", golangciPath, i, rule.Path, err))
			continue
		}
		matched := false
		for _, repoRel := range goPaths {
			goRel := strings.TrimPrefix(repoRel, "go/")
			if re.MatchString(goRel) || re.MatchString(repoRel) {
				matched = true
				break
			}
		}
		if !matched {
			found = append(found, fmt.Sprintf("%s exclusions.rules[%d] path %q matches no .go file under go/", golangciPath, i, rule.Path))
		}
	}
	return found, nil
}

// nolintRatchetProblems counts real //nolint directives in Go AST comments
// under <root>/go (excluding testdata/) and fails when the count exceeds
// maxCount.
func nolintRatchetProblems(root string, maxCount int) (int, []string, error) {
	goFiles, err := walkGoFiles(root)
	if err != nil {
		return 0, nil, err
	}
	count := 0
	needle := []byte("nolint")
	for _, f := range goFiles {
		raw, err := os.ReadFile(f.disk)
		if err != nil {
			return 0, nil, fmt.Errorf("read %s: %w", f.repoRel, err)
		}
		if !bytes.Contains(raw, needle) {
			continue
		}
		fset := token.NewFileSet()
		parsed, err := parser.ParseFile(fset, f.disk, raw, parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			return 0, nil, fmt.Errorf("parse %s: %w", f.repoRel, err)
		}
		for _, group := range parsed.Comments {
			for _, comment := range group.List {
				if nolintDirectivePattern.MatchString(comment.Text) {
					count++
				}
			}
		}
	}
	if count > maxCount {
		return count, []string{fmt.Sprintf("go/ has %d real //nolint directives, exceeds ratchet ceiling %d", count, maxCount)}, nil
	}
	return count, nil, nil
}

func extractGocriticPathBranches(pattern string) []string {
	trimmed := strings.TrimPrefix(pattern, `(?:^|/)`)
	trimmed = strings.TrimSuffix(trimmed, `$`)
	if strings.HasPrefix(trimmed, `(?:`) && strings.HasSuffix(trimmed, `)`) {
		trimmed = strings.TrimSuffix(strings.TrimPrefix(trimmed, `(?:`), `)`)
	}
	parts := strings.Split(trimmed, "|")
	if len(parts) <= 1 {
		return nil
	}
	return parts
}

type gocriticHygieneCeilings struct {
	wholeFile   int
	deferInLoop int
	weakCond    int
}

func gocriticHygieneProblems(
	root string,
	config []byte,
	requiredEnabled, wholeFileAllowed, deferInLoopAllowed, weakCondAllowed []string,
	ceilings gocriticHygieneCeilings,
) ([]string, error) {
	var parsed golangciConfig
	if err := yaml.Unmarshal(config, &parsed); err != nil {
		return nil, fmt.Errorf("parse golangci config: %w", err)
	}
	var found []string
	if len(wholeFileAllowed) > ceilings.wholeFile {
		found = append(found, fmt.Sprintf("allowedGocriticWholeFileExclusions has %d files, exceeds ratchet ceiling %d", len(wholeFileAllowed), ceilings.wholeFile))
	}
	if len(deferInLoopAllowed) > ceilings.deferInLoop {
		found = append(found, fmt.Sprintf("allowedDeferInLoopFiles has %d files, exceeds ratchet ceiling %d", len(deferInLoopAllowed), ceilings.deferInLoop))
	}
	if len(weakCondAllowed) > ceilings.weakCond {
		found = append(found, fmt.Sprintf("allowedWeakCondFiles has %d files, exceeds ratchet ceiling %d", len(weakCondAllowed), ceilings.weakCond))
	}
	if !slices.Contains(parsed.Linters.Enable, "gocritic") {
		found = append(found, fmt.Sprintf("%s linters.enable must include gocritic", golangciPath))
	}
	disabled := make(map[string]bool, len(parsed.Linters.Settings.Gocritic.DisabledChecks))
	for _, check := range parsed.Linters.Settings.Gocritic.DisabledChecks {
		disabled[check] = true
	}
	for _, check := range requiredEnabled {
		if disabled[check] {
			found = append(found, fmt.Sprintf("%s gocritic.disabled-checks must not re-disable %s", golangciPath, check))
		}
	}

	goPaths, err := walkGoPaths(root)
	if err != nil {
		return nil, err
	}
	goPathSet := make(map[string]bool, len(goPaths))
	for _, p := range goPaths {
		goPathSet[p] = true
	}

	wholeSet := sliceToSet(wholeFileAllowed)
	allowedByText := map[string]map[string]bool{
		"^deferInLoop:": sliceToSet(deferInLoopAllowed),
		"^weakCond:":    sliceToSet(weakCondAllowed),
	}
	matchedByText := map[string]map[string]bool{
		"^deferInLoop:": {},
		"^weakCond:":    {},
	}

	for i, rule := range parsed.Linters.Exclusions.Rules {
		if !slices.Contains(rule.Linters, "gocritic") {
			continue
		}
		if rule.Path == "" {
			found = append(found, fmt.Sprintf("%s exclusions.rules[%d] excludes gocritic without a path scope", golangciPath, i))
			continue
		}
		re, err := regexp.Compile(rule.Path)
		if err != nil {
			found = append(found, fmt.Sprintf("%s exclusions.rules[%d] invalid path regex %q: %v", golangciPath, i, rule.Path, err))
			continue
		}
		if rule.Text == "" {
			for _, repoRel := range goPaths {
				goRel := strings.TrimPrefix(repoRel, "go/")
				if (re.MatchString(goRel) || re.MatchString(repoRel)) && !wholeSet[repoRel] {
					found = append(found, fmt.Sprintf("%s exclusions.rules[%d] excludes all gocritic checks on %s outside allowed whole-file exclusions", golangciPath, i, repoRel))
				}
			}
			continue
		}
		allowSet, ok := allowedByText[rule.Text]
		if !ok {
			found = append(found, fmt.Sprintf("%s exclusions.rules[%d] has unexpected gocritic text exclusion %q", golangciPath, i, rule.Text))
			continue
		}
		for _, branch := range extractGocriticPathBranches(rule.Path) {
			bre, err := regexp.Compile(`(?:^|/)` + branch + `$`)
			if err != nil {
				found = append(found, fmt.Sprintf("%s exclusions.rules[%d] invalid branch regex %q: %v", golangciPath, i, branch, err))
				continue
			}
			branchMatched := false
			for _, repoRel := range goPaths {
				goRel := strings.TrimPrefix(repoRel, "go/")
				if bre.MatchString(goRel) || bre.MatchString(repoRel) {
					branchMatched = true
					break
				}
			}
			if !branchMatched {
				found = append(found, fmt.Sprintf("%s exclusions.rules[%d] branch %q matches no .go file under go/", golangciPath, i, branch))
			}
		}
		for _, repoRel := range goPaths {
			goRel := strings.TrimPrefix(repoRel, "go/")
			if re.MatchString(goRel) || re.MatchString(repoRel) {
				matchedByText[rule.Text][repoRel] = true
				if !allowSet[repoRel] {
					found = append(found, fmt.Sprintf("%s exclusions.rules[%d] (%s) excludes %s outside shrink-only allowlist", golangciPath, i, rule.Text, repoRel))
				}
			}
		}
	}

	for textKey, allowSet := range allowedByText {
		for _, repoRel := range slices.Sorted(maps.Keys(allowSet)) {
			if !goPathSet[repoRel] {
				found = append(found, fmt.Sprintf("allowlist for %s names missing file %s; shrink allowlist", textKey, repoRel))
				continue
			}
			if !matchedByText[textKey][repoRel] {
				found = append(found, fmt.Sprintf("allowlist for %s still lists %s though %s no longer excludes it; shrink allowlist", textKey, repoRel, golangciPath))
			}
		}
	}
	slices.Sort(found)
	return found, nil
}

func sliceToSet(items []string) map[string]bool {
	out := make(map[string]bool, len(items))
	for _, item := range items {
		out[item] = true
	}
	return out
}

func TestGolangciExclusionsHaveNoDeadPathsAndRespectRatchet(t *testing.T) {
	t.Parallel()
	found, err := golangciExclusionProblems(repoRoot, readRepoFile(t, golangciPath), maxGolangciExclusionRules)
	if err != nil {
		t.Fatal(err)
	}
	report(t, found)
}

func TestNolintDirectiveRatchet(t *testing.T) {
	t.Parallel()
	count, found, err := nolintRatchetProblems(repoRoot, maxNolintDirectives)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("measured %d real //nolint directives under go/ (ratchet ceiling %d)", count, maxNolintDirectives)
	report(t, found)
}

func TestGolangciGocriticChecksEnabledAndScoped(t *testing.T) {
	t.Parallel()
	found, err := gocriticHygieneProblems(
		repoRoot,
		readRepoFile(t, golangciPath),
		requiredGocriticEnabledChecks,
		allowedGocriticWholeFileExclusions,
		allowedDeferInLoopFiles,
		allowedWeakCondFiles,
		gocriticHygieneCeilings{
			wholeFile:   maxGocriticWholeFileExclusions,
			deferInLoop: maxDeferInLoopExemptFiles,
			weakCond:    maxWeakCondExemptFiles,
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	report(t, found)
}
