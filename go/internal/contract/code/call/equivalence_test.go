// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package call

import "testing"

func TestFilePartitionKeyPrefix(t *testing.T) {
	t.Parallel()

	if got, want := FilePartitionKeyPrefix(), "code-calls:v1:files:"; got != want {
		t.Fatalf("FilePartitionKeyPrefix() = %q, want %q", got, want)
	}
}
