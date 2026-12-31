// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pack_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
)

func TestAWSPilotPacksDecode(t *testing.T) {
	t.Parallel()

	paths, err := filepath.Glob("testdata/aws/*.yaml")
	if err != nil || len(paths) != 5 {
		t.Fatalf("glob testdata/aws = %v, %v; want the 5 pilot packs", paths, err)
	}
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		p, err := pack.Decode(data)
		if err != nil {
			t.Fatalf("%s: Decode() error = %v", filepath.Base(path), err)
		}
		if p.Metadata.Name+".yaml" != filepath.Base(path) {
			t.Errorf("%s: metadata.name %q does not match the file name", path, p.Metadata.Name)
		}
	}
}
