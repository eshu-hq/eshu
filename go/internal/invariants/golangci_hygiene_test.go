// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package invariants

import (
	"bytes"
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

const (
	// maxGolangciExclusionRules is the shrink-only ratchet ceiling for
	// linters.exclusions.rules in go/.golangci.yml (cleaned from 186 to 165 by
	// removing 21 dead path exclusions for #12037 AC-1). Lower this constant
	// whenever an exclusion rule is retired.
	maxGolangciExclusionRules = 165

	// maxNolintDirectives is the shrink-only ratchet ceiling for real //nolint
	// directives across go/ (excluding testdata/ and string/doc literals,
	// #12037 AC-1). Lower this constant whenever directives are retired.
	maxNolintDirectives = 536
)

// nolintDirectivePattern matches real Go //nolint directives: either a comment
// starting with //nolint (with optional whitespace before nolint) or a trailing
// //nolint appended to a // #nosec directive. Prose comments that mention
// //nolint mid-sentence are not directives and do not match.
var nolintDirectivePattern = regexp.MustCompile(`^//\s*nolint(?:[:\s/]|$)|//\s*#nosec\b.*//\s*nolint(?:[:\s/]|$)`)

type golangciExclusionsConfig struct {
	Linters struct {
		Exclusions struct {
			Rules []struct {
				Path string `yaml:"path"`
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
	var parsed golangciExclusionsConfig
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

func TestGolangciExclusionHygieneSeeded(t *testing.T) {
	t.Parallel()
	tree := writeTree(t, map[string]string{
		"go/internal/live/a.go":      "package live\n",
		"go/internal/live/a_test.go": "package live\n",
	})
	tests := []struct {
		name     string
		config   string
		maxRules int
		want     string
	}{
		{
			name: "clean live rules within ceiling",
			config: `linters:
  exclusions:
    rules:
      - path: _test\.go
      - path: 'internal/live/a\.go'
`,
			maxRules: 2,
		},
		{
			name: "dead path exclusion fails",
			config: `linters:
  exclusions:
    rules:
      - path: 'internal/gone/deleted\.go'
`,
			maxRules: 5,
			want:     `matches no .go file under go/`,
		},
		{
			name: "exceeding ratchet ceiling fails",
			config: `linters:
  exclusions:
    rules:
      - path: _test\.go
      - path: 'internal/live/a\.go'
`,
			maxRules: 1,
			want:     `exceeds ratchet ceiling 1`,
		},
		{
			name: "invalid regex fails",
			config: `linters:
  exclusions:
    rules:
      - path: '[unclosed'
`,
			maxRules: 5,
			want:     `invalid path regex`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := golangciExclusionProblems(tree, []byte(tt.config), tt.maxRules)
			expect(t, got, err, tt.want)
		})
	}
}

func TestNolintRatchetSeeded(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		files    map[string]string
		maxCount int
		want     string
	}{
		{
			name: "clean within ceiling ignores string literals and prose comments",
			files: map[string]string{
				"go/internal/p/a.go":          "package p\n\n// Prose mentions //nolint:errcheck without being a directive.\nvar s = `//nolint:errcheck`\nvar x = 1 //nolint:unused // seeded\n",
				"go/internal/p/testdata/b.go": "package p\nvar y = 2 //nolint:unused // ignored in testdata\n",
			},
			maxCount: 1,
		},
		{
			name: "added nolint over ceiling fails",
			files: map[string]string{
				"go/internal/p/a.go": "package p\nvar x = 1 //nolint:unused // first\nvar y = 2 //nolint:unused // second\n",
			},
			maxCount: 1,
			want:     "go/ has 2 real //nolint directives, exceeds ratchet ceiling 1",
		},
		{
			name: "nosec trailing nolint counts toward ceiling",
			files: map[string]string{
				"go/internal/p/a.go": "package p\nvar x = 1 // #nosec G304 -- ok //nolint:gosec // ok\n",
			},
			maxCount: 0,
			want:     "go/ has 1 real //nolint directives, exceeds ratchet ceiling 0",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, got, err := nolintRatchetProblems(writeTree(t, tt.files), tt.maxCount)
			expect(t, got, err, tt.want)
		})
	}
}
