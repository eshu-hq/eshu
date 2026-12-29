// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package materializededges

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/testutil/reporoot"
)

// repoRootDir resolves the repository root so repo-anchored fixtures load
// regardless of the working directory `go test` runs with.
func repoRootDir(t *testing.T) string {
	t.Helper()
	return reporoot.MustRoot(t)
}
