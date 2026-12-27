// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package invariants

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const retiredLocalGraphQueryImportPrefix = "github.com/eshu-hq/eshu/go/internal/localgraphquery"

// TestLocalGraphQueryRetired pins #13403: go/internal/localgraphquery has been
// retired from core (local SQLite query handling lives in eshu-mcp) and no Go
// file under go/ may import it.
func TestLocalGraphQueryRetired(t *testing.T) {
	t.Parallel()
	if _, err := os.Stat(filepath.Join(repoRoot, "go", "internal", "localgraphquery")); !os.IsNotExist(err) {
		t.Fatalf("go/internal/localgraphquery still exists (stat err=%v); retired in #13403", err)
	}
	files, err := walkGoFiles(repoRoot)
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, file := range files {
		parsed, err := parser.ParseFile(fset, file.disk, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", file.repoRel, err)
		}
		for _, spec := range parsed.Imports {
			value, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				t.Fatalf("%s: %v", file.repoRel, err)
			}
			if value == retiredLocalGraphQueryImportPrefix || strings.HasPrefix(value, retiredLocalGraphQueryImportPrefix+"/") {
				t.Errorf("%s imports retired %s; local SQLite query handling retired in #13403", file.repoRel+":"+strconv.Itoa(fset.Position(spec.Pos()).Line), value)
			}
		}
	}
}
