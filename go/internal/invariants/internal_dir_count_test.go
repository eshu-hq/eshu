// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package invariants

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const maxInternalTopLevelDirs = 35

func internalTopLevelDirs(root string) ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(root, "go", "internal"))
	if err != nil {
		return nil, fmt.Errorf("read go/internal: %w", err)
	}
	var dirs []string
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() || strings.HasPrefix(name, ".") {
			continue
		}
		dirs = append(dirs, name)
	}
	slices.Sort(dirs)
	return dirs, nil
}

func internalTopLevelDirCountError(root string, ceiling int) (string, error) {
	dirs, err := internalTopLevelDirs(root)
	if err != nil {
		return "", err
	}
	if len(dirs) <= ceiling {
		return "", nil
	}
	return fmt.Sprintf(
		"go/internal has %d top-level directories (ceiling %d, excess %d): nest new packages under an existing domain root rather than adding flat top-level directories (%s)",
		len(dirs), ceiling, len(dirs)-ceiling, strings.Join(dirs, ", "),
	), nil
}

// TestInternalTopLevelDirCount enforces the Wave 1C collapse ceiling so
// go/internal/ stays organized by domain roots rather than accumulating flat
// top-level directories.
func TestInternalTopLevelDirCount(t *testing.T) {
	t.Parallel()
	msg, err := internalTopLevelDirCountError(repoRoot, maxInternalTopLevelDirs)
	if err != nil {
		t.Fatal(err)
	}
	if msg != "" {
		t.Fatal(msg)
	}
}

func TestInternalTopLevelDirCountRejectsExcess(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	base := filepath.Join(root, "go", "internal")
	for i := range maxInternalTopLevelDirs {
		if err := os.MkdirAll(filepath.Join(base, fmt.Sprintf("pkg%02d", i)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// Non-directory files and dot-directories do not count toward the cap.
	if err := os.WriteFile(filepath.Join(base, "README.md"), []byte("# internal\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(base, ".hidden"), 0o755); err != nil {
		t.Fatal(err)
	}
	if msg, err := internalTopLevelDirCountError(root, maxInternalTopLevelDirs); err != nil || msg != "" {
		t.Fatalf("count == ceiling (%d): got msg=%q err=%v, want clean", maxInternalTopLevelDirs, msg, err)
	}
	if err := os.MkdirAll(filepath.Join(base, "pkg35"), 0o755); err != nil {
		t.Fatal(err)
	}
	msg, err := internalTopLevelDirCountError(root, maxInternalTopLevelDirs)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(msg, "36 top-level directories") || !strings.Contains(msg, "pkg35") {
		t.Fatalf("count == %d: got msg=%q, want excess diagnostic naming 36 and pkg35", maxInternalTopLevelDirs+1, msg)
	}
}
