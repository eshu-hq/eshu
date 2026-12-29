// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reporoot

import (
	"os"
	"path/filepath"
	"testing"

	parentreporoot "github.com/eshu-hq/eshu/go/internal/testutil/reporoot"
)

// TestParityWithParentTestutilReporoot proves go/tools/internal/reporoot and
// go/internal/testutil/reporoot stay in lockstep across positive and negative
// fixture trees, both via ESHU_REPO_ROOT and via os.Getwd() walk-up (with
// neither falling back to runtime.Caller).
func TestParityWithParentTestutilReporoot(t *testing.T) {
	if EnvVar != parentreporoot.EnvVar {
		t.Fatalf("EnvVar mismatch: tools=%q parent=%q", EnvVar, parentreporoot.EnvVar)
	}

	cases := []struct {
		name     string
		setup    func(t *testing.T, root string)
		wantRoot bool
	}{
		{
			name: "valid specs checkout",
			setup: func(t *testing.T, root string) {
				parityMkdir(t, filepath.Join(root, "go", "tools"))
				parityMkdir(t, filepath.Join(root, "specs"))
				parityWrite(t, filepath.Join(root, "go", "go.mod"), "module example.invalid/go\n")
				parityWrite(t, filepath.Join(root, "go", "tools", "go.mod"), "module example.invalid/go/tools\n")
			},
			wantRoot: true,
		},
		{
			name: "valid .git worktree file checkout",
			setup: func(t *testing.T, root string) {
				parityMkdir(t, filepath.Join(root, "go", "tools"))
				parityWrite(t, filepath.Join(root, "go", "go.mod"), "module example.invalid/go\n")
				parityWrite(t, filepath.Join(root, "go", "tools", "go.mod"), "module example.invalid/go/tools\n")
				parityWrite(t, filepath.Join(root, ".git"), "gitdir: /tmp/worktree\n")
			},
			wantRoot: true,
		},
		{
			name: "valid .git directory checkout",
			setup: func(t *testing.T, root string) {
				parityMkdir(t, filepath.Join(root, "go", "tools"))
				parityMkdir(t, filepath.Join(root, ".git"))
				parityWrite(t, filepath.Join(root, "go", "go.mod"), "module example.invalid/go\n")
				parityWrite(t, filepath.Join(root, "go", "tools", "go.mod"), "module example.invalid/go/tools\n")
			},
			wantRoot: true,
		},
		{
			name:     "empty directory rejected without runtime.Caller fallback",
			setup:    func(_ *testing.T, _ string) {},
			wantRoot: false,
		},
		{
			name: "missing go/tools/go.mod rejected",
			setup: func(t *testing.T, root string) {
				parityMkdir(t, filepath.Join(root, "go"))
				parityMkdir(t, filepath.Join(root, "specs"))
				parityWrite(t, filepath.Join(root, "go", "go.mod"), "module example.invalid/go\n")
			},
			wantRoot: false,
		},
		{
			name: "missing go/go.mod rejected",
			setup: func(t *testing.T, root string) {
				parityMkdir(t, filepath.Join(root, "go", "tools"))
				parityMkdir(t, filepath.Join(root, "specs"))
				parityWrite(t, filepath.Join(root, "go", "tools", "go.mod"), "module example.invalid/go/tools\n")
			},
			wantRoot: false,
		},
		{
			name: "missing specs and .git rejected",
			setup: func(t *testing.T, root string) {
				parityMkdir(t, filepath.Join(root, "go", "tools"))
				parityWrite(t, filepath.Join(root, "go", "go.mod"), "module example.invalid/go\n")
				parityWrite(t, filepath.Join(root, "go", "tools", "go.mod"), "module example.invalid/go/tools\n")
			},
			wantRoot: false,
		},
		{
			name: "specs regular file without .git rejected",
			setup: func(t *testing.T, root string) {
				parityMkdir(t, filepath.Join(root, "go", "tools"))
				parityWrite(t, filepath.Join(root, "go", "go.mod"), "module example.invalid/go\n")
				parityWrite(t, filepath.Join(root, "go", "tools", "go.mod"), "module example.invalid/go/tools\n")
				parityWrite(t, filepath.Join(root, "specs"), "file-not-dir\n")
			},
			wantRoot: false,
		},
		{
			name: "go/go.mod directory rejected",
			setup: func(t *testing.T, root string) {
				parityMkdir(t, filepath.Join(root, "go", "go.mod"))
				parityMkdir(t, filepath.Join(root, "go", "tools"))
				parityMkdir(t, filepath.Join(root, "specs"))
				parityWrite(t, filepath.Join(root, "go", "tools", "go.mod"), "module example.invalid/go/tools\n")
			},
			wantRoot: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			tc.setup(t, root)
			nested := filepath.Join(root, "go", "internal", "nested")
			parityMkdir(t, nested)

			// 1. Check via ESHU_REPO_ROOT.
			t.Setenv(EnvVar, root)
			toolsEnvRoot, toolsEnvErr := Root()
			parentEnvRoot, parentEnvErr := parentreporoot.Root()
			assertParityOutcome(t, "env", root, tc.wantRoot, toolsEnvRoot, toolsEnvErr, parentEnvRoot, parentEnvErr)

			// 2. Check via os.Getwd() walk-up with ESHU_REPO_ROOT unset.
			t.Setenv(EnvVar, "")
			t.Chdir(nested)
			toolsWdRoot, toolsWdErr := Root()
			parentWdRoot, parentWdErr := parentreporoot.Root()
			assertParityOutcome(t, "cwd", root, tc.wantRoot, toolsWdRoot, toolsWdErr, parentWdRoot, parentWdErr)
		})
	}
}

func assertParityOutcome(
	t *testing.T,
	mode, wantRoot string,
	expectOK bool,
	toolsRoot string, toolsErr error,
	parentRoot string, parentErr error,
) {
	t.Helper()
	if expectOK {
		if toolsErr != nil || parentErr != nil {
			t.Fatalf("%s: want success, got toolsErr=%v parentErr=%v", mode, toolsErr, parentErr)
		}
		if toolsRoot != wantRoot || parentRoot != wantRoot {
			t.Fatalf("%s: tools=%q parent=%q want=%q", mode, toolsRoot, parentRoot, wantRoot)
		}
		return
	}
	if toolsErr == nil || parentErr == nil {
		t.Fatalf("%s: want both errors, got tools=(%q,%v) parent=(%q,%v)", mode, toolsRoot, toolsErr, parentRoot, parentErr)
	}
}

func parityMkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o750); err != nil {
		t.Fatalf("mkdir %q: %v", path, err)
	}
}

func parityWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %q: %v", path, err)
	}
}
