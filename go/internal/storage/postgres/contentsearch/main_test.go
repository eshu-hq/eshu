// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contentsearch

import (
	"fmt"
	"os"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

// TestMain discards the process-scoped bootstrap template databases that the
// live proofs clone. Without the proof DSN no template is built and this is a
// no-op. Kept outside finalizer_live_test.go so the readiness enrollment
// scanner does not register TestMain as a runnable test case.
func TestMain(m *testing.M) {
	code := m.Run()
	if errs := postgresproof.DiscardBootstrapTemplates(); len(errs) > 0 {
		for _, err := range errs {
			fmt.Fprintf(os.Stderr, "discard bootstrap template: %v\n", err)
		}
		if code == 0 {
			code = 1
		}
	}
	os.Exit(code)
}
