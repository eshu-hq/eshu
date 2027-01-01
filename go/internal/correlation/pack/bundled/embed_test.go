// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package bundled

import (
	"io/fs"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
)

func TestFSEmbedsManifest(t *testing.T) {
	data, err := FS.ReadFile("manifest.yaml")
	if err != nil || len(data) == 0 {
		t.Fatalf("manifest.yaml not embedded: %v", err)
	}
}

func TestFSEmbeddedPacksDecodeAndValidate(t *testing.T) {
	count := 0
	err := fs.WalkDir(FS, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || path == "manifest.yaml" || !strings.HasSuffix(path, ".yaml") {
			return err
		}
		raw, err := FS.ReadFile(path)
		if err != nil {
			return err
		}
		p, err := pack.Decode(raw)
		if err != nil {
			t.Errorf("%s: Decode failed: %v", path, err)
			return nil
		}
		if err := p.Validate(); err != nil {
			t.Errorf("%s: Validate failed: %v", path, err)
		}
		count++
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if count != 13 {
		t.Fatalf("bundled packs = %d, want 13", count)
	}
}
