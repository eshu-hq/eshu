// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/runtime/apicontract/docstruth"
)

func TestDocsTruthSurfaceMatchesCommittedSpec(t *testing.T) {
	lockCommandTree(t)

	specPath := filepath.Join("..", "..", "..", "specs", "docs-truth-surface.v1.json")

	surface := docstruth.Build(rootCmd)
	got, err := docstruth.MarshalCanonical(surface)
	if err != nil {
		t.Fatalf("MarshalCanonical() error = %v", err)
	}
	if _, err := docstruth.Parse(got); err != nil {
		t.Fatalf("Parse(generated surface) error = %v", err)
	}

	if os.Getenv("ESHU_UPDATE_DOCS_TRUTH_SURFACE") == "1" {
		if err := os.WriteFile(specPath, got, 0o644); err != nil {
			t.Fatalf("WriteFile(%s) error = %v", specPath, err)
		}
		return
	}

	want, err := os.ReadFile(specPath)
	if err != nil {
		t.Fatalf("ReadFile(%s) error = %v (run bash scripts/generate-docs-truth-surface.sh to generate)", specPath, err)
	}
	if _, err := docstruth.Parse(want); err != nil {
		t.Fatalf("Parse(%s) error = %v", specPath, err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("committed %s drifted from live core command tree / OpenAPI snapshot; run `bash scripts/generate-docs-truth-surface.sh`", specPath)
	}
}
