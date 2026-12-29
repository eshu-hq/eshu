// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package facts

import (
	"strings"
	"testing"
)

func TestGCPServiceAccountEmailDigest(t *testing.T) {
	t.Parallel()

	if got := GCPServiceAccountEmailDigest("   "); got != "" {
		t.Fatalf("blank email digest = %q, want empty", got)
	}
	a := GCPServiceAccountEmailDigest("App@Project.IAM.gserviceaccount.com")
	b := GCPServiceAccountEmailDigest("  app@project.iam.gserviceaccount.com  ")
	if a == "" || !strings.HasPrefix(a, "sha256:") || a != b {
		t.Fatalf("expected deterministic sha256 digest, got %q vs %q", a, b)
	}
}
