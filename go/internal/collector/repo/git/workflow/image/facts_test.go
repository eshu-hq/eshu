// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package image

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/collector/repo/discovery"
	"github.com/eshu-hq/eshu/go/internal/parser/shared"
)

// TestCurrentWorkflowImageFileMetasHonorsTheReadCap (#8986 review P2-2): a
// workflow whose discovered size is over the read cap is left out without a
// read failure, matching a full snapshot where it is never parsed. A workflow
// discovered under the cap that grew past it before the digest read counts as
// a read failure and is not read whole. Not parallel: it lowers the
// process-wide read cap.
func TestCurrentWorkflowImageFileMetasHonorsTheReadCap(t *testing.T) {
	defer shared.SetSourceReadCapForTest(64)()

	repoRoot := t.TempDir()
	write := func(name, body string) string {
		t.Helper()
		path := filepath.Join(repoRoot, ".github", "workflows", name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
		return path
	}
	small := write("small.yml", "name: ci\n")
	big := write("big.yml", "name: big\n"+strings.Repeat("# pad\n", 20))
	grew := write("grew.yml", "name: grew\n"+strings.Repeat("# pad\n", 20))

	full := []discovery.FileWithSize{
		{Path: big, Size: 130},
		{Path: grew, Size: 10}, // discovered small, larger on disk now
		{Path: small, Size: 9},
	}
	metas, readFailures := CurrentWorkflowImageFileMetasWithReadFailures(repoRoot, nil, full)
	if len(metas) != 1 || metas[0].RelativePath != ".github/workflows/small.yml" {
		t.Fatalf("metas = %#v, want only small.yml", metas)
	}
	if readFailures != 1 {
		t.Fatalf("readFailures = %d, want 1 (grew.yml only; big.yml is a size skip)", readFailures)
	}
}

func TestCurrentWorkflowImageFileMetasFromDirParity(t *testing.T) {
	defer shared.SetSourceReadCapForTest(128)()

	repoRoot := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(repoRoot); err == nil {
		repoRoot = resolved
	}
	write := func(rel, body string) string {
		t.Helper()
		fullPath := filepath.Join(repoRoot, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", rel, err)
		}
		if err := os.WriteFile(fullPath, []byte(body), 0o600); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
		return fullPath
	}

	keptA := write(".github/workflows/a.yml", "name: a\n")
	targetedB := write(".github/workflows/b.yaml", "name: b\n")
	write(".github/workflows/eshuignored.yml", "name: ignored\n")
	write(".github/workflows/gitignored-untracked.yml", "name: gitignored\n")
	write(".github/workflows/gitignored-tracked.yml", "name: tracked\n")
	write(".github/workflows/oversize.yml", "name: oversize\n"+strings.Repeat("# pad\n", 30))
	write(".github/workflows/notes.txt", "not yaml\n")
	write(".eshuignore", ".github/workflows/eshuignored.yml\n")
	write(".gitignore", ".github/workflows/gitignored-*.yml\n")

	opts := discovery.Options{
		HonorGitignore:  true,
		HonorEshuIgnore: true,
		GitTrackedResolver: func(string) (map[string]struct{}, bool) {
			return map[string]struct{}{
				".github/workflows/gitignored-tracked.yml": {},
			}, true
		},
	}

	narrowed := []discovery.FileWithSize{{Path: targetedB, Size: 8}}
	metas, readFailures := CurrentWorkflowImageFileMetasFromDirWithReadFailures(repoRoot, narrowed, opts, nil)
	if readFailures != 0 {
		t.Fatalf("readFailures = %d, want 0", readFailures)
	}
	if len(metas) != 2 {
		t.Fatalf("len(metas) = %d, want 2 (a.yml and gitignored-tracked.yml); got %#v", len(metas), metas)
	}
	if metas[0].RelativePath != ".github/workflows/a.yml" || metas[1].RelativePath != ".github/workflows/gitignored-tracked.yml" {
		t.Fatalf("metas paths = [%s, %s], want [.github/workflows/a.yml, .github/workflows/gitignored-tracked.yml]",
			metas[0].RelativePath, metas[1].RelativePath)
	}

	// Verify exact parity with full-discovery-backed CurrentWorkflowImageFileMetasWithReadFailures.
	full := []discovery.FileWithSize{
		{Path: keptA, Size: 8},
		{Path: targetedB, Size: 8},
		{Path: filepath.Join(repoRoot, ".github", "workflows", "gitignored-tracked.yml"), Size: 14},
	}
	wantMetas, wantFailures := CurrentWorkflowImageFileMetasWithReadFailures(repoRoot, narrowed, full)
	if wantFailures != 0 || !reflect.DeepEqual(metas, wantMetas) {
		t.Fatalf("dir scan parity mismatch:\ngot:  %#v\nwant: %#v", metas, wantMetas)
	}
}
