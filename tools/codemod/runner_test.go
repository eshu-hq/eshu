// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codemod

import (
	"go/ast"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// stubTransform is a no-op Transform with a caller-chosen name, used to
// exercise NewRunner validation without depending on a real transform's
// name derivation.
type stubTransform struct{ name string }

// Name implements Transform.
func (s stubTransform) Name() string { return s.name }

// Apply implements Transform.
func (s stubTransform) Apply(*ast.File) (bool, error) { return false, nil }

func TestNewRunnerValidation(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		transforms []Transform
		wantErr    string
		wantNames  []string
	}{
		{
			name:       "nil transform",
			transforms: []Transform{nil},
			wantErr:    "codemod: nil transform in runner list",
		},
		{
			name:       "empty name",
			transforms: []Transform{stubTransform{name: ""}},
			wantErr:    "codemod: transform with empty name",
		},
		{
			name: "duplicate name",
			transforms: []Transform{
				stubTransform{name: "dup"},
				stubTransform{name: "dup"},
			},
			wantErr: `codemod: duplicate transform name "dup"`,
		},
		{
			name: "empty list",
		},
		{
			name: "success preserves order",
			transforms: []Transform{
				stubTransform{name: "first"},
				ImportPath{Old: "a", New: "b"},
				stubTransform{name: "last"},
			},
			wantNames: []string{"first", "import-path:a>b", "last"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r, err := NewRunner(tc.transforms...)
			if tc.wantErr != "" {
				if err == nil {
					t.Fatalf("NewRunner(%s) succeeded, want error %q", tc.name, tc.wantErr)
				}
				if err.Error() != tc.wantErr {
					t.Fatalf("NewRunner error = %q, want %q", err.Error(), tc.wantErr)
				}
				if r != nil {
					t.Fatalf("NewRunner returned a runner alongside the error: %+v", r)
				}
				return
			}
			if err != nil {
				t.Fatalf("NewRunner(%s): %v", tc.name, err)
			}
			if r == nil {
				t.Fatalf("NewRunner(%s) returned a nil runner", tc.name)
			}
			if len(r.Transforms) != len(tc.wantNames) {
				t.Fatalf("runner holds %d transforms, want %d", len(r.Transforms), len(tc.wantNames))
			}
			for i, want := range tc.wantNames {
				if got := r.Transforms[i].Name(); got != want {
					t.Fatalf("transform %d name = %q, want %q (order must survive)", i, got, want)
				}
			}
		})
	}
}

func writeTempGoFile(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "sample.go")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write temp file: %v", err)
	}
	return path
}

func readTempGoFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read temp file: %v", err)
	}
	return string(raw)
}

func TestRunnerAppliesImportPathRewrite(t *testing.T) {
	t.Parallel()
	path := writeTempGoFile(t, `package sample

import "example.test/old/store"

var _ = store.Open
`)
	r := &Runner{Transforms: []Transform{
		ImportPath{Old: "example.test/old/store", New: "example.test/new/store"},
	}}
	changed, err := r.RewriteFile(path)
	if err != nil {
		t.Fatalf("RewriteFile: %v", err)
	}
	if !changed {
		t.Fatal("RewriteFile reported no change, want a rewrite")
	}
	got := readTempGoFile(t, path)
	if !strings.Contains(got, `"example.test/new/store"`) {
		t.Fatalf("rewritten file misses the new import path:\n%s", got)
	}
	if strings.Contains(got, `"example.test/old/store"`) {
		t.Fatalf("rewritten file still carries the old import path:\n%s", got)
	}
}

func TestRunnerReportsCleanFileUnchanged(t *testing.T) {
	t.Parallel()
	body := "package sample\n\nvar Answer = 42\n"
	path := writeTempGoFile(t, body)
	r := &Runner{Transforms: []Transform{
		ImportPath{Old: "example.test/old/store", New: "example.test/new/store"},
	}}
	changed, err := r.RewriteFile(path)
	if err != nil {
		t.Fatalf("RewriteFile: %v", err)
	}
	if changed {
		t.Fatal("RewriteFile reported a change on a file with no match")
	}
	if got := readTempGoFile(t, path); got != body {
		t.Fatalf("clean file was modified:\n%s", got)
	}
}

func TestRunnerRewriteIsIdempotent(t *testing.T) {
	t.Parallel()
	path := writeTempGoFile(t, `package sample

import "example.test/old/store"

func F() { store.Open("x") }
`)
	r := &Runner{Transforms: []Transform{
		ImportPath{Old: "example.test/old/store", New: "example.test/new/store"},
		RenameCall{Pkg: "store", Old: "Open", New: "OpenHandle"},
	}}
	if _, err := r.RewriteFile(path); err != nil {
		t.Fatalf("first RewriteFile: %v", err)
	}
	once := readTempGoFile(t, path)
	changed, err := r.RewriteFile(path)
	if err != nil {
		t.Fatalf("second RewriteFile: %v", err)
	}
	if changed {
		t.Fatal("second RewriteFile reported a change; rewrites must be idempotent")
	}
	if got := readTempGoFile(t, path); got != once {
		t.Fatalf("second rewrite altered the file:\n%s", got)
	}
}

func TestRunnerPreservesFileMode(t *testing.T) {
	t.Parallel()
	path := writeTempGoFile(t, `package sample

import "example.test/old/store"

var _ = store.Open
`)
	if err := os.Chmod(path, 0o640); err != nil {
		t.Fatalf("chmod temp file: %v", err)
	}
	r := &Runner{Transforms: []Transform{
		ImportPath{Old: "example.test/old/store", New: "example.test/new/store"},
	}}
	changed, err := r.RewriteFile(path)
	if err != nil {
		t.Fatalf("RewriteFile: %v", err)
	}
	if !changed {
		t.Fatal("RewriteFile reported no change, want a rewrite")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat rewritten file: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o640 {
		t.Fatalf("rewritten file mode = %04o, want 0640 (source mode must survive the rewrite)", got)
	}
}

func TestRunnerRejectsMissingFile(t *testing.T) {
	t.Parallel()
	r := &Runner{Transforms: []Transform{
		ImportPath{Old: "a", New: "b"},
	}}
	if _, err := r.RewriteFile(filepath.Join(t.TempDir(), "missing.go")); err == nil {
		t.Fatal("RewriteFile on a missing file succeeded, want an error")
	}
}

func TestRunnerRejectsBrokenSyntax(t *testing.T) {
	t.Parallel()
	path := writeTempGoFile(t, "package sample\n\nfunc broken( {\n")
	r := &Runner{Transforms: []Transform{
		ImportPath{Old: "a", New: "b"},
	}}
	if _, err := r.RewriteFile(path); err == nil {
		t.Fatal("RewriteFile on broken syntax succeeded, want an error")
	}
}
