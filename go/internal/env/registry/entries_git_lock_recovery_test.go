// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package registry

import (
	"strings"
	"testing"
)

func TestGitLockRecoveryRegistryDescriptions(t *testing.T) {
	t.Parallel()

	r := Default()
	for _, name := range []string{"ESHU_GIT_FETCH_TIMEOUT_SECONDS", "ESHU_GIT_RETRY_ATTEMPTS"} {
		entry, ok := r.Lookup(name)
		if !ok {
			t.Fatalf("%s missing from default registry", name)
		}
		if strings.Contains(entry.Description, "shallow.lock") {
			t.Fatalf("%s description still references shallow.lock-only recovery: %q", name, entry.Description)
		}
	}

	retryEntry, _ := r.Lookup("ESHU_GIT_RETRY_ATTEMPTS")
	for _, want := range []string{"up to 3 stale-lock recovery rounds", "4 x attempts", "any .lock files under .git"} {
		if !strings.Contains(retryEntry.Description, want) {
			t.Fatalf("ESHU_GIT_RETRY_ATTEMPTS description missing %q: %q", want, retryEntry.Description)
		}
	}
}
