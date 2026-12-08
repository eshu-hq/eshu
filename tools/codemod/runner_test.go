// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codemod

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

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
