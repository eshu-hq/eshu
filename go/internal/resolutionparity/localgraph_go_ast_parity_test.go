// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package resolutionparity

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	_ "github.com/ncruces/go-sqlite3/driver"

	"github.com/eshu-hq/eshu/go/internal/storage/localgraph"
)

// TestLocalGraphGoASTDeclarationParity proves Arbiter Fork 3 / C3.8: pure-Go
// go/ast declaration extraction in localgraph matches the canonical tree-sitter
// Go parser declaration table (recorded from eshu-parser before #13355 retired
// in-tree go/internal/parser) on function, method, struct, and interface names
// and starting line numbers before Go declarations emit truth.level=exact.
func TestLocalGraphGoASTDeclarationParity(t *testing.T) {
	t.Parallel()

	repoDir := t.TempDir()
	pkgDir := filepath.Join(repoDir, "pkg", "billing")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}

	source := `package billing

import "fmt"

type Payer interface {
	Charge(amount int) error
}

type Ledger struct {
	Name string
}

func NewLedger(name string) *Ledger {
	return &Ledger{Name: name}
}

func (l *Ledger) Charge(amount int) error {
	return validateAmount(amount)
}

func validateAmount(amount int) error {
	if amount <= 0 {
		return fmt.Errorf("invalid amount: %d", amount)
	}
	return nil
}
`
	filePath := filepath.Join(pkgDir, "ledger.go")
	if err := os.WriteFile(filePath, []byte(source), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	// Canonical declarations produced by eshu-parser's Go tree-sitter adapter
	// for pkg/billing/ledger.go above.
	canonicalDecls := map[string]int{
		"Payer":          5,
		"Ledger":         9,
		"NewLedger":      13,
		"Charge":         17,
		"validateAmount": 21,
	}

	dbPath := filepath.Join(t.TempDir(), "parity.sqlite")
	store, err := localgraph.Open(context.Background(), dbPath, localgraph.WithWorktreeIdentity(localgraph.WorktreeIdentity{WorktreeRoot: repoDir}))
	if err != nil {
		t.Fatalf("localgraph.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	if _, err := store.IndexWorktree(context.Background(), localgraph.IndexOptions{WorktreeRoot: repoDir}); err != nil {
		t.Fatalf("IndexWorktree: %v", err)
	}

	db, err := sql.Open("sqlite3", "file:"+filepath.ToSlash(dbPath)+"?mode=ro")
	if err != nil {
		t.Fatalf("sql.Open parity sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	rows, err := db.QueryContext(
		context.Background(),
		`SELECT name, start_line, extractor FROM nodes WHERE language = 'go'`,
	)
	if err != nil {
		t.Fatalf("query localgraph nodes: %v", err)
	}
	defer func() { _ = rows.Close() }()

	type localDecl struct {
		startLine int
		extractor string
	}
	indexed := map[string]localDecl{}
	for rows.Next() {
		var name, extractor string
		var startLine int
		if err := rows.Scan(&name, &startLine, &extractor); err != nil {
			t.Fatalf("scan node: %v", err)
		}
		indexed[name] = localDecl{startLine: startLine, extractor: extractor}
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows.Err: %v", err)
	}

	localDecls := map[string]int{}
	for name, wantLine := range canonicalDecls {
		got, ok := indexed[name]
		if !ok {
			t.Errorf("localgraph missing canonical Go declaration %q (line %d)", name, wantLine)
			continue
		}
		localDecls[name] = got.startLine
		if got.startLine != wantLine {
			t.Errorf("declaration %q start_line = %d, want canonical %d", name, got.startLine, wantLine)
		}
		if got.extractor != localgraph.ExtractorGoAST {
			t.Errorf("declaration %q extractor = %q, want %q", name, got.extractor, localgraph.ExtractorGoAST)
		}
	}
	if len(localDecls) != len(canonicalDecls) {
		t.Fatalf("matched %d/%d canonical Go declarations: %v vs %v", len(localDecls), len(canonicalDecls), localDecls, canonicalDecls)
	}
}
