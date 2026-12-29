// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package invariants

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTempGoFile(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", rel, err)
	}
	if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", rel, err)
	}
}

func TestStorageLayeringProblemsDetectsViolationsAndStaleAllowlist(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	writeTempGoFile(t, root, "go/internal/storage/clean/clean.go", `package clean
import _ "github.com/eshu-hq/eshu/go/internal/contract/clock"
`)
	writeTempGoFile(t, root, "go/internal/storage/bad/bad.go", `package bad
import _ "github.com/eshu-hq/eshu/go/internal/reducer"
import _ "github.com/eshu-hq/eshu/go/internal/projector/canonical"
`)
	writeTempGoFile(t, root, "go/internal/storage/bad/bad_test.go", `package bad
import _ "github.com/eshu-hq/eshu/go/internal/testutil"
`)

	allowed := map[storageImportPair]bool{
		{importer: "go/internal/storage/bad", imported: "go/internal/reducer"}:       true,
		{importer: "go/internal/storage/stale", imported: "go/internal/coordinator"}: true,
	}

	problems, err := storageLayeringProblems(root, allowed, 1)
	if err != nil {
		t.Fatalf("storageLayeringProblems() error = %v", err)
	}
	joined := strings.Join(problems, "\n")
	if !strings.Contains(joined, "go/internal/projector/canonical") {
		t.Errorf("expected unallowlisted projector import finding, got:\n%s", joined)
	}
	if strings.Contains(joined, "imports forbidden upper-layer package go/internal/reducer") {
		t.Errorf("allowlisted reducer import should not be flagged, got:\n%s", joined)
	}
	if !strings.Contains(joined, "stale allowlist entry go/internal/storage/stale -> go/internal/coordinator") {
		t.Errorf("expected stale allowlist finding, got:\n%s", joined)
	}
	if !strings.Contains(joined, "exceeds shrink-only ceiling 1") {
		t.Errorf("expected ceiling overshoot finding, got:\n%s", joined)
	}
	if strings.Contains(joined, "bad_test.go") {
		t.Errorf("test file should not trigger production storage layering finding, got:\n%s", joined)
	}
}

func TestContractLayeringProblemsRejectsUpwardAndAllowsLayer0(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	writeTempGoFile(t, root, "go/internal/contract/ok/ok.go", `package ok
import (
	_ "fmt"
	_ "github.com/eshu-hq/eshu/go/internal/scope"
	_ "github.com/eshu-hq/eshu/go/internal/contract/invariant"
	_ "github.com/eshu-hq/eshu/go/internal/graph/edgetype"
)
`)
	writeTempGoFile(t, root, "go/internal/contract/bad/bad.go", `package bad
import _ "github.com/eshu-hq/eshu/go/internal/storage/postgres"
`)

	problems, err := contractLayeringProblems(root)
	if err != nil {
		t.Fatalf("contractLayeringProblems() error = %v", err)
	}
	if len(problems) != 1 || !strings.Contains(problems[0], "go/internal/storage/postgres") {
		t.Fatalf("expected exactly 1 violation for storage/postgres, got %v", problems)
	}
}
