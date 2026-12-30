// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadKindSymbolsScansFactsSchemaDecodeRoot(t *testing.T) {
	t.Parallel()

	repoRoot := t.TempDir()
	schemaDir := filepath.Join(repoRoot, "go", "internal", "reducer", "facts", "schema")
	if err := os.MkdirAll(schemaDir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", schemaDir, err)
	}
	src := `package schema

const FactKindSample = "sample_kind"

func DecodeSampleKind(kind string) bool {
	return kind == FactKindSample
}
`
	if err := os.WriteFile(filepath.Join(schemaDir, "factschema_decode_sample.go"), []byte(src), 0o600); err != nil {
		t.Fatalf("write sample decode file: %v", err)
	}

	known := map[string]bool{"sample_kind": true}
	syms, err := loadKindSymbols(repoRoot, "", known)
	if err != nil {
		t.Fatalf("loadKindSymbols: %v", err)
	}
	if got := syms.identToKind["FactKindSample"]; got != "sample_kind" {
		t.Fatalf("identToKind[FactKindSample] = %q, want %q", got, "sample_kind")
	}
	if got := syms.decodeToKind["DecodeSampleKind"]; got != "sample_kind" {
		t.Fatalf("decodeToKind[DecodeSampleKind] = %q, want %q", got, "sample_kind")
	}
}
