// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runtime

import "testing"

func TestBootstrapPostgresOpenerZeroValue(t *testing.T) {
	t.Parallel()

	var opener BootstrapPostgresOpener
	_ = opener
}
