// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localmcp

import (
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// allowedInternalImports pins Arbiter constraint C2.3: production files in
// go/internal/localmcp may only import Go standard library packages (excluding
// net and net/http) plus this exact internal allowlist.
var allowedInternalImports = map[string]bool{
	"github.com/eshu-hq/eshu/go/internal/storage/localgraph":      true,
	"github.com/eshu-hq/eshu/go/internal/localgraphquery":         true,
	"github.com/eshu-hq/eshu/go/internal/apicontract":             true,
	"github.com/eshu-hq/eshu/go/internal/apicontract/resultshape": true,
	"github.com/eshu-hq/eshu/go/internal/buildinfo":               true,
	"github.com/eshu-hq/eshu/go/internal/eshulocal":               true,
}

func TestImportBoundaryAllowlist(t *testing.T) {
	t.Parallel()

	entries, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("Glob(*.go) error = %v", err)
	}
	if len(entries) == 0 {
		t.Fatal("expected production Go files in go/internal/localmcp")
	}

	fset := token.NewFileSet()
	checked := 0
	for _, path := range entries {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		checked++
		file, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("ParseFile(%s) error = %v", path, err)
		}
		for _, spec := range file.Imports {
			imp, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				t.Fatalf("Unquote(%s) in %s error = %v", spec.Path.Value, path, err)
			}
			if imp == "net" || imp == "net/http" || strings.HasPrefix(imp, "net/") {
				t.Errorf("%s imports banned networking package %q (localmcp must be stdio-only per C2.3)", path, imp)
				continue
			}
			if isStdlibImport(imp) {
				continue
			}
			if !allowedInternalImports[imp] {
				t.Errorf("%s imports disallowed package %q (not in C2.3 allowlist)", path, imp)
			}
		}
	}
	if checked == 0 {
		t.Fatal("checked zero production files in go/internal/localmcp")
	}
}

func isStdlibImport(pkg string) bool {
	first, _, _ := strings.Cut(pkg, "/")
	return !strings.Contains(first, ".")
}
