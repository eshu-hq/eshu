// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package deploycontract

import (
	"strings"
	"testing"
)

func TestRemoteE2ERuntimeStateVerifierIncludesSecurityAlertCollector(t *testing.T) {
	t.Parallel()

	script := readRepositoryFile(t, "../../../..", "scripts/verify/remote-e2e-runtime-state.sh")
	if !strings.Contains(script, "collector-security-alerts") {
		t.Fatal("scripts/verify/remote-e2e-runtime-state.sh must require collector-security-alerts by default")
	}
}
