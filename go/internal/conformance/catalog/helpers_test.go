// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package capabilitycatalog

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/testutil/reporoot"
)

// repoSpecsDir resolves the repository specs/ directory so tests can read the
// real capability matrix and overlay.
func repoSpecsDir(t *testing.T) string {
	t.Helper()
	return reporoot.Join(t, "specs")
}
