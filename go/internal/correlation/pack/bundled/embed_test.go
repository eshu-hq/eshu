// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package bundled

import "testing"

func TestFSEmbedsManifest(t *testing.T) {
	data, err := FS.ReadFile("manifest.yaml")
	if err != nil || len(data) == 0 {
		t.Fatalf("manifest.yaml not embedded: %v", err)
	}
}
