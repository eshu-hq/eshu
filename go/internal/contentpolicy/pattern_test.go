// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contentpolicy

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"testing"
)

func TestDefaultContentStorePathPatternValidAndMatchesDigest(t *testing.T) {
	t.Parallel()

	if DefaultContentStorePathPattern == "" {
		t.Fatal("DefaultContentStorePathPattern must not be empty")
	}
	re := regexp.MustCompile("(?i)" + DefaultContentStorePathPattern)
	sum := sha256.Sum256([]byte(DefaultContentStorePathPattern))
	wantDigest := hex.EncodeToString(sum[:])
	if DefaultContentStorePathPatternDigest != wantDigest {
		t.Fatalf("DefaultContentStorePathPatternDigest = %q, want %q", DefaultContentStorePathPatternDigest, wantDigest)
	}
	for _, path := range []string{"terraform.tfvars", "packages/web/.yarnrc.yml", "WEB-INF/web.xml"} {
		if !re.MatchString(path) {
			t.Errorf("expected governed path %q to match DefaultContentStorePathPattern", path)
		}
	}
	for _, path := range []string{"main.tf", "src/main.go", "other.xml"} {
		if re.MatchString(path) {
			t.Errorf("expected ungoverned path %q not to match DefaultContentStorePathPattern", path)
		}
	}
}
