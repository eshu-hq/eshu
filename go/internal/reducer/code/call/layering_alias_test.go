// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package call

import (
	"testing"

	codecallcontract "github.com/eshu-hq/eshu/go/internal/contract/code/call"
)

func TestPartitionKeyVersionAlias(t *testing.T) {
	t.Parallel()

	if PartitionKeyVersion != codecallcontract.PartitionKeyVersion {
		t.Fatalf("PartitionKeyVersion = %q, want %q", PartitionKeyVersion, codecallcontract.PartitionKeyVersion)
	}
}
