// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projection

import (
	"testing"

	codecallcontract "github.com/eshu-hq/eshu/go/internal/contract/code/call"
)

func TestFilePartitionKeyPrefixParity(t *testing.T) {
	t.Parallel()

	if FilePartitionKeyPrefix() != codecallcontract.FilePartitionKeyPrefix() {
		t.Fatalf("FilePartitionKeyPrefix() = %q, want %q", FilePartitionKeyPrefix(), codecallcontract.FilePartitionKeyPrefix())
	}
}
