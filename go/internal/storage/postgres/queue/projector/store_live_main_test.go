// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projector

import (
	"fmt"
	"os"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

// TestMain runs the package's tests, then drops every process-scoped
// bootstrap template built during the run.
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
