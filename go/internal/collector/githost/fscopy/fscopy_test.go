// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fscopy

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestPreserveHiddenPathPureGoMatchesPolicy(t *testing.T) {
	t.Parallel()

	for _, rel := range []string{
		".EditorConfig",
		"web/.ESLINTRC",
		".Flake8",
		".MVN",
		"module/.Mvn",
		".GITHUB",
		".Github",
		".GITHUB/workflows",
		".github/WORKFLOWS",
		".Github/Workflows/ci.yml",
		"nested/.GitLab-CI.YAML",
		".htaccess",
		".fvmrc",
		".gitmodules",
	} {
		if !PreserveHiddenPath(rel) {
			t.Errorf("PreserveHiddenPath(%q) = false, want true", rel)
		}
	}

	for _, rel := range []string{
		".ENV",
		".PypiRC",
		".GitIgnore",
		".GITHUBX",
		".GITHUB/other",
		".GITHUB/workflowsx",
		".NpmRC",
		".Yarnrc.Yml",
		".Auto.Tfvars",
	} {
		if PreserveHiddenPath(rel) {
			t.Errorf("PreserveHiddenPath(%q) = true, want false", rel)
		}
	}
}

func TestSyncRepositoriesCopiesAndManifestSkipsUnchanged(t *testing.T) {
	t.Parallel()

	fsRoot := t.TempDir()
	reposDir := t.TempDir()
	repoSrc := filepath.Join(fsRoot, "acme", "service")
	if err := os.MkdirAll(repoSrc, 0o750); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(repoSrc, "main.go"), []byte("package main\n"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := os.WriteFile(filepath.Join(repoSrc, ".npmrc"), []byte("//secret\n"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	cfg := SyncConfig{
		ReposDir:       reposDir,
		FilesystemRoot: fsRoot,
		CheckoutName:   func(id string) (string, error) { return id, nil },
	}
	first, err := SyncRepositories(context.Background(), cfg, []string{"acme/service"})
	if err != nil {
		t.Fatalf("SyncRepositories(first) error = %v", err)
	}
	if !first.CorpusChanged || len(first.SelectedRepoPaths) != 1 {
		t.Fatalf("first sync = %+v, want changed with 1 repo", first)
	}
	if _, err := os.Stat(filepath.Join(first.SelectedRepoPaths[0], "main.go")); err != nil {
		t.Fatalf("expected copied main.go: %v", err)
	}
	if _, err := os.Stat(filepath.Join(first.SelectedRepoPaths[0], ".npmrc")); !os.IsNotExist(err) {
		t.Fatalf("expected .npmrc to be pruned by managed copy, stat err = %v", err)
	}

	second, err := SyncRepositories(context.Background(), cfg, []string{"acme/service"})
	if err != nil {
		t.Fatalf("SyncRepositories(second) error = %v", err)
	}
	if second.CorpusChanged || len(second.SelectedRepoPaths) != 0 {
		t.Fatalf("second sync = %+v, want unchanged empty selection", second)
	}
}
