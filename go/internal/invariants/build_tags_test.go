// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package invariants

import (
	"bytes"
	"fmt"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"testing"
)

// allowedOrphanedBuildTags is the shrink-only allowlist of pre-existing opt-in
// measurement/audit build tags that intentionally are not wired into CI
// workflows, Makefile, scripts/, or specs/ci/live-tests.d/.
var allowedOrphanedBuildTags = map[string]bool{
	"ifamemaudit":             true, // go/tools/internal/ifa/graphdump/scale_memaudit_test.go (#5009)
	"perf6785_wait":           true, // go/internal/storage/postgres/readiness_wait_cost*_perf_test.go (#6785)
	"perf9991_manifest_delta": true, // go/internal/storage/postgres/facts/store/active_package_manifest_dependency_delta_bench_test.go (#9991)
}

var standardBuildTags = map[string]bool{
	"aix": true, "android": true, "darwin": true, "dragonfly": true, "freebsd": true,
	"hurd": true, "illumos": true, "ios": true, "js": true, "linux": true,
	"netbsd": true, "openbsd": true, "plan9": true, "solaris": true, "wasip1": true,
	"windows": true,
	"386":     true, "amd64": true, "arm": true, "arm64": true, "loong64": true,
	"mips": true, "mips64": true, "mips64le": true, "mipsle": true, "ppc64": true,
	"ppc64le": true, "riscv64": true, "s390x": true, "sparc64": true, "wasm": true,
	"cgo": true, "race": true, "unix": true, "ignore": true, "gofuzz": true,
	"gc": true, "gccgo": true, "msan": true, "asan": true, "purego": true,
	"timetzdata": true, "netgo": true, "osusergo": true,
}

var goReleaseTagPattern = regexp.MustCompile(`^go1\.\d+$`)

func collectCustomBuildTags(expr constraint.Expr, out map[string]bool) {
	switch e := expr.(type) {
	case *constraint.TagExpr:
		if !standardBuildTags[e.Tag] && !goReleaseTagPattern.MatchString(e.Tag) {
			out[e.Tag] = true
		}
	case *constraint.NotExpr:
		collectCustomBuildTags(e.X, out)
	case *constraint.AndExpr:
		collectCustomBuildTags(e.X, out)
		collectCustomBuildTags(e.Y, out)
	case *constraint.OrExpr:
		collectCustomBuildTags(e.X, out)
		collectCustomBuildTags(e.Y, out)
	}
}

func isIdentByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

func containsWord(data []byte, word string) bool {
	needle := []byte(word)
	for offset := 0; offset < len(data); {
		idx := bytes.Index(data[offset:], needle)
		if idx < 0 {
			return false
		}
		start := offset + idx
		end := start + len(needle)
		leftOK := start == 0 || !isIdentByte(data[start-1])
		rightOK := end == len(data) || !isIdentByte(data[end])
		if leftOK && rightOK {
			return true
		}
		offset = start + 1
	}
	return false
}

func loadBuildTagCorpus(root string) ([][]byte, error) {
	var docs [][]byte
	targets := []string{
		filepath.Join(root, ".github", "workflows"),
		filepath.Join(root, "Makefile"),
		filepath.Join(root, "scripts"),
		filepath.Join(root, "specs", "ci", "live-tests.d"),
		filepath.Join(root, "go", "tools", "internal", "conformance", "stack"),
	}
	for _, target := range targets {
		info, err := os.Stat(target)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, err
		}
		if !info.IsDir() {
			data, err := os.ReadFile(target)
			if err != nil {
				return nil, err
			}
			docs = append(docs, data)
			continue
		}
		err = filepath.WalkDir(target, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				return nil
			}
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			docs = append(docs, data)
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return docs, nil
}

// orphanedBuildTagProblems verifies every custom //go:build tag under <root>/go
// appears in .github/workflows/, Makefile, scripts/, or specs/ci/live-tests.d/
// unless listed in allowed.
func orphanedBuildTagProblems(root string, allowed map[string]bool) ([]string, error) {
	goFiles, err := walkGoFiles(root)
	if err != nil {
		return nil, err
	}
	buildNeedle := []byte("//go:build")
	tagFirstFile := map[string]string{}
	for _, f := range goFiles {
		raw, err := os.ReadFile(f.disk)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", f.repoRel, err)
		}
		if !bytes.Contains(raw, buildNeedle) {
			continue
		}
		fset := token.NewFileSet()
		parsed, err := parser.ParseFile(fset, f.disk, raw, parser.PackageClauseOnly|parser.ParseComments)
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", f.repoRel, err)
		}
		for _, group := range parsed.Comments {
			for _, comment := range group.List {
				if !constraint.IsGoBuild(comment.Text) {
					continue
				}
				expr, err := constraint.Parse(comment.Text)
				if err != nil {
					continue
				}
				tags := map[string]bool{}
				collectCustomBuildTags(expr, tags)
				for tag := range tags {
					if _, exists := tagFirstFile[tag]; !exists {
						tagFirstFile[tag] = f.repoRel
					}
				}
			}
		}
	}
	corpus, err := loadBuildTagCorpus(root)
	if err != nil {
		return nil, err
	}
	seenOrphan := map[string]bool{}
	var found []string
	for tag, sample := range tagFirstFile {
		wired := slices.ContainsFunc(corpus, func(doc []byte) bool { return containsWord(doc, tag) })
		if !wired {
			seenOrphan[tag] = true
			if !allowed[tag] {
				found = append(found, fmt.Sprintf("orphaned //go:build tag %q (e.g. %s) is not referenced in .github/workflows/, Makefile, scripts/, or specs/ci/live-tests.d/", tag, sample))
			}
		}
	}
	for listed := range allowed {
		if !seenOrphan[listed] {
			found = append(found, fmt.Sprintf("allowlisted orphaned //go:build tag %q is now wired or retired; remove it from allowedOrphanedBuildTags", listed))
		}
	}
	slices.Sort(found)
	return found, nil
}

func TestNoOrphanedBuildTags(t *testing.T) {
	t.Parallel()
	found, err := orphanedBuildTagProblems(repoRoot, allowedOrphanedBuildTags)
	if err != nil {
		t.Fatal(err)
	}
	report(t, found)
}
