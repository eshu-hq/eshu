// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build cgo

package resolutionparity

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/parser"
	"github.com/eshu-hq/eshu/go/internal/storage/localgraph"
)

// TestLocalGraphGoASTDeclarationParity proves Arbiter Fork 3 / C3.8: pure-Go
// go/ast declaration extraction in localgraph matches the canonical tree-sitter
// Go parser in go/internal/parser on function, method, struct, and interface
// names and starting line numbers before Go declarations emit truth.level=exact.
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

	engine, err := parser.DefaultEngine()
	if err != nil {
		t.Fatalf("DefaultEngine: %v", err)
	}
	parsed, err := engine.ParsePath(repoDir, filePath, false, parser.Options{})
	if err != nil {
		t.Fatalf("ParsePath: %v", err)
	}

	canonicalDecls := map[string]int{}
	for _, bucket := range []string{"functions", "structs", "interfaces"} {
		rows, ok := parsed[bucket].([]map[string]any)
		if !ok {
			if rawSlice, rawOK := parsed[bucket].([]any); rawOK {
				for _, item := range rawSlice {
					if m, mOK := item.(map[string]any); mOK {
						rows = append(rows, m)
					}
				}
			}
		}
		for _, row := range rows {
			name, _ := row["name"].(string)
			line := intFromAny(row["line_number"])
			if name != "" && line > 0 {
				canonicalDecls[name] = line
			}
		}
	}
	if len(canonicalDecls) < 5 {
		t.Fatalf("expected at least 5 canonical Go declarations from parser, got %v", canonicalDecls)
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

	localDecls := map[string]int{}
	for name, wantLine := range canonicalDecls {
		syms, _, err := store.FindSymbols(context.Background(), localgraph.SymbolQuery{
			Symbol:    name,
			MatchMode: "exact",
			Language:  "go",
			Limit:     10,
		})
		if err != nil {
			t.Fatalf("FindSymbols(%q): %v", name, err)
		}
		if len(syms) == 0 {
			t.Errorf("localgraph missing canonical Go declaration %q (line %d)", name, wantLine)
			continue
		}
		localDecls[name] = syms[0].StartLine
		if syms[0].StartLine != wantLine {
			t.Errorf("declaration %q start_line = %d, want canonical %d", name, syms[0].StartLine, wantLine)
		}
		if syms[0].Extractor != localgraph.ExtractorGoAST {
			t.Errorf("declaration %q extractor = %q, want %q", name, syms[0].Extractor, localgraph.ExtractorGoAST)
		}
	}
	if len(localDecls) != len(canonicalDecls) {
		t.Fatalf("matched %d/%d canonical Go declarations: %v vs %v", len(localDecls), len(canonicalDecls), localDecls, canonicalDecls)
	}
}

func intFromAny(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	default:
		return 0
	}
}
