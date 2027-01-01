// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package invariants

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const maxStoragePostgresRootProdFiles = 25

func storagePostgresRootProdFiles(root string) ([]string, error) {
	dir := filepath.Join(root, "go", "internal", "storage", "postgres")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read go/internal/storage/postgres: %w", err)
	}
	var files []string
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		files = append(files, name)
	}
	return files, nil
}

func storagePostgresRootProdFileCapError(root string, ceiling int) (string, error) {
	files, err := storagePostgresRootProdFiles(root)
	if err != nil {
		return "", err
	}
	if len(files) <= ceiling {
		return "", nil
	}
	return fmt.Sprintf(
		"go/internal/storage/postgres has %d non-test .go files (ceiling %d, excess %d)",
		len(files), ceiling, len(files)-ceiling,
	), nil
}

// TestStoragePostgresRootProdFileCap permanently locks the storage/postgres
// root kernel at or below 25 non-test Go files after the facts subpackage move.
func TestStoragePostgresRootProdFileCap(t *testing.T) {
	t.Parallel()
	msg, err := storagePostgresRootProdFileCapError(repoRoot, maxStoragePostgresRootProdFiles)
	if err != nil {
		t.Fatal(err)
	}
	if msg != "" {
		t.Fatal(msg)
	}
}

func TestStoragePostgresRootProdFileCapFixture(t *testing.T) {
	t.Parallel()

	writeProd := func(t *testing.T, dir string, n int) {
		t.Helper()
		for i := range n {
			name := filepath.Join(dir, fmt.Sprintf("file%02d.go", i))
			if err := os.WriteFile(name, []byte("package postgres\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}

	t.Run("ceiling_passes", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		dir := filepath.Join(root, "go", "internal", "storage", "postgres")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		writeProd(t, dir, maxStoragePostgresRootProdFiles)
		if err := os.WriteFile(filepath.Join(dir, "file00_test.go"), []byte("package postgres\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(dir, "facts"), 0o755); err != nil {
			t.Fatal(err)
		}
		msg, err := storagePostgresRootProdFileCapError(root, maxStoragePostgresRootProdFiles)
		if err != nil || msg != "" {
			t.Fatalf("count == ceiling (%d): got msg=%q err=%v, want clean", maxStoragePostgresRootProdFiles, msg, err)
		}
	})

	t.Run("excess_fails", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		dir := filepath.Join(root, "go", "internal", "storage", "postgres")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		writeProd(t, dir, maxStoragePostgresRootProdFiles+1)
		msg, err := storagePostgresRootProdFileCapError(root, maxStoragePostgresRootProdFiles)
		if err != nil {
			t.Fatal(err)
		}
		if msg == "" {
			t.Fatal("count == ceiling+1: got empty error, want failure")
		}
		if !strings.Contains(msg, "26") || !strings.Contains(msg, "25") || !strings.Contains(msg, "excess 1") {
			t.Fatalf("excess diagnostic = %q, want count 26, ceiling 25, excess 1", msg)
		}
	})
}
